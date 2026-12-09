#pragma once

#include <functional>
#include <list>
#include <map>

#include "mp/domain/types.hpp"

namespace mp {

// Orders at one price, oldest first.
struct PriceLevel {
  std::list<Order*> queue;
  Quantity total = 0;  // sum of the remaining quantity of every queued order
};

// One instrument's resting orders in price-time priority.
//
// With P price levels on a side: best price O(1), add O(log P), reduce and
// remove O(log P) to find the level and O(1) to unlink the order, because every
// order remembers its own position in the queue. No operation scans a queue.
//
// The book does not own orders; State does.
class OrderBook {
 public:
  using Bids = std::map<Price, PriceLevel, std::greater<>>;
  using Asks = std::map<Price, PriceLevel>;

  void add(Order& order);
  // Takes quantity off a resting order's level. The caller has already updated
  // order.remaining; an order with nothing remaining is unlinked.
  void reduce(Order& order, Quantity quantity);
  // Unlinks an order, removing whatever remains of it from the level total.
  void remove(Order& order);

  [[nodiscard]] const Bids& bids() const { return bids_; }
  [[nodiscard]] const Asks& asks() const { return asks_; }
  [[nodiscard]] Price best_bid() const { return bids_.empty() ? 0 : bids_.begin()->first; }
  [[nodiscard]] Price best_ask() const { return asks_.empty() ? 0 : asks_.begin()->first; }

  // Level at an exact price, or nullptr.
  [[nodiscard]] const PriceLevel* level(pb::Side side, Price price) const;

  // Calls visit(price, order) for resting orders on one side, best first, until
  // it returns false. This is the only definition of matching priority.
  template <typename Visit>
  void walk(pb::Side side, Visit&& visit) const {
    if (side == pb::SIDE_BUY) {
      walk_side(bids_, visit);
    } else {
      walk_side(asks_, visit);
    }
  }

 private:
  template <typename Levels, typename Visit>
  static void walk_side(const Levels& levels, Visit& visit) {
    for (const auto& [price, level] : levels) {
      for (const Order* order : level.queue) {
        if (!visit(price, *order)) return;
      }
    }
  }

  Bids bids_;
  Asks asks_;
};

}  // namespace mp
