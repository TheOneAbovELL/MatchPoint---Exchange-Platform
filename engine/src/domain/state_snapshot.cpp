#include <algorithm>
#include <stdexcept>
#include <vector>

#include "mp/domain/state.hpp"

namespace mp {
namespace {

template <typename Levels>
void write_levels(const Levels& levels,
                  google::protobuf::RepeatedPtrField<pb::SnapshotLevel>* out) {
  for (const auto& [price, level] : levels) {
    pb::SnapshotLevel* snapshot = out->Add();
    snapshot->set_price(price);
    for (const Order* order : level.queue) snapshot->add_order_ids(order->id);
  }
}

}  // namespace

pb::Snapshot State::to_snapshot() const {
  pb::Snapshot out;
  out.set_engine_id(engine_id_);
  out.set_last_sequence(last_sequence_);
  out.set_next_order_id(next_order_id_);
  out.set_next_trade_id(next_trade_id_);

  for (const auto& [symbol, instrument] : instruments_) {
    pb::SnapshotInstrument* snapshot = out.add_instruments();
    *snapshot->mutable_instrument() = instrument.config;
    write_levels(instrument.book.bids(), snapshot->mutable_bids());
    write_levels(instrument.book.asks(), snapshot->mutable_asks());
    snapshot->set_book_sequence(instrument.book_sequence);
    snapshot->set_last_price(instrument.last_price);
    snapshot->set_traded_volume(instrument.traded_volume);
    snapshot->set_trade_count(instrument.trade_count);
  }

  std::vector<const std::pair<const std::string, Account>*> accounts;
  accounts.reserve(ledger_.accounts().size());
  for (const auto& entry : ledger_.accounts()) accounts.push_back(&entry);
  std::sort(accounts.begin(), accounts.end(),
            [](const auto* a, const auto* b) { return a->first < b->first; });
  for (const auto* entry : accounts) {
    pb::SnapshotAccount* snapshot = out.add_accounts();
    snapshot->set_account_id(entry->first);
    snapshot->set_currency(entry->second.currency);
    snapshot->set_updated_sequence(entry->second.updated_sequence);
    for (const auto& [asset, balance] : entry->second.balances) {
      pb::SnapshotBalance* b = snapshot->add_balances();
      b->set_asset(asset);
      b->set_available(balance.available);
      b->set_reserved(balance.reserved);
    }
    for (const auto& [instrument, position] : entry->second.positions) {
      pb::SnapshotPosition* p = snapshot->add_positions();
      p->set_instrument(instrument);
      p->set_cost_basis(position.cost_basis);
      p->set_realized_pnl(position.realized_pnl);
    }
  }

  std::vector<OrderId> ids;
  ids.reserve(orders_.size());
  for (const auto& [id, order] : orders_) ids.push_back(id);
  std::sort(ids.begin(), ids.end());
  for (const OrderId id : ids) to_proto(orders_.at(id), out.add_orders());

  for (const auto& [key, record] : commands_) *out.add_commands() = record;
  return out;
}

State State::from_snapshot(const pb::Snapshot& in) {
  State state;
  state.engine_id_ = in.engine_id();
  state.last_sequence_ = in.last_sequence();
  state.next_order_id_ = in.next_order_id();
  state.next_trade_id_ = in.next_trade_id();

  for (const auto& order : in.orders()) {
    const auto [it, inserted] = state.orders_.emplace(order.order_id(), from_proto(order));
    if (!inserted) throw std::runtime_error("snapshot: duplicate order");
    if (it->second.open()) state.index_open_order(it->second);
    // Only accepted orders claim a client order id; rejected ones do not.
    if (it->second.status != pb::ORDER_STATUS_REJECTED && !it->second.client_order_id.empty()) {
      state.client_order_ids_.insert({it->second.account_id, it->second.client_order_id});
    }
  }

  for (const auto& snapshot : in.instruments()) {
    InstrumentState& instrument = state.instruments_[snapshot.instrument().symbol()];
    instrument.config = snapshot.instrument();
    instrument.book_sequence = snapshot.book_sequence();
    instrument.last_price = snapshot.last_price();
    instrument.traded_volume = snapshot.traded_volume();
    instrument.trade_count = snapshot.trade_count();
    for (const auto* side : {&snapshot.bids(), &snapshot.asks()}) {
      for (const auto& level : *side) {
        for (const OrderId id : level.order_ids()) {
          Order& order = state.mutable_order(id);
          if (!order.open() || order.limit_price != level.price()) {
            throw std::runtime_error("snapshot: book entry disagrees with its order");
          }
          instrument.book.add(order);
        }
      }
    }
  }

  for (const auto& snapshot : in.accounts()) {
    state.ledger_.open(snapshot.account_id(), snapshot.currency());
    Account& account = state.ledger_.at(snapshot.account_id());
    account.updated_sequence = snapshot.updated_sequence();
    for (const auto& b : snapshot.balances()) {
      account.balances[b.asset()] = Balance{b.available(), b.reserved()};
    }
    for (const auto& p : snapshot.positions()) {
      account.positions[p.instrument()] = Position{p.cost_basis(), p.realized_pnl()};
    }
  }

  for (const auto& record : in.commands()) {
    state.commands_.emplace(std::pair{record.account_id(), record.idempotency_key()}, record);
  }
  return state;
}

}  // namespace mp
