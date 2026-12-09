#include "mp/matching/planner.hpp"

#include <algorithm>
#include <map>
#include <stdexcept>
#include <utility>

namespace mp {
namespace {

// Collects the events of one command, together with an overlay of the values
// that later events in the same batch depend on.
class BatchBuilder {
 public:
  BatchBuilder(const State& state, std::int64_t now_ms)
      : state_(state), next_sequence_(state.last_sequence() + 1) {
    plan_.batch.set_engine_id(state.engine_id());
    plan_.batch.set_timestamp_ms(now_ms);
  }

  [[nodiscard]] Sequence next_sequence() const { return next_sequence_; }

  pb::Event* add() {
    pb::Event* event = plan_.batch.add_events();
    event->set_sequence(next_sequence_++);
    return event;
  }

  static void post(pb::Event* event, const std::string& account, const std::string& asset,
                   pb::Bucket bucket, Money amount) {
    if (amount == 0) return;
    pb::Posting* posting = event->add_postings();
    posting->set_account_id(account);
    posting->set_asset(asset);
    posting->set_bucket(bucket);
    posting->set_amount(amount);
  }

  // Moves an amount between the two buckets of one balance.
  static void move(pb::Event* event, const std::string& account, const std::string& asset,
                   pb::Bucket from, pb::Bucket to, Money amount) {
    post(event, account, asset, from, -amount);
    post(event, account, asset, to, amount);
  }

  void touch(const std::string& instrument, pb::Side side, Price price, Quantity quantity,
             int orders) {
    Change& change = levels_[instrument][{side, price}];
    change.quantity += quantity;
    change.orders += orders;
  }

  // Quantity and cost held by an account, as of the events planned so far.
  struct Holding {
    Quantity quantity = 0;
    Money cost = 0;
  };
  Holding& holding(const std::string& account_id, const std::string& instrument) {
    auto [it, inserted] = holdings_.try_emplace({account_id, instrument});
    if (inserted) {
      const Account* account = state_.ledger().find(account_id);
      if (account == nullptr) throw std::logic_error("planner: unknown account " + account_id);
      const Balance balance = account->balance(instrument);
      it->second.quantity = balance.available + balance.reserved;
      it->second.cost = account->position(instrument).cost_basis;
    }
    return it->second;
  }

  void record(const std::string& account_id, const std::string& key,
              const std::string& fingerprint) {
    if (key.empty()) return;
    pb::CommandRecord* record = plan_.batch.mutable_command();
    record->set_account_id(account_id);
    record->set_idempotency_key(key);
    record->set_fingerprint(fingerprint);
    plan_.outcome.set_sequence(next_sequence_ - 1);
    *record->mutable_outcome() = plan_.outcome;
  }

  pb::CommandOutcome& outcome() { return plan_.outcome; }

  Plan finish() {
    for (const auto& [symbol, changes] : levels_) {
      const InstrumentState* instrument = state_.instrument(symbol);
      pb::BookDelta* delta = plan_.batch.add_book_deltas();
      delta->set_instrument(symbol);
      delta->set_book_sequence(instrument->book_sequence + 1);
      for (const auto& [key, change] : changes) {
        const auto [side, price] = key;
        const PriceLevel* level = instrument->book.level(side, price);
        const Quantity quantity = (level ? level->total : 0) + change.quantity;
        const auto count = static_cast<int>(level ? level->queue.size() : 0) + change.orders;
        pb::BookLevel* out = side == pb::SIDE_BUY ? delta->add_bids() : delta->add_asks();
        out->set_price(price);
        out->set_quantity(quantity);
        out->set_order_count(static_cast<std::uint32_t>(count));
      }
    }
    plan_.outcome.set_sequence(plan_.batch.events_size() == 0 ? state_.last_sequence()
                                                              : next_sequence_ - 1);
    return std::move(plan_);
  }

 private:
  struct Change {
    Quantity quantity = 0;
    int orders = 0;
  };

