// Many threads against one engine: ordering, group commit and idempotency.
// Run under ThreadSanitizer with `build-engine.sh tsan`.

#include <atomic>
#include <set>
#include <thread>

#include "harness.hpp"

namespace mp::test {
namespace {

constexpr int kThreads = 16;
constexpr int kPerThread = 60;

SubmitCommand order(int account, const std::string& key, pb::Side side, Price price) {
  SubmitCommand command;
  command.account_id = "account-" + std::to_string(account);
  command.idempotency_key = key;
  command.instrument = "ALPHA";
  command.side = side;
  command.type = pb::ORDER_TYPE_LIMIT;
  command.limit_price = price;
  command.quantity = 2;
  return command;
}

void open_accounts(Harness& h) {
  for (int i = 0; i < kThreads; ++i) h.open({"account-" + std::to_string(i)});
}

std::set<std::uint64_t> logged_trades(Harness& h) {
  std::set<std::uint64_t> ids;
  Sequence next = 1;
  while (next <= h.engine().last_sequence()) {
    for (const auto& payload : h.engine().read_batches(next, 256, 0, &next)) {
      pb::EventBatch batch;
      EXPECT_TRUE(batch.ParseFromString(payload));
      for (const auto& event : batch.events()) {
        if (event.has_trade_executed()) {
          EXPECT_TRUE(ids.insert(event.trade_executed().trade_id()).second) << "duplicate trade";
        }
      }
    }
  }
  return ids;
}

TEST(Concurrency, CommandsShareSyncsAndStillReplayExactly) {
  Harness h(/*snapshot_every=*/101, Durability::kSync);
  open_accounts(h);
  const auto syncs_before = h.engine().status().log_syncs();
  std::atomic<int> acknowledged{0};
  std::atomic<std::uint64_t> fills{0};
  std::vector<std::thread> threads;
  for (int t = 0; t < kThreads; ++t) {
    threads.emplace_back([&, t] {
      for (int i = 0; i < kPerThread; ++i) {
        const auto result = h.engine().submit(order(
            t, "k" + std::to_string(i), t % 2 ? pb::SIDE_BUY : pb::SIDE_SELL, 10'000 + (i % 3)));
        if (result.outcome.reject_reason() == pb::REJECT_REASON_UNSPECIFIED) ++acknowledged;
        fills += static_cast<std::uint64_t>(result.outcome.fills_size());
        // Reads interleave with writes.
        if (i % 16 == 0) {
          EXPECT_TRUE(h.engine().reconcile().consistent());
        }
      }
    });
  }
  for (auto& thread : threads) thread.join();

  EXPECT_EQ(acknowledged, kThreads * kPerThread);
  h.check();
  EXPECT_EQ(logged_trades(h).size(), fills.load()) << "every reported fill is logged exactly once";
  // Callers that arrive during a sync must all share the next one. The bound is
  // loose on purpose: it fails if grouping stalls, not on scheduling noise.
  const auto syncs = h.engine().status().log_syncs() - syncs_before;
  EXPECT_LT(syncs, static_cast<std::uint64_t>(kThreads * kPerThread) / 3)
      << "grouping is not happening";

  const auto before = h.state_bytes();
  h.restart();
  ASSERT_TRUE(h.engine().ready()) << h.engine().status().failure();
  EXPECT_EQ(h.state_bytes(), before);
}

TEST(Concurrency, OneKeySentByManyThreadsExecutesOnce) {
  Harness h(0, Durability::kSync);
  open_accounts(h);
  h.engine().submit(order(0, "maker", pb::SIDE_SELL, 10'000));
  std::atomic<int> executed{0};
  std::vector<std::thread> threads;
  for (int t = 0; t < kThreads; ++t) {
    threads.emplace_back([&] {
      const auto result = h.engine().submit(order(1, "same", pb::SIDE_BUY, 10'000));
      if (!result.duplicate) ++executed;
      EXPECT_EQ(result.outcome.fills_size(), 1);
    });
  }
  for (auto& thread : threads) thread.join();
  EXPECT_EQ(executed, 1);
  EXPECT_EQ(h.position("account-1").available(), 1'002);
  h.check();
}

#ifdef MP_FAULT_INJECTION
TEST(Concurrency, FailedSyncAcknowledgesNobodyInTheGroup) {
  Harness h(0, Durability::kSync);
  open_accounts(h);
  const auto before = h.state_bytes();
  ::setenv("MP_FAULT_POINT", "wal_sync_error", 1);
  std::atomic<int> refused{0};
  std::vector<std::thread> threads;
  for (int t = 0; t < kThreads; ++t) {
    threads.emplace_back([&, t] {
      try {
        h.engine().submit(order(t, "k", pb::SIDE_BUY, 9'000));
        ADD_FAILURE() << "acknowledged without a successful sync";
      } catch (const EngineError& error) {
        if (error.code() == EngineError::Code::kUnavailable) ++refused;
      }
    });
  }
  for (auto& thread : threads) thread.join();
  ::unsetenv("MP_FAULT_POINT");
  EXPECT_EQ(refused, kThreads);
  h.restart();
  EXPECT_EQ(h.state_bytes(), before);
}
#endif

}  // namespace
}  // namespace mp::test
