// matchpoint-engine: the matching engine process.
//
//   MP_ENGINE_ADDR            listen address            (0.0.0.0:50051)
//   MP_ENGINE_DATA_DIR        log and snapshots         (./data/engine)
//   MP_ENGINE_TOKEN           shared secret, required
//   MP_ENGINE_INSECURE=1      allow running without a token (tests only)
//   MP_ENGINE_DURABILITY      sync (default) | buffered (benchmarks only)
//   MP_ENGINE_SNAPSHOT_EVERY  events between snapshots  (10000)
//   MP_ENGINE_COMMIT_GROUP    most commands per log sync (128); 1 disables grouping
//   MP_ENGINE_LOG_COMMANDS    0 to silence per-command logs
//
// `matchpoint-engine --healthcheck` exits 0 when the local engine is ready.

#include <grpcpp/grpcpp.h>
#include <pthread.h>

#include <atomic>
#include <chrono>
#include <csignal>
#include <cstdlib>
#include <string>
#include <thread>

#include "mp/rpc/service.hpp"
#include "mp/util/log.hpp"

namespace {

std::string env(const char* name, const std::string& fallback) {
  const char* value = std::getenv(name);
  return value != nullptr && *value != '\0' ? value : fallback;
}

int healthcheck(const std::string& address, const std::string& token) {
  const auto port = address.substr(address.rfind(':') + 1);
  const auto channel = grpc::CreateChannel("127.0.0.1:" + port, grpc::InsecureChannelCredentials());
  const auto stub = mp::pb::MatchingEngine::NewStub(channel);
  grpc::ClientContext context;
  context.set_deadline(std::chrono::system_clock::now() + std::chrono::seconds(2));
  context.AddMetadata(mp::rpc::kTokenHeader, token);
  mp::pb::EngineStatus status;
  const grpc::Status result = stub->GetEngineStatus(&context, {}, &status);
  return result.ok() && status.state() == mp::pb::EngineStatus::STATE_READY ? 0 : 1;
}

}  // namespace

int main(int argc, char** argv) {
  const std::string address = env("MP_ENGINE_ADDR", "0.0.0.0:50051");
  const std::string token = env("MP_ENGINE_TOKEN", "");
  if (argc > 1 && std::string(argv[1]) == "--healthcheck") return healthcheck(address, token);

  if (token.empty() && env("MP_ENGINE_INSECURE", "0") != "1") {
    mp::log::error("MP_ENGINE_TOKEN is required");
    return 2;
  }

  // Block termination signals before any thread exists so sigwait owns them.
  sigset_t signals;
  sigemptyset(&signals);
  sigaddset(&signals, SIGINT);
  sigaddset(&signals, SIGTERM);
  pthread_sigmask(SIG_BLOCK, &signals, nullptr);

  mp::EngineOptions options;
  options.data_dir = env("MP_ENGINE_DATA_DIR", "./data/engine");
  if (env("MP_ENGINE_DURABILITY", "sync") == "buffered") {
    options.durability = mp::Durability::kBuffered;
    mp::log::warn("buffered durability: acknowledged commands can be lost");
  }
  try {
    options.snapshot_every_events = std::stoull(env("MP_ENGINE_SNAPSHOT_EVERY", "10000"));
    options.max_commit_group = std::stoull(env("MP_ENGINE_COMMIT_GROUP", "128"));
    mp::Engine engine(options);
    mp::rpc::Service service(engine, token, env("MP_ENGINE_LOG_COMMANDS", "1") != "0");

    grpc::ServerBuilder builder;
    int bound_port = 0;
    builder.AddListeningPort(address, grpc::InsecureServerCredentials(), &bound_port);
    builder.AddChannelArgument(GRPC_ARG_ALLOW_REUSEPORT, 0);
    builder.SetMaxReceiveMessageSize(64 * 1024);
    builder.RegisterService(&service);
    const auto server = builder.BuildAndStart();
    if (!server || bound_port == 0) {
      mp::log::error("could not listen", {{"address", address}});
      return 1;
    }
    mp::log::info("listening", {{"address", address}});

    std::atomic<bool> running{true};
    std::thread expiry([&] {
      while (running) {
        try {
          engine.expire_due();
        } catch (const std::exception& error) {
          mp::log::error("expiry failed", {{"reason", std::string(error.what())}});
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(250));
      }
    });

    int signal = 0;
    sigwait(&signals, &signal);
    mp::log::info("shutting down", {{"signal", signal}});
    service.stop_streams();
    running = false;
    server->Shutdown(std::chrono::system_clock::now() + std::chrono::seconds(5));
    expiry.join();
    if (engine.ready()) engine.take_snapshot();
    return 0;
  } catch (const std::exception& error) {
    mp::log::error("fatal", {{"reason", std::string(error.what())}});
    return 1;
  }
}
