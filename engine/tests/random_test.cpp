// Randomised and differential testing. Each seed drives thousands of commands;
// the engine is compared against a deliberately naive reference matcher after
// every one, invariants are checked, and the log is replayed at the end.
//
// MP_RANDOM_SEEDS and MP_RANDOM_STEPS enlarge a run.

#include <algorithm>
#include <cstdlib>
#include <optional>
#include <random>

#include "harness.hpp"

namespace mp::test {
namespace {

// Same rules as the engine, written as plainly as possible: one flat list,
// linear scans, no price levels, no events.
class ReferenceMatcher {
 public:
  struct Resting {
    std::uint64_t arrival;
    std::string account;
    pb::Side side;
    Price price;
    Quantity remaining;
    OrderId id;
  };
  struct Trade {
    Price price;
    Quantity quantity;
    bool operator==(const Trade&) const = default;
  };

  std::vector<Trade> submit(OrderId id, const SubmitCommand& command) {
    std::vector<Trade> trades;
    Quantity remaining = command.quantity;
    Price limit = command.limit_price;
    if (command.type == pb::ORDER_TYPE_MARKET) {
      const auto best = best_against(command.side);
      if (!best) return trades;
      const Price price = book_[*best].price;
      limit = command.side == pb::SIDE_BUY ? price + price * 500 / 10'000
                                           : price - price * 500 / 10'000;
    }
    if (command.tif == pb::TIME_IN_FORCE_FOK && !fillable(command, limit)) return trades;

    bool self_trade = false;
    while (remaining > 0) {
      const auto best = best_against(command.side);
      if (!best || !crosses(command.side, limit, book_[*best].price)) break;
      Resting& maker = book_[*best];
      if (maker.account == command.account_id) {
        self_trade = true;
        break;
      }
      const Quantity quantity = std::min(remaining, maker.remaining);
      trades.push_back({maker.price, quantity});
      remaining -= quantity;
      maker.remaining -= quantity;
      if (maker.remaining == 0) book_.erase(book_.begin() + static_cast<std::ptrdiff_t>(*best));
    }
    const bool rests = remaining > 0 && !self_trade && command.type == pb::ORDER_TYPE_LIMIT &&
                       command.tif == pb::TIME_IN_FORCE_GTC;
    if (rests) {
      book_.push_back({++arrivals_, command.account_id, command.side, limit, remaining, id});
    }
    return trades;
  }

  bool cancel(OrderId id) {
    const auto it =
        std::find_if(book_.begin(), book_.end(), [id](const Resting& r) { return r.id == id; });
    if (it == book_.end()) return false;
    book_.erase(it);
    return true;
  }

  [[nodiscard]] std::map<Price, Quantity> levels(pb::Side side) const {
    std::map<Price, Quantity> out;
    for (const auto& order : book_) {
      if (order.side == side) out[order.price] += order.remaining;
    }
    return out;
  }

 private:
  static bool crosses(pb::Side side, Price limit, Price resting) {
    return side == pb::SIDE_BUY ? resting <= limit : resting >= limit;
  }

  // Index of the highest priority order on the other side.
  [[nodiscard]] std::optional<std::size_t> best_against(pb::Side side) const {
    std::optional<std::size_t> best;
    for (std::size_t i = 0; i < book_.size(); ++i) {
      if (book_[i].side == side) continue;
      if (!best) {
        best = i;
        continue;
      }
      const Resting& a = book_[i];
      const Resting& b = book_[*best];
      const bool better = side == pb::SIDE_BUY ? a.price < b.price : a.price > b.price;
      if (better || (a.price == b.price && a.arrival < b.arrival)) best = i;
    }
    return best;
  }

  [[nodiscard]] bool fillable(const SubmitCommand& command, Price limit) const {
    ReferenceMatcher copy = *this;
    Quantity remaining = command.quantity;
    while (remaining > 0) {
      const auto best = copy.best_against(command.side);
      if (!best || !crosses(command.side, limit, copy.book_[*best].price) ||
          copy.book_[*best].account == command.account_id) {
        return false;
      }
      remaining -= copy.book_[*best].remaining;
      copy.book_.erase(copy.book_.begin() + static_cast<std::ptrdiff_t>(*best));
    }
    return true;
  }

