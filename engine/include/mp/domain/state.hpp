#pragma once

#include <map>
#include <set>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "mp/domain/types.hpp"
#include "mp/ledger/ledger.hpp"
#include "mp/orderbook/order_book.hpp"

namespace mp {

struct InstrumentState {
  pb::Instrument config;
  OrderBook book;
  Sequence book_sequence = 0;
  Price last_price = 0;
  Quantity traded_volume = 0;
  std::uint64_t trade_count = 0;

  [[nodiscard]] Price mark_price() const {
    return last_price != 0 ? last_price : config.reference_price();
  }
};

// The whole authoritative state of the engine.
//
// apply() is the only mutator, and it is used both for live commits and for
// replay, so a replayed log cannot diverge from what happened. It throws on
// anything inconsistent; callers treat that as unrecoverable.
class State {
 public:
  State() = default;
  State(const State&) = delete;
  State& operator=(const State&) = delete;
  State(State&&) = default;
  State& operator=(State&&) = default;

  void apply(const pb::EventBatch& batch);

  [[nodiscard]] const std::string& engine_id() const { return engine_id_; }
  [[nodiscard]] Sequence last_sequence() const { return last_sequence_; }
  [[nodiscard]] OrderId next_order_id() const { return next_order_id_; }
  [[nodiscard]] std::uint64_t next_trade_id() const { return next_trade_id_; }
  [[nodiscard]] const Ledger& ledger() const { return ledger_; }
  [[nodiscard]] const std::map<std::string, InstrumentState>& instruments() const {
    return instruments_;
  }
  [[nodiscard]] const InstrumentState* instrument(const std::string& symbol) const;
  [[nodiscard]] const Order* order(OrderId id) const;
  [[nodiscard]] const std::unordered_map<OrderId, Order>& orders() const { return orders_; }
  [[nodiscard]] bool client_order_id_used(const std::string& account_id,
                                          const std::string& client_order_id) const;
  [[nodiscard]] const pb::CommandRecord* command(const std::string& account_id,
                                                 const std::string& idempotency_key) const;
  // Open orders of one account, oldest first.
  [[nodiscard]] std::vector<const Order*> open_orders(const std::string& account_id) const;
  [[nodiscard]] std::size_t open_order_count() const;
  // Good-till-date orders due at now_ms, ordered by expiry then id.
  [[nodiscard]] std::vector<OrderId> due_expiries(std::int64_t now_ms) const;

  // Canonical serialisable form.
  [[nodiscard]] pb::Snapshot to_snapshot() const;
  [[nodiscard]] static State from_snapshot(const pb::Snapshot& snapshot);

  // Full O(state) verification of the accounting and book invariants. Returns
  // one line per violation; empty means consistent.
  [[nodiscard]] std::vector<std::string> check_invariants() const;

 private:
  friend struct StateTestAccess;  // lets tests corrupt state to prove detection

  void apply_event(const pb::Event& event);
  void set_order(const pb::Order& next);
  Order& mutable_order(OrderId id);
  InstrumentState& mutable_instrument(const std::string& symbol);
  void index_open_order(const Order& order);
  void unindex_open_order(const Order& order);

  std::string engine_id_;
  Sequence last_sequence_ = 0;
  OrderId next_order_id_ = 1;
  std::uint64_t next_trade_id_ = 1;
  std::map<std::string, InstrumentState> instruments_;
  Ledger ledger_;
  std::unordered_map<OrderId, Order> orders_;  // node based: addresses are stable
  std::unordered_map<std::string, std::set<OrderId>> open_by_account_;
  std::set<std::pair<std::int64_t, OrderId>> expiries_;
  std::set<std::pair<std::string, std::string>> client_order_ids_;
  std::map<std::pair<std::string, std::string>, pb::CommandRecord> commands_;
};

}  // namespace mp