  const State& state_;
  Sequence next_sequence_;
  Plan plan_;
  std::map<std::string, std::map<std::pair<pb::Side, Price>, Change>> levels_;
  std::map<std::pair<std::string, std::string>, Holding> holdings_;
};

pb::Side opposite(pb::Side side) { return side == pb::SIDE_BUY ? pb::SIDE_SELL : pb::SIDE_BUY; }

bool crosses(pb::Side taker, Price limit, Price resting) {
  return taker == pb::SIDE_BUY ? resting <= limit : resting >= limit;
}

// The worst price a market order may reach, rounded towards the best price so
// the protection is never looser than configured.
Price protection_price(pb::Side side, Price best, const pb::Instrument& instrument) {
  const Price band = best * kMarketProtectionBps / 10'000;
  const Price tick = instrument.tick_size();
  if (side == pb::SIDE_BUY) {
    const Price bound = (best + band) / tick * tick;
    return std::min(bound, instrument.max_price() / tick * tick);
  }
  const Price bound = (best - band + tick - 1) / tick * tick;
  return std::max(bound, tick);
}

// Can the whole quantity fill right now? Stops at the account's own orders,
// because self-trade prevention would stop the real match there too.
bool fully_fillable(const OrderBook& book, const Order& taker) {
  Quantity available = 0;
  book.walk(opposite(taker.side), [&](Price price, const Order& maker) {
    if (!crosses(taker.side, taker.limit_price, price)) return false;
    if (maker.account_id == taker.account_id) return false;
    available += maker.remaining;
    return available < taker.quantity;
  });
  return available >= taker.quantity;
}

pb::RejectReason validate(const State& state, const SubmitCommand& command, const Order& order,
                          std::int64_t now_ms) {
  const InstrumentState* instrument = state.instrument(command.instrument);
  if (instrument == nullptr) return pb::REJECT_REASON_UNKNOWN_INSTRUMENT;
  const pb::Instrument& config = instrument->config;

  if (order.side != pb::SIDE_BUY && order.side != pb::SIDE_SELL) {
    return pb::REJECT_REASON_INVALID_ORDER;
  }
  if (order.type == pb::ORDER_TYPE_MARKET) {
    if (order.tif != pb::TIME_IN_FORCE_IOC && order.tif != pb::TIME_IN_FORCE_FOK) {
      return pb::REJECT_REASON_INVALID_ORDER;  // a market order may never rest
    }
    if (command.limit_price != 0) return pb::REJECT_REASON_INVALID_ORDER;
  } else if (order.type != pb::ORDER_TYPE_LIMIT) {
    return pb::REJECT_REASON_INVALID_ORDER;
  } else if (order.tif < pb::TIME_IN_FORCE_GTC || order.tif > pb::TIME_IN_FORCE_GTD) {
    return pb::REJECT_REASON_INVALID_ORDER;
  }

  if (config.status() != pb::INSTRUMENT_STATUS_ACTIVE) return pb::REJECT_REASON_INSTRUMENT_HALTED;
  if (order.quantity <= 0 || order.quantity < config.min_quantity()) {
    return pb::REJECT_REASON_INVALID_QUANTITY;
  }
  if (order.quantity > config.max_quantity()) return pb::REJECT_REASON_MAX_ORDER_SIZE;

  if (order.type == pb::ORDER_TYPE_LIMIT) {
    if (command.limit_price <= 0 || command.limit_price > config.max_price()) {
      return pb::REJECT_REASON_INVALID_PRICE;
    }
    if (command.limit_price % config.tick_size() != 0) return pb::REJECT_REASON_INVALID_TICK;
  }
  if (order.tif == pb::TIME_IN_FORCE_GTD) {
    if (order.expire_at_ms <= now_ms) return pb::REJECT_REASON_INVALID_EXPIRY;
  } else if (order.expire_at_ms != 0) {
    return pb::REJECT_REASON_INVALID_EXPIRY;
  }
  if (!order.client_order_id.empty() &&
      state.client_order_id_used(order.account_id, order.client_order_id)) {
    return pb::REJECT_REASON_DUPLICATE_CLIENT_ORDER_ID;
  }
  return pb::REJECT_REASON_UNSPECIFIED;
}

// Cancels or expires an open order and releases exactly what is unfilled.
void close_order(BatchBuilder& builder, Order& order, pb::OrderStatus status,
                 pb::CloseReason reason) {
  pb::Event* event = builder.add();
  order.status = status;
  order.close_reason = reason;
  order.updated_sequence = event->sequence();
  to_proto(order, event->mutable_order_closed()->mutable_order());
  if (order.side == pb::SIDE_BUY) {
    BatchBuilder::move(event, order.account_id, kCashAsset, pb::BUCKET_RESERVED,
                       pb::BUCKET_AVAILABLE, order.limit_price * order.remaining);
  } else {
    BatchBuilder::move(event, order.account_id, order.instrument, pb::BUCKET_RESERVED,
                       pb::BUCKET_AVAILABLE, order.remaining);
  }
}

void fill(Order& order, Quantity quantity, Sequence sequence) {
  order.filled += quantity;
  order.remaining -= quantity;
  order.status = order.remaining == 0 ? pb::ORDER_STATUS_FILLED : pb::ORDER_STATUS_PARTIALLY_FILLED;
  order.updated_sequence = sequence;
}

void execute(BatchBuilder& builder, std::uint64_t trade_id, Order& taker, Order maker, Price price,
             Quantity quantity) {
  pb::Event* event = builder.add();
  fill(taker, quantity, event->sequence());
  fill(maker, quantity, event->sequence());

  const bool taker_buys = taker.side == pb::SIDE_BUY;
  const Order& buy = taker_buys ? taker : maker;
  const Order& sell = taker_buys ? maker : taker;
  const Money value = price * quantity;

  auto& seller = builder.holding(sell.account_id, sell.instrument);
  if (seller.quantity < quantity) throw std::logic_error("planner: seller lacks inventory");
  // Average cost. Selling everything removes the whole basis, so rounding can
  // never leave a residue on an empty position.
  const Money removed =
      quantity == seller.quantity
          ? seller.cost
          : static_cast<Money>(static_cast<__int128>(seller.cost) * quantity / seller.quantity);
  seller.quantity -= quantity;
  seller.cost -= removed;
  auto& buyer = builder.holding(buy.account_id, buy.instrument);
  buyer.quantity += quantity;
  buyer.cost += value;

  pb::TradeExecuted* trade = event->mutable_trade_executed();
  trade->set_trade_id(trade_id);
  trade->set_instrument(taker.instrument);
  trade->set_price(price);
  trade->set_quantity(quantity);
  trade->set_aggressor_side(taker.side);
  trade->set_buy_order_id(buy.id);
  trade->set_sell_order_id(sell.id);
  trade->set_buyer_account_id(buy.account_id);
  trade->set_seller_account_id(sell.account_id);
  to_proto(maker, trade->mutable_maker_order());
  to_proto(taker, trade->mutable_taker_order());
  trade->set_seller_cost_removed(removed);
  trade->set_seller_realized_pnl(value - removed);

  // Cash: buyer's reservation pays the seller.
  BatchBuilder::post(event, buy.account_id, kCashAsset, pb::BUCKET_RESERVED, -value);
  BatchBuilder::post(event, sell.account_id, kCashAsset, pb::BUCKET_AVAILABLE, value);
  // Price improvement: the buyer reserved at its limit but paid less.
  BatchBuilder::move(event, buy.account_id, kCashAsset, pb::BUCKET_RESERVED, pb::BUCKET_AVAILABLE,
                     (buy.limit_price - price) * quantity);
  // Inventory: seller's reservation is delivered to the buyer.
  BatchBuilder::post(event, sell.account_id, sell.instrument, pb::BUCKET_RESERVED, -quantity);
  BatchBuilder::post(event, buy.account_id, buy.instrument, pb::BUCKET_AVAILABLE, quantity);

  pb::Fill* summary = builder.outcome().add_fills();
  summary->set_trade_id(trade_id);
  summary->set_price(price);
  summary->set_quantity(quantity);

  builder.touch(maker.instrument, maker.side, maker.limit_price, -quantity,
                maker.remaining == 0 ? -1 : 0);
}

}  // namespace

std::string SubmitCommand::fingerprint() const {
  return "submit|" + instrument + '|' + std::to_string(side) + '|' + std::to_string(type) + '|' +
         std::to_string(tif) + '|' + std::to_string(limit_price) + '|' + std::to_string(quantity) +
         '|' + std::to_string(expire_at_ms) + '|' + client_order_id;
}

std::string CancelCommand::fingerprint() const { return "cancel|" + std::to_string(order_id); }

std::string DepositCommand::fingerprint() const { return "deposit|" + std::to_string(amount); }

Plan plan_genesis(const std::string& engine_id, const std::vector<pb::Instrument>& instruments,
                  std::int64_t now_ms) {
  Plan plan;
  plan.batch.set_engine_id(engine_id);
  plan.batch.set_timestamp_ms(now_ms);
  pb::Event* event = plan.batch.add_events();
  event->set_sequence(1);
  auto* body = event->mutable_engine_initialized();
  body->set_engine_id(engine_id);
  for (const auto& instrument : instruments) *body->add_instruments() = instrument;
  plan.outcome.set_sequence(1);
  return plan;
}

Plan plan_open_account(const State& state, const std::string& account_id, const AccountGrant& grant,
                       std::int64_t now_ms) {
  BatchBuilder builder(state, now_ms);
  if (state.ledger().has(account_id)) return builder.finish();  // already open

  pb::Event* opened = builder.add();
  opened->mutable_account_opened()->set_account_id(account_id);
  opened->mutable_account_opened()->set_currency(kCurrency);

  if (grant.cash > 0) {
    pb::Event* event = builder.add();
    event->mutable_funds_deposited()->set_account_id(account_id);
    event->mutable_funds_deposited()->set_amount(grant.cash);
    BatchBuilder::post(event, kSystemAccount, kCashAsset, pb::BUCKET_AVAILABLE, -grant.cash);
    BatchBuilder::post(event, account_id, kCashAsset, pb::BUCKET_AVAILABLE, grant.cash);
  }
  if (grant.inventory > 0) {
    for (const auto& [symbol, instrument] : state.instruments()) {
      pb::Event* event = builder.add();
      auto* body = event->mutable_inventory_deposited();
      body->set_account_id(account_id);
      body->set_instrument(symbol);
      body->set_quantity(grant.inventory);
      body->set_cost_basis(grant.inventory * instrument.config.reference_price());
      BatchBuilder::post(event, kSystemAccount, symbol, pb::BUCKET_AVAILABLE, -grant.inventory);
      BatchBuilder::post(event, account_id, symbol, pb::BUCKET_AVAILABLE, grant.inventory);
    }
  }
  return builder.finish();
}

Plan plan_deposit(const State& state, const DepositCommand& command, std::int64_t now_ms) {
  BatchBuilder builder(state, now_ms);
  const Account* account = state.ledger().find(command.account_id);
  if (account == nullptr) throw std::logic_error("planner: unknown account");
  const Balance cash = account->balance(kCashAsset);
  if (command.amount <= 0 || command.amount > kMaxDeposit ||
      cash.available + cash.reserved + command.amount > kMaxCashPerAccount) {
    builder.outcome().set_reject_reason(pb::REJECT_REASON_DEPOSIT_LIMIT);
    return builder.finish();
  }
  pb::Event* event = builder.add();
  event->mutable_funds_deposited()->set_account_id(command.account_id);
  event->mutable_funds_deposited()->set_amount(command.amount);
  BatchBuilder::post(event, kSystemAccount, kCashAsset, pb::BUCKET_AVAILABLE, -command.amount);
  BatchBuilder::post(event, command.account_id, kCashAsset, pb::BUCKET_AVAILABLE, command.amount);
  builder.record(command.account_id, command.idempotency_key, command.fingerprint());
  return builder.finish();
}

Plan plan_submit(const State& state, const SubmitCommand& command, std::int64_t now_ms) {
  BatchBuilder builder(state, now_ms);
  const Account* account = state.ledger().find(command.account_id);
  if (account == nullptr) throw std::logic_error("planner: unknown account");

  Order order;
  order.id = state.next_order_id();
  order.account_id = command.account_id;
  order.instrument = command.instrument;
  order.client_order_id = command.client_order_id;
  order.side = command.side;
  order.type = command.type;
  order.tif = command.tif;
  if (order.tif == pb::TIME_IN_FORCE_UNSPECIFIED) {
    order.tif = order.type == pb::ORDER_TYPE_MARKET ? pb::TIME_IN_FORCE_IOC : pb::TIME_IN_FORCE_GTC;
  }
  order.limit_price = command.limit_price;
  order.quantity = command.quantity;
  order.remaining = command.quantity;
  order.expire_at_ms = command.expire_at_ms;
  order.created_at_ms = now_ms;
  order.created_sequence = builder.next_sequence();
  order.updated_sequence = order.created_sequence;

  const auto reject = [&](pb::RejectReason reason) {
    order.status = pb::ORDER_STATUS_REJECTED;
    order.reject_reason = reason;
    order.remaining = 0;  // nothing of a rejected order is ever outstanding
    pb::Event* event = builder.add();
    to_proto(order, event->mutable_order_rejected()->mutable_order());
    builder.outcome().set_reject_reason(reason);
    to_proto(order, builder.outcome().mutable_order());
    builder.record(command.account_id, command.idempotency_key, command.fingerprint());
    return builder.finish();
  };

  if (const auto reason = validate(state, command, order, now_ms);
      reason != pb::REJECT_REASON_UNSPECIFIED) {
    return reject(reason);
  }
  const InstrumentState& instrument = *state.instrument(command.instrument);

  if (order.type == pb::ORDER_TYPE_MARKET) {
    const Price best =
        order.side == pb::SIDE_BUY ? instrument.book.best_ask() : instrument.book.best_bid();
    if (best == 0) return reject(pb::REJECT_REASON_NO_LIQUIDITY);
    order.limit_price = protection_price(order.side, best, instrument.config);
  }

  // A buy reserves its worst-case cost, a sell reserves the units themselves.
  const bool buying = order.side == pb::SIDE_BUY;
  const std::string reserve_asset = buying ? kCashAsset : order.instrument;
  const Money reserve_amount = buying ? order.limit_price * order.quantity : order.quantity;
  if (account->balance(reserve_asset).available < reserve_amount) {
    return reject(buying ? pb::REJECT_REASON_INSUFFICIENT_FUNDS
                         : pb::REJECT_REASON_INSUFFICIENT_INVENTORY);
  }
  if (order.tif == pb::TIME_IN_FORCE_FOK && !fully_fillable(instrument.book, order)) {
    return reject(pb::REJECT_REASON_FOK_NOT_FILLABLE);
  }

  order.status = pb::ORDER_STATUS_ACCEPTED;
  {
    pb::Event* event = builder.add();
    to_proto(order, event->mutable_order_accepted()->mutable_order());
    BatchBuilder::move(event, order.account_id, reserve_asset, pb::BUCKET_AVAILABLE,
                       pb::BUCKET_RESERVED, reserve_amount);
  }

  std::uint64_t trade_id = state.next_trade_id();
  bool self_trade = false;
  instrument.book.walk(opposite(order.side), [&](Price price, const Order& maker) {
    if (!crosses(order.side, order.limit_price, price)) return false;
    if (maker.account_id == order.account_id) {
      self_trade = true;  // cancel the newer order rather than trade with itself
      return false;
    }
    execute(builder, trade_id++, order, maker, price, std::min(order.remaining, maker.remaining));
    return order.remaining > 0;
  });

  if (order.remaining > 0) {
    if (self_trade) {
      close_order(builder, order, pb::ORDER_STATUS_CANCELLED,
                  pb::CLOSE_REASON_SELF_TRADE_PREVENTION);
    } else if (order.type == pb::ORDER_TYPE_MARKET) {
      close_order(builder, order, pb::ORDER_STATUS_CANCELLED, pb::CLOSE_REASON_MARKET_REMAINDER);
    } else if (order.tif == pb::TIME_IN_FORCE_IOC) {
      close_order(builder, order, pb::ORDER_STATUS_CANCELLED, pb::CLOSE_REASON_IOC_REMAINDER);
    } else if (order.tif == pb::TIME_IN_FORCE_FOK) {
      throw std::logic_error("planner: fill-or-kill order left a remainder");
    } else {
      builder.add()->mutable_order_rested()->set_order_id(order.id);
      builder.touch(order.instrument, order.side, order.limit_price, order.remaining, 1);
    }
  }

  to_proto(order, builder.outcome().mutable_order());
  builder.record(command.account_id, command.idempotency_key, command.fingerprint());
  return builder.finish();
}

Plan plan_cancel(const State& state, const CancelCommand& command, std::int64_t now_ms) {
  BatchBuilder builder(state, now_ms);
  const Order* found = state.order(command.order_id);
  // Another account's order is reported as missing, so ids cannot be probed.
  if (found == nullptr || found->account_id != command.account_id) {
    builder.outcome().set_reject_reason(pb::REJECT_REASON_ORDER_NOT_FOUND);
    return builder.finish();
  }
  if (!found->open()) {
    builder.outcome().set_reject_reason(pb::REJECT_REASON_ORDER_NOT_CANCELLABLE);
    to_proto(*found, builder.outcome().mutable_order());
    return builder.finish();
  }
  Order order = *found;
  builder.touch(order.instrument, order.side, order.limit_price, -order.remaining, -1);
  close_order(builder, order, pb::ORDER_STATUS_CANCELLED, pb::CLOSE_REASON_USER_REQUEST);
  to_proto(order, builder.outcome().mutable_order());
  builder.record(command.account_id, command.idempotency_key, command.fingerprint());
  return builder.finish();
}

Plan plan_expiry(const State& state, std::int64_t now_ms) {
  BatchBuilder builder(state, now_ms);
  for (const OrderId id : state.due_expiries(now_ms)) {
    Order order = *state.order(id);
    builder.touch(order.instrument, order.side, order.limit_price, -order.remaining, -1);
    close_order(builder, order, pb::ORDER_STATUS_EXPIRED, pb::CLOSE_REASON_EXPIRED);
  }
  return builder.finish();
}

Plan plan_instrument_status(const State& state, const std::string& symbol,
                            pb::InstrumentStatus status, std::int64_t now_ms) {
  BatchBuilder builder(state, now_ms);
  const InstrumentState* instrument = state.instrument(symbol);
  if (instrument == nullptr) {
    builder.outcome().set_reject_reason(pb::REJECT_REASON_UNKNOWN_INSTRUMENT);
  } else if (instrument->config.status() != status) {
    auto* body = builder.add()->mutable_instrument_status_changed();
    body->set_instrument(symbol);
    body->set_status(status);
  }
  return builder.finish();
}

std::vector<pb::Instrument> default_instruments() {
  struct Spec {
    const char* symbol;
    const char* name;
    Price tick;
    Price reference;
  };
  static constexpr Spec kSpecs[] = {
      {"ALPHA", "Alpha Dynamics (simulated)", 1, 10'000},
      {"BETA", "Beta Logistics (simulated)", 5, 25'000},
      {"GAMMA", "Gamma Materials (simulated)", 1, 4'500},
      {"DELTA", "Delta Energy (simulated)", 10, 50'000},
  };
  std::vector<pb::Instrument> instruments;
  for (const Spec& spec : kSpecs) {
    pb::Instrument instrument;
    instrument.set_symbol(spec.symbol);
    instrument.set_display_name(spec.name);
    instrument.set_status(pb::INSTRUMENT_STATUS_ACTIVE);
    instrument.set_tick_size(spec.tick);
    instrument.set_min_quantity(1);
    instrument.set_max_quantity(10'000);
    instrument.set_max_price(10'000'000);  // 100,000.00
    instrument.set_reference_price(spec.reference);
    instruments.push_back(std::move(instrument));
  }
  return instruments;
}

}  // namespace mp
