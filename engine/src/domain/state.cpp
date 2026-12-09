#include "mp/domain/state.hpp"

#include <stdexcept>

namespace mp {

const InstrumentState* State::instrument(const std::string& symbol) const {
  const auto it = instruments_.find(symbol);
  return it == instruments_.end() ? nullptr : &it->second;
}

InstrumentState& State::mutable_instrument(const std::string& symbol) {
  const auto it = instruments_.find(symbol);
  if (it == instruments_.end()) throw std::logic_error("state: unknown instrument " + symbol);
  return it->second;
}

const Order* State::order(OrderId id) const {
  const auto it = orders_.find(id);
  return it == orders_.end() ? nullptr : &it->second;
}

Order& State::mutable_order(OrderId id) {
  const auto it = orders_.find(id);
  if (it == orders_.end()) throw std::logic_error("state: unknown order " + std::to_string(id));
  return it->second;
}

bool State::client_order_id_used(const std::string& account_id,
                                 const std::string& client_order_id) const {
  return client_order_ids_.contains({account_id, client_order_id});
}

const pb::CommandRecord* State::command(const std::string& account_id,
                                        const std::string& idempotency_key) const {
  const auto it = commands_.find({account_id, idempotency_key});
  return it == commands_.end() ? nullptr : &it->second;
}

std::vector<const Order*> State::open_orders(const std::string& account_id) const {
  std::vector<const Order*> result;
  const auto it = open_by_account_.find(account_id);
  if (it == open_by_account_.end()) return result;
  result.reserve(it->second.size());
  for (const OrderId id : it->second) result.push_back(order(id));
  return result;
}

std::size_t State::open_order_count() const {
  std::size_t count = 0;
  for (const auto& [account, ids] : open_by_account_) count += ids.size();
  return count;
}

std::vector<OrderId> State::due_expiries(std::int64_t now_ms) const {
  std::vector<OrderId> due;
  for (const auto& [expire_at, id] : expiries_) {
    if (expire_at > now_ms) break;
    due.push_back(id);
  }
  return due;
}

void State::index_open_order(const Order& order) {
  open_by_account_[order.account_id].insert(order.id);
  if (order.tif == pb::TIME_IN_FORCE_GTD) expiries_.insert({order.expire_at_ms, order.id});
}

void State::unindex_open_order(const Order& order) {
  const auto it = open_by_account_.find(order.account_id);
  if (it != open_by_account_.end()) {
    it->second.erase(order.id);
    if (it->second.empty()) open_by_account_.erase(it);
  }
  if (order.tif == pb::TIME_IN_FORCE_GTD) expiries_.erase({order.expire_at_ms, order.id});
}

// Moves an existing order to its next state, enforcing the lifecycle.
void State::set_order(const pb::Order& next) {
  Order& current = mutable_order(next.order_id());
  if (!is_legal_transition(current.status, next.status())) {
    throw std::logic_error("state: illegal transition for order " + std::to_string(current.id));
  }
  if (next.filled_quantity() + next.remaining_quantity() != next.quantity() ||
      next.filled_quantity() < current.filled || next.remaining_quantity() < 0) {
    throw std::logic_error("state: inconsistent quantities for order " +
                           std::to_string(current.id));
  }
  current.filled = next.filled_quantity();
  current.remaining = next.remaining_quantity();
  current.status = next.status();
  current.close_reason = next.close_reason();
  current.updated_sequence = next.updated_sequence();
}

void State::apply_event(const pb::Event& event) {
  if (event.sequence() != last_sequence_ + 1) {
    throw std::logic_error("state: sequence gap, expected " + std::to_string(last_sequence_ + 1) +
                           " got " + std::to_string(event.sequence()));
  }
  switch (event.body_case()) {
    case pb::Event::kEngineInitialized: {
      const auto& body = event.engine_initialized();
      if (!engine_id_.empty()) throw std::logic_error("state: initialised twice");
      engine_id_ = body.engine_id();
      for (const auto& instrument : body.instruments()) {
        instruments_[instrument.symbol()].config = instrument;
      }
      ledger_.open(kSystemAccount, kCurrency);
      break;
    }
    case pb::Event::kAccountOpened:
      ledger_.open(event.account_opened().account_id(), event.account_opened().currency());
      break;
    case pb::Event::kFundsDeposited:
      break;  // the postings are the whole effect
    case pb::Event::kInventoryDeposited: {
      const auto& body = event.inventory_deposited();
      ledger_.at(body.account_id()).positions[body.instrument()].cost_basis += body.cost_basis();
      break;
    }
    case pb::Event::kOrderAccepted:
    case pb::Event::kOrderRejected: {
      const bool accepted = event.body_case() == pb::Event::kOrderAccepted;
      const auto& proto =
          accepted ? event.order_accepted().order() : event.order_rejected().order();
      Order order = from_proto(proto);
      if (!is_legal_transition(pb::ORDER_STATUS_UNSPECIFIED, order.status) ||
          order.id != next_order_id_) {
        throw std::logic_error("state: invalid new order " + std::to_string(order.id));
      }
      next_order_id_ = order.id + 1;
      const auto [it, inserted] = orders_.emplace(order.id, std::move(order));
      if (!inserted) throw std::logic_error("state: duplicate order id");
      if (accepted) {
        index_open_order(it->second);
        if (!it->second.client_order_id.empty()) {
          client_order_ids_.insert({it->second.account_id, it->second.client_order_id});
        }
      }
      break;
    }
    case pb::Event::kOrderRested: {
      Order& order = mutable_order(event.order_rested().order_id());
      if (!order.open()) throw std::logic_error("state: resting a closed order");
      mutable_instrument(order.instrument).book.add(order);
      break;
    }
    case pb::Event::kTradeExecuted: {
      const auto& trade = event.trade_executed();
      if (trade.trade_id() != next_trade_id_) throw std::logic_error("state: trade id gap");
      next_trade_id_ = trade.trade_id() + 1;
      InstrumentState& instrument = mutable_instrument(trade.instrument());

      set_order(trade.maker_order());
      set_order(trade.taker_order());
      Order& maker = mutable_order(trade.maker_order().order_id());
      Order& taker = mutable_order(trade.taker_order().order_id());
      instrument.book.reduce(maker, trade.quantity());
      if (!maker.open()) unindex_open_order(maker);
      if (!taker.open()) unindex_open_order(taker);

      ledger_.at(trade.buyer_account_id()).positions[trade.instrument()].cost_basis +=
          trade.price() * trade.quantity();
      Position& sold = ledger_.at(trade.seller_account_id()).positions[trade.instrument()];
      sold.cost_basis -= trade.seller_cost_removed();
      sold.realized_pnl += trade.seller_realized_pnl();

      instrument.last_price = trade.price();
      instrument.traded_volume += trade.quantity();
      ++instrument.trade_count;
      break;
    }
    case pb::Event::kOrderClosed: {
      const auto& next = event.order_closed().order();
      Order& order = mutable_order(next.order_id());
      if (order.resting) mutable_instrument(order.instrument).book.remove(order);
      set_order(next);
      unindex_open_order(order);
      break;
    }
    case pb::Event::kInstrumentStatusChanged: {
      const auto& body = event.instrument_status_changed();
      mutable_instrument(body.instrument()).config.set_status(body.status());
      break;
    }
    case pb::Event::BODY_NOT_SET:
      throw std::logic_error("state: event without a body (written by a newer version?)");
  }
  for (const auto& posting : event.postings()) ledger_.apply(posting, event.sequence());
  last_sequence_ = event.sequence();
}

void State::apply(const pb::EventBatch& batch) {
  for (const auto& event : batch.events()) apply_event(event);
  for (const auto& delta : batch.book_deltas()) {
    InstrumentState& instrument = mutable_instrument(delta.instrument());
    if (delta.book_sequence() != instrument.book_sequence + 1) {
      throw std::logic_error("state: book sequence gap on " + delta.instrument());
    }
    instrument.book_sequence = delta.book_sequence();
  }
  if (batch.has_command()) {
    const auto& record = batch.command();
    const auto [it, inserted] =
        commands_.emplace(std::pair{record.account_id(), record.idempotency_key()}, record);
    if (!inserted) throw std::logic_error("state: duplicate idempotency record");
  }
}

}  // namespace mp
