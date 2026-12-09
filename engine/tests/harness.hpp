#pragma once

#include <gtest/gtest.h>

#include <cstdlib>
#include <filesystem>
#include <memory>
#include <string>
#include <vector>

#include "mp/engine.hpp"

namespace mp::test {

class TempDir {
 public:
  TempDir() {
    std::string pattern = (std::filesystem::temp_directory_path() / "mp-test-XXXXXX").string();
    if (::mkdtemp(pattern.data()) == nullptr) throw std::runtime_error("mkdtemp failed");
    path_ = pattern;
  }
  ~TempDir() { std::filesystem::remove_all(path_); }
  TempDir(const TempDir&) = delete;
  TempDir& operator=(const TempDir&) = delete;
  [[nodiscard]] const std::filesystem::path& path() const { return path_; }

 private:
  std::filesystem::path path_;
};

// An engine on a temporary directory with a controllable clock. After every
// command the full invariant check runs.
class Harness {
 public:
  explicit Harness(std::uint64_t snapshot_every = 0, Durability durability = Durability::kBuffered)
      : snapshot_every_(snapshot_every), durability_(durability) {
    start();
  }

  void start() {
    EngineOptions options;
    options.data_dir = dir_.path();
    options.durability = durability_;
    options.snapshot_every_events = snapshot_every_;
    options.snapshot_duty_factor = duty_factor_;  // 0: snapshots depend on events only
    options.grant = {1'000'000'00, 1'000};
    options.clock_ms = [this] { return now_; };
    engine_ = std::make_unique<Engine>(std::move(options));
  }
  void stop() { engine_.reset(); }
  void restart() {
    stop();
    start();
  }

  Engine& engine() { return *engine_; }
  void set_duty_factor(std::uint32_t factor) { duty_factor_ = factor; }
  [[nodiscard]] const std::filesystem::path& dir() const { return dir_.path(); }
  void advance(std::int64_t ms) { now_ += ms; }
  [[nodiscard]] std::int64_t now() const { return now_; }

  void open(const std::vector<std::string>& accounts) {
    for (const auto& account : accounts) engine_->open_account(account);
    check();
  }

  CommandResult submit(SubmitCommand command) {
    if (command.idempotency_key.empty()) command.idempotency_key = next_key();
    const CommandResult result = engine_->submit(command);
    check();
    return result;
  }

  CommandResult limit(const std::string& account, pb::Side side, Price price, Quantity quantity,
                      pb::TimeInForce tif = pb::TIME_IN_FORCE_GTC,
                      const std::string& instrument = "ALPHA") {
    SubmitCommand command;
    command.account_id = account;
    command.instrument = instrument;
    command.side = side;
    command.type = pb::ORDER_TYPE_LIMIT;
    command.tif = tif;
    command.limit_price = price;
    command.quantity = quantity;
    return submit(command);
  }

  CommandResult buy(const std::string& account, Price price, Quantity quantity,
                    pb::TimeInForce tif = pb::TIME_IN_FORCE_GTC) {
    return limit(account, pb::SIDE_BUY, price, quantity, tif);
  }
  CommandResult sell(const std::string& account, Price price, Quantity quantity,
                     pb::TimeInForce tif = pb::TIME_IN_FORCE_GTC) {
    return limit(account, pb::SIDE_SELL, price, quantity, tif);
  }

  CommandResult market(const std::string& account, pb::Side side, Quantity quantity,
                       pb::TimeInForce tif = pb::TIME_IN_FORCE_IOC) {
    SubmitCommand command;
    command.account_id = account;
    command.instrument = "ALPHA";
    command.side = side;
    command.type = pb::ORDER_TYPE_MARKET;
    command.tif = tif;
    command.quantity = quantity;
    return submit(command);
  }

  CommandResult cancel(const std::string& account, OrderId order) {
    const CommandResult result = engine_->cancel({account, next_key(), order});
    check();
    return result;
  }

  void check() const {
    const auto report = engine_->reconcile();
    ASSERT_TRUE(report.consistent()) << (report.violations_size() ? report.violations(0) : "");
  }

  pb::AccountState account(const std::string& id) const { return engine_->account_state(id); }

  pb::AssetPosition position(const std::string& id, const std::string& instrument = "ALPHA") const {
    const pb::AccountState state = account(id);
    for (const auto& item : state.positions()) {
      if (item.instrument() == instrument) return item;
    }
    return {};
  }

  pb::OrderBookSnapshot book(const std::string& instrument = "ALPHA") const {
    return engine_->order_book(instrument, 0);
  }

  [[nodiscard]] std::string state_bytes() const {
    return engine_->export_state().SerializeAsString();
  }

  std::string next_key() { return "key-" + std::to_string(++keys_); }

 private:
  TempDir dir_;
  std::uint64_t snapshot_every_;
  std::uint32_t duty_factor_ = 0;
  Durability durability_;
  std::int64_t now_ = 1'800'000'000'000;
  std::unique_ptr<Engine> engine_;
  std::uint64_t keys_ = 0;
};

}  // namespace mp::test
