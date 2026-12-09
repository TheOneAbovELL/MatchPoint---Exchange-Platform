#include <map>
#include <string>
#include <utility>
#include <vector>

#include "mp/domain/state.hpp"

namespace mp {

std::vector<std::string> State::check_invariants() const {
  std::vector<std::string> violations;
  const auto fail = [&violations](std::string message) {
    violations.push_back(std::move(message));
  };

  // Reservations that open orders require, per (account, asset).
  std::map<std::pair<std::string, std::string>, Money> required;
  std::size_t open_orders = 0;
  std::size_t resting_orders = 0;

  for (const auto& [id, order] : orders_) {
    const std::string tag = "order " + std::to_string(id) + ": ";
    if (order.filled < 0 || order.remaining < 0) fail(tag + "negative quantity");
    // A rejected order keeps the quantity that was asked for, even a nonsensical
    // one, but has nothing filled and nothing outstanding.
    if (order.status != pb::ORDER_STATUS_REJECTED &&
        order.filled + order.remaining != order.quantity) {
      fail(tag + "filled + remaining differs from quantity");
    }
    if (order.status == pb::ORDER_STATUS_FILLED && order.remaining != 0) {
      fail(tag + "filled with quantity remaining");
    }
    if (order.status == pb::ORDER_STATUS_REJECTED && (order.filled != 0 || order.remaining != 0)) {
      fail(tag + "rejected order has fills or an outstanding quantity");
    }
    if (order.open()) {
      ++open_orders;
      if (order.remaining == 0) fail(tag + "open with nothing remaining");
      if (!order.resting) fail(tag + "open but not in the book");
      if (order.side == pb::SIDE_BUY) {
        required[{order.account_id, kCashAsset}] += order.limit_price * order.remaining;
      } else {
        required[{order.account_id, order.instrument}] += order.remaining;
      }
    } else if (order.resting) {
      fail(tag + "closed but still in the book");
    }
  }

  for (const auto& [symbol, instrument] : instruments_) {
    const auto check_side = [&](const auto& levels, pb::Side side) {
      for (const auto& [price, level] : levels) {
        Quantity total = 0;
        Sequence previous = 0;
        for (const Order* order : level.queue) {
          ++resting_orders;
          total += order->remaining;
          if (order->side != side || order->limit_price != price || order->instrument != symbol) {
            fail(symbol + ": order " + std::to_string(order->id) + " is in the wrong level");
          }
          if (order->created_sequence <= previous) fail(symbol + ": time priority violated");
          previous = order->created_sequence;
        }
        if (total != level.total) fail(symbol + ": level total mismatch");
        if (level.queue.empty()) fail(symbol + ": empty price level");
      }
    };
    check_side(instrument.book.bids(), pb::SIDE_BUY);
    check_side(instrument.book.asks(), pb::SIDE_SELL);
    const Price bid = instrument.book.best_bid();
    const Price ask = instrument.book.best_ask();
    if (bid != 0 && ask != 0 && bid >= ask) fail(symbol + ": book is crossed");
  }
  if (resting_orders != open_orders) fail("book and order index disagree on open orders");
  if (open_order_count() != open_orders) fail("account index disagrees on open orders");

  // Every asset is conserved: all accounts, including SYSTEM, sum to zero.
  std::map<std::string, Money> totals;
  for (const auto& [account_id, account] : ledger_.accounts()) {
    for (const auto& [asset, balance] : account.balances) {
      totals[asset] += balance.available + balance.reserved;
      if (account_id == kSystemAccount) continue;
      if (balance.available < 0) fail(account_id + ": negative available " + asset);
      if (balance.reserved < 0) fail(account_id + ": negative reserved " + asset);
      const auto it = required.find({account_id, asset});
      const Money expected = it == required.end() ? 0 : it->second;
      if (balance.reserved != expected) {
        fail(account_id + ": reserved " + asset + " is " + std::to_string(balance.reserved) +
             ", open orders require " + std::to_string(expected));
      }
    }
    if (account_id == kSystemAccount) continue;
    for (const auto& [instrument, position] : account.positions) {
      const Balance held = account.balance(instrument);
      if (position.cost_basis < 0) fail(account_id + ": negative cost basis " + instrument);
      if (held.available + held.reserved == 0 && position.cost_basis != 0) {
        fail(account_id + ": cost basis without a holding in " + instrument);
      }
    }
  }
  for (const auto& [asset, total] : totals) {
    if (total != 0) fail("ledger does not balance for " + asset + ": " + std::to_string(total));
  }
  for (const auto& [key, amount] : required) {
    const Account* account = ledger_.find(key.first);
    if (account == nullptr || account->balance(key.second).reserved != amount) {
      fail(key.first + ": open orders are not backed for " + key.second);
    }
  }
  return violations;
}

}  // namespace mp