  std::vector<Resting> book_;
  std::uint64_t arrivals_ = 0;
};

std::uint64_t from_env(const char* name, std::uint64_t fallback) {
  const char* value = std::getenv(name);
  return value != nullptr ? std::stoull(value) : fallback;
}

void expect_same_book(const ReferenceMatcher& reference, const pb::OrderBookSnapshot& book) {
  const auto bids = reference.levels(pb::SIDE_BUY);
  const auto asks = reference.levels(pb::SIDE_SELL);
  ASSERT_EQ(static_cast<std::size_t>(book.bids_size()), bids.size());
  ASSERT_EQ(static_cast<std::size_t>(book.asks_size()), asks.size());
  int i = 0;
  for (auto it = bids.rbegin(); it != bids.rend(); ++it, ++i) {
    ASSERT_EQ(book.bids(i).price(), it->first);
    ASSERT_EQ(book.bids(i).quantity(), it->second);
  }
  i = 0;
  for (auto it = asks.begin(); it != asks.end(); ++it, ++i) {
    ASSERT_EQ(book.asks(i).price(), it->first);
    ASSERT_EQ(book.asks(i).quantity(), it->second);
  }
}

// Applies one batch of published book deltas to a mirror, as a client would.
void apply_deltas(const pb::EventBatch& batch, std::map<Price, Quantity>& bids,
                  std::map<Price, Quantity>& asks) {
  for (const auto& delta : batch.book_deltas()) {
    for (const auto& level : delta.bids()) {
      if (level.quantity() == 0)
        bids.erase(level.price());
      else
        bids[level.price()] = level.quantity();
    }
    for (const auto& level : delta.asks()) {
      if (level.quantity() == 0)
        asks.erase(level.price());
      else
        asks[level.price()] = level.quantity();
    }
  }
}

TEST(Randomised, AgreesWithTheReferenceMatcherAndReplaysIdentically) {
  const std::uint64_t seeds = from_env("MP_RANDOM_SEEDS", 6);
  const std::uint64_t steps = from_env("MP_RANDOM_STEPS", 1'500);
  std::uint64_t total_trades = 0;

  for (std::uint64_t seed = 1; seed <= seeds; ++seed) {
    SCOPED_TRACE("seed " + std::to_string(seed));
    std::mt19937_64 random(seed);
    const auto pick = [&random](std::int64_t low, std::int64_t high) {
      return std::uniform_int_distribution<std::int64_t>(low, high)(random);
    };
    Harness h(/*snapshot_every=*/97);
    const std::vector<std::string> accounts{"a", "b", "c", "d"};
    h.open(accounts);
    ReferenceMatcher reference;
    std::vector<std::pair<std::string, OrderId>> submitted;

    for (std::uint64_t step = 0; step < steps; ++step) {
      SCOPED_TRACE("step " + std::to_string(step));
      const std::string& account = accounts[static_cast<std::size_t>(pick(0, 3))];
      const auto roll = pick(0, 99);
      if (roll < 20 && !submitted.empty()) {
        const auto& [owner, id] = submitted[static_cast<std::size_t>(
            pick(0, static_cast<std::int64_t>(submitted.size()) - 1))];
        const bool was_open = reference.cancel(id);
        const auto result = h.engine().cancel({owner, h.next_key(), id});
        ASSERT_EQ(result.outcome.reject_reason() == pb::REJECT_REASON_UNSPECIFIED, was_open);
      } else {
        SubmitCommand command;
        command.account_id = account;
        command.idempotency_key = h.next_key();
        command.instrument = "ALPHA";
        command.side = pick(0, 1) == 0 ? pb::SIDE_BUY : pb::SIDE_SELL;
        command.type = roll < 28 ? pb::ORDER_TYPE_MARKET : pb::ORDER_TYPE_LIMIT;
        if (command.type == pb::ORDER_TYPE_MARKET) {
          command.tif = pick(0, 3) == 0 ? pb::TIME_IN_FORCE_FOK : pb::TIME_IN_FORCE_IOC;
        } else {
          const auto tif = pick(0, 9);
          command.tif = tif == 0   ? pb::TIME_IN_FORCE_IOC
                        : tif == 1 ? pb::TIME_IN_FORCE_FOK
                                   : pb::TIME_IN_FORCE_GTC;
          // Occasionally absurd, so rejections are exercised too.
          command.limit_price = pick(0, 49) == 0 ? -1 : 10'000 + pick(-30, 30) * 10;
        }
        command.quantity = pick(0, 49) == 0 ? pick(-5, 0) : pick(1, 60);
        const auto result = h.engine().submit(command);
        const auto reason = result.outcome.reject_reason();
        // Validation and affordability rejections are outside the reference's
        // scope: it only models matching.
        const bool reached_matching = reason == pb::REJECT_REASON_UNSPECIFIED ||
                                      reason == pb::REJECT_REASON_NO_LIQUIDITY ||
                                      reason == pb::REJECT_REASON_FOK_NOT_FILLABLE;
        std::vector<ReferenceMatcher::Trade> actual;
        for (const auto& fill : result.outcome.fills()) {
          actual.push_back({fill.price(), fill.quantity()});
        }
        if (reached_matching) {
          const auto expected = reference.submit(result.outcome.order().order_id(), command);
          ASSERT_EQ(actual, expected);
          submitted.emplace_back(account, result.outcome.order().order_id());
        } else {
          ASSERT_TRUE(actual.empty());
        }
        total_trades += actual.size();
      }
      h.check();
      if (::testing::Test::HasFatalFailure()) return;
      expect_same_book(reference, h.book());
      if (::testing::Test::HasFatalFailure()) return;
    }

    // Published deltas alone rebuild the book, and no trade id appears twice.
    std::map<Price, Quantity> bids;
    std::map<Price, Quantity> asks;
    std::set<std::uint64_t> trade_ids;
    Sequence next = 1;
    while (next <= h.engine().last_sequence()) {
      for (const auto& payload : h.engine().read_batches(next, 256, 0, &next)) {
        pb::EventBatch batch;
        ASSERT_TRUE(batch.ParseFromString(payload));
        apply_deltas(batch, bids, asks);
        for (const auto& event : batch.events()) {
          if (event.has_trade_executed()) {
            ASSERT_TRUE(trade_ids.insert(event.trade_executed().trade_id()).second);
            ASSERT_NE(event.trade_executed().buyer_account_id(),
                      event.trade_executed().seller_account_id());
          }
        }
      }
    }
    EXPECT_EQ(bids, reference.levels(pb::SIDE_BUY));
    EXPECT_EQ(asks, reference.levels(pb::SIDE_SELL));

    const auto before = h.state_bytes();
    h.restart();  // snapshot plus tail
    ASSERT_TRUE(h.engine().ready()) << h.engine().status().failure();
    EXPECT_EQ(h.state_bytes(), before);
    h.stop();
    for (const auto& path : SnapshotStore(h.dir()).list()) std::filesystem::remove(path);
    h.start();  // the whole log from the beginning
    ASSERT_TRUE(h.engine().ready()) << h.engine().status().failure();
    EXPECT_EQ(h.state_bytes(), before);
  }
  EXPECT_GT(total_trades, seeds * steps / 20) << "the generator is not producing enough trades";
}

}  // namespace
}  // namespace mp::test
