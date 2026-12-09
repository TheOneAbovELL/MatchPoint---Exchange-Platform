#pragma once

#include <cstdint>
#include <string>
#include <vector>

#include "mp/domain/state.hpp"

namespace mp {

// Market orders may not trade further than this from the best opposing price
// at the moment they arrive.
inline constexpr std::int64_t kMarketProtectionBps = 500;  // 5%
inline constexpr Money kMaxDeposit = 100'000'000;          // 1,000,000.00 per request

struct SubmitCommand {
  std::string account_id;
  std::string idempotency_key;
  std::string client_order_id;
  std::string instrument;
  pb::Side side = pb::SIDE_UNSPECIFIED;
  pb::OrderType type = pb::ORDER_TYPE_UNSPECIFIED;
  pb::TimeInForce tif = pb::TIME_IN_FORCE_UNSPECIFIED;
  Price limit_price = 0;
  Quantity quantity = 0;
  std::int64_t expire_at_ms = 0;

  [[nodiscard]] std::string fingerprint() const;
};

struct CancelCommand {
  std::string account_id;
  std::string idempotency_key;
  OrderId order_id = 0;

  [[nodiscard]] std::string fingerprint() const;
};

struct DepositCommand {
  std::string account_id;
  std::string idempotency_key;
  Money amount = 0;

  [[nodiscard]] std::string fingerprint() const;
};

// Simulated funds and inventory every new account starts with.
struct AccountGrant {
  Money cash = 10'000'000;   // 100,000.00
  Quantity inventory = 500;  // of every instrument
};

// A planned state transition. Nothing has happened until the batch is durably
// logged and applied. An empty batch means the command changes nothing.
struct Plan {
  pb::EventBatch batch;
  pb::CommandOutcome outcome;
};

// Planning is pure: it reads the state and never changes it, so a failed log
// write leaves nothing to roll back.
[[nodiscard]] Plan plan_genesis(const std::string& engine_id,
                                const std::vector<pb::Instrument>& instruments,
                                std::int64_t now_ms);
[[nodiscard]] Plan plan_open_account(const State& state, const std::string& account_id,
                                     const AccountGrant& grant, std::int64_t now_ms);
[[nodiscard]] Plan plan_deposit(const State& state, const DepositCommand& command,
                                std::int64_t now_ms);
// The account must exist.
[[nodiscard]] Plan plan_submit(const State& state, const SubmitCommand& command,
                               std::int64_t now_ms);
[[nodiscard]] Plan plan_cancel(const State& state, const CancelCommand& command,
                               std::int64_t now_ms);
[[nodiscard]] Plan plan_expiry(const State& state, std::int64_t now_ms);
[[nodiscard]] Plan plan_instrument_status(const State& state, const std::string& symbol,
                                          pb::InstrumentStatus status, std::int64_t now_ms);

// The simulated instruments used when a new engine is initialised.
[[nodiscard]] std::vector<pb::Instrument> default_instruments();

}  // namespace mp
