#pragma once

#include <grpcpp/grpcpp.h>

#include <atomic>
#include <string>

#include "engine/v1/engine.grpc.pb.h"
#include "mp/engine.hpp"

namespace mp::rpc {

inline constexpr const char* kTokenHeader = "x-engine-token";

// Maps the gRPC contract onto Engine. Every call must carry the shared token,
// and the engine validates each command again regardless of the caller.
class Service final : public pb::MatchingEngine::Service {
 public:
  Service(Engine& engine, std::string token, bool log_commands)
      : engine_(engine), token_(std::move(token)), log_commands_(log_commands) {}

  void stop_streams() { stopping_ = true; }

  grpc::Status OpenAccount(grpc::ServerContext*, const pb::OpenAccountRequest*,
                           pb::AccountState*) override;
  grpc::Status Deposit(grpc::ServerContext*, const pb::DepositRequest*,
                       pb::CommandResponse*) override;
  grpc::Status SubmitOrder(grpc::ServerContext*, const pb::SubmitOrderRequest*,
                           pb::CommandResponse*) override;
  grpc::Status CancelOrder(grpc::ServerContext*, const pb::CancelOrderRequest*,
                           pb::CommandResponse*) override;
  grpc::Status GetOrder(grpc::ServerContext*, const pb::GetOrderRequest*, pb::Order*) override;
  grpc::Status ListOpenOrders(grpc::ServerContext*, const pb::ListOpenOrdersRequest*,
                              pb::ListOpenOrdersResponse*) override;
  grpc::Status GetOrderBookSnapshot(grpc::ServerContext*, const pb::OrderBookRequest*,
                                    pb::OrderBookSnapshot*) override;
  grpc::Status GetAccountState(grpc::ServerContext*, const pb::GetAccountStateRequest*,
                               pb::AccountState*) override;
  grpc::Status ListInstruments(grpc::ServerContext*, const pb::ListInstrumentsRequest*,
                               pb::ListInstrumentsResponse*) override;
  grpc::Status SetInstrumentStatus(grpc::ServerContext*, const pb::SetInstrumentStatusRequest*,
                                   pb::Instrument*) override;
  grpc::Status GetEngineStatus(grpc::ServerContext*, const pb::EngineStatusRequest*,
                               pb::EngineStatus*) override;
  grpc::Status Reconcile(grpc::ServerContext*, const pb::ReconcileRequest*,
                         pb::ReconcileResponse*) override;
  grpc::Status TakeSnapshot(grpc::ServerContext*, const pb::TakeSnapshotRequest*,
                            pb::TakeSnapshotResponse*) override;
  grpc::Status SubscribeEvents(grpc::ServerContext*, const pb::SubscribeEventsRequest*,
                               grpc::ServerWriter<pb::EventBatch>*) override;

 private:
  [[nodiscard]] bool authorised(const grpc::ServerContext& context) const;
  template <typename Handler>
  grpc::Status handle(grpc::ServerContext* context, Handler&& handler) const;
  void log_command(const char* command, const std::string& request_id,
                   const pb::CommandResponse& response) const;

  Engine& engine_;
  std::string token_;
  bool log_commands_;
  std::atomic<bool> stopping_{false};
};

}  // namespace mp::rpc
