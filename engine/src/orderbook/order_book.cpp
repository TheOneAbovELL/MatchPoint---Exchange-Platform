#include "mp/orderbook/order_book.hpp"

#include <stdexcept>

namespace mp {
namespace {

template <typename Levels>
void add_to(Levels& levels, Order& order) {
  PriceLevel& level = levels[order.limit_price];
  order.level_position = level.queue.insert(level.queue.end(), &order);
  order.resting = true;
  level.total += order.remaining;
}

template <typename Levels>
void take_from(Levels& levels, Order& order, Quantity quantity, bool unlink) {
  auto it = levels.find(order.limit_price);
  if (it == levels.end()) throw std::logic_error("order book: price level missing");
  PriceLevel& level = it->second;
  level.total -= quantity;
  if (unlink) {
    level.queue.erase(order.level_position);
    order.resting = false;
  }
  if (level.queue.empty()) {
    if (level.total != 0) throw std::logic_error("order book: empty level with quantity");
    levels.erase(it);
  }
}

}  // namespace

void OrderBook::add(Order& order) {
  if (order.resting || order.remaining <= 0) {
    throw std::logic_error("order book: order cannot rest");
  }
  if (order.side == pb::SIDE_BUY) {
    add_to(bids_, order);
  } else {
    add_to(asks_, order);
  }
}

void OrderBook::reduce(Order& order, Quantity quantity) {
  if (!order.resting) throw std::logic_error("order book: reducing an order that is not resting");
  const bool unlink = order.remaining == 0;
  if (order.side == pb::SIDE_BUY) {
    take_from(bids_, order, quantity, unlink);
  } else {
    take_from(asks_, order, quantity, unlink);
  }
}

void OrderBook::remove(Order& order) {
  if (!order.resting) throw std::logic_error("order book: removing an order that is not resting");
  if (order.side == pb::SIDE_BUY) {
    take_from(bids_, order, order.remaining, true);
  } else {
    take_from(asks_, order, order.remaining, true);
  }
}

const PriceLevel* OrderBook::level(pb::Side side, Price price) const {
  if (side == pb::SIDE_BUY) {
    const auto it = bids_.find(price);
    return it == bids_.end() ? nullptr : &it->second;
  }
  const auto it = asks_.find(price);
  return it == asks_.end() ? nullptr : &it->second;
}

}  // namespace mp
