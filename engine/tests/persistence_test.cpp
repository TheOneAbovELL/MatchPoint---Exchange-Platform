#include <sys/wait.h>

#include <fstream>

#include "harness.hpp"
#include "mp/persistence/crc32c.hpp"

namespace mp::test {
namespace {

using Code = EngineError::Code;

// A little of everything: partial fills, open orders, cancels, GTD, rejects.
void scenario(Harness& h) {
  h.open({"alice", "bob"});
  h.sell("alice", 10'000, 10);
  h.buy("bob", 10'000, 4);
  const auto resting = h.buy("bob", 9'900, 5);
  h.sell("alice", 10'100, 7);
  h.cancel("bob", resting.outcome.order().order_id());
  h.buy("bob", 9'000, 3);
  h.buy("bob", 10'000, 100'000);  // rejected
  h.engine().deposit({"bob", "dep", 1'234});
}

std::filesystem::path wal_of(const Harness& h) { return h.dir() / "wal.log"; }

std::vector<std::filesystem::path> snapshots_of(const Harness& h) {
  return SnapshotStore(h.dir()).list();
}

void flip_byte(const std::filesystem::path& path, std::uint64_t offset) {
  std::fstream file(path, std::ios::in | std::ios::out | std::ios::binary);
  file.seekg(static_cast<std::streamoff>(offset));
  const char original = static_cast<char>(file.get());
  file.seekp(static_cast<std::streamoff>(offset));
  file.put(static_cast<char>(original ^ 0x5A));
}

// Offsets of every record, read the same way recovery reads them.
std::vector<std::uint64_t> record_offsets(const std::filesystem::path& path) {
  Wal wal(path, Durability::kSync);
  std::vector<std::uint64_t> offsets;
  wal.scan([&](const WalRecord& record) { offsets.push_back(record.offset); });
  return offsets;
}

TEST(Crc32c, MatchesThePublishedCheckValue) { EXPECT_EQ(crc32c("123456789"), 0xE3069283U); }

TEST(Recovery, ReplayFromTheLogReproducesTheExactState) {
  Harness h;
  scenario(h);
  const auto before = h.state_bytes();
  h.restart();
  ASSERT_TRUE(h.engine().ready());
  EXPECT_EQ(h.state_bytes(), before);
  EXPECT_GT(h.engine().status().recovery().replayed_events(), 0U);
  h.check();
}

TEST(Recovery, SnapshotPlusTailReproducesTheExactState) {
  Harness h(/*snapshot_every=*/5);
  scenario(h);
  ASSERT_FALSE(snapshots_of(h).empty());
  const auto before = h.state_bytes();
  h.restart();
  EXPECT_EQ(h.state_bytes(), before);
  EXPECT_GT(h.engine().status().recovery().snapshot_sequence(), 0U);
}

TEST(Recovery, SnapshotsRespectTheirTimeBudget) {
  Harness h(/*snapshot_every=*/2);
  h.set_duty_factor(1'000'000'000);  // after one snapshot, effectively never
  h.restart();
  h.open({"alice", "bob"});
  const auto first = h.engine().status().last_snapshot_sequence();
  EXPECT_GT(first, 0U);
  for (int i = 0; i < 50; ++i) h.sell("alice", 10'000, 1);
  EXPECT_EQ(h.engine().status().last_snapshot_sequence(), first);
  EXPECT_EQ(h.engine().take_snapshot(), h.engine().last_sequence())
      << "explicit requests still work";
}

TEST(Recovery, OpenOrdersKeepTimePriorityAcrossRestart) {
  Harness h(/*snapshot_every=*/1);
  h.open({"alice", "bob", "carol"});
  const auto first = h.sell("alice", 10'000, 5);
  h.sell("carol", 10'000, 5);
  h.restart();
  h.buy("bob", 10'000, 5);
  EXPECT_EQ(h.engine().get_order("alice", first.outcome.order().order_id()).status(),
            pb::ORDER_STATUS_FILLED);
}

TEST(Recovery, RetryAfterRestartDoesNotTradeAgain) {
  Harness h;
  h.open({"alice", "bob"});
  h.sell("alice", 10'000, 10);
  SubmitCommand command;
  command.account_id = "bob";
  command.idempotency_key = "lost-response";
  command.instrument = "ALPHA";
  command.side = pb::SIDE_BUY;
  command.type = pb::ORDER_TYPE_LIMIT;
  command.limit_price = 10'000;
  command.quantity = 3;
  const auto first = h.submit(command);
  h.restart();
  const auto retry = h.submit(command);
  EXPECT_TRUE(retry.duplicate);
  EXPECT_EQ(retry.outcome.SerializeAsString(), first.outcome.SerializeAsString());
  EXPECT_EQ(h.position("bob").available(), 1'003);
}

TEST(Recovery, IncompleteTailIsDiscardedAndReported) {
  Harness h;
  scenario(h);
  const auto before = h.state_bytes();
  h.sell("alice", 10'500, 1);
  h.stop();
  const auto size = std::filesystem::file_size(wal_of(h));
  std::filesystem::resize_file(wal_of(h), size - 3);  // as a crash mid-append would
  h.start();
  ASSERT_TRUE(h.engine().ready());
  EXPECT_EQ(h.state_bytes(), before);
  EXPECT_GT(h.engine().status().recovery().truncated_bytes(), 0U);
  EXPECT_EQ(h.engine().status().recovery().warnings_size(), 1);
  h.sell("alice", 10'500, 1);  // appending continues cleanly
  const auto after = h.state_bytes();
  h.restart();
  EXPECT_EQ(h.state_bytes(), after);
}

TEST(Recovery, ZeroFilledTailIsDiscarded) {
  Harness h;
  scenario(h);
  const auto before = h.state_bytes();
  h.stop();
  std::ofstream(wal_of(h), std::ios::app | std::ios::binary) << std::string(4096, '\0');
  h.start();
  ASSERT_TRUE(h.engine().ready());
  EXPECT_EQ(h.state_bytes(), before);
}

void expect_fail_closed(Harness& h) {
  EXPECT_FALSE(h.engine().ready());
  const auto status = h.engine().status();
  EXPECT_EQ(status.state(), pb::EngineStatus::STATE_RECOVERY_FAILED);
  EXPECT_FALSE(status.recovery().succeeded());
  EXPECT_FALSE(status.recovery().failure().empty());
  try {
    h.engine().open_account("mallory");
    FAIL() << "commands must be refused";
  } catch (const EngineError& error) {
    EXPECT_EQ(error.code(), Code::kUnavailable);
  }
}

TEST(Corruption, FlippedPayloadByteStopsTheEngine) {
  Harness h;
  scenario(h);
  h.stop();
  const auto offsets = record_offsets(wal_of(h));
  const auto size = std::filesystem::file_size(wal_of(h));
  flip_byte(wal_of(h), offsets[offsets.size() / 2] + Wal::kRecordHeaderSize + 1);
  h.start();
  expect_fail_closed(h);
  h.stop();
  EXPECT_EQ(std::filesystem::file_size(wal_of(h)), size) << "the log must not be modified";
}

TEST(Corruption, FlippedHeaderByteStopsTheEngine) {
  Harness h;
  scenario(h);
  h.stop();
  const auto offsets = record_offsets(wal_of(h));
  // A damaged length field must not pass for a torn tail.
  flip_byte(wal_of(h), offsets[2] + 20);
  h.start();
  expect_fail_closed(h);
}

TEST(Corruption, FlippedByteInTheLastRecordStopsTheEngine) {
  Harness h;
  scenario(h);
  h.stop();
  flip_byte(wal_of(h), std::filesystem::file_size(wal_of(h)) - 1);
  h.start();
  expect_fail_closed(h);
}

TEST(Corruption, ForeignFileStopsTheEngine) {
  Harness h;
  h.stop();
  std::ofstream(wal_of(h), std::ios::binary | std::ios::trunc) << "this is not a log at all";
  h.start();
  expect_fail_closed(h);
}

TEST(Corruption, DamagedSnapshotFallsBackToTheLog) {
  Harness h(/*snapshot_every=*/4);
  scenario(h);
  const auto before = h.state_bytes();
  h.stop();
  const auto snapshots = snapshots_of(h);
  ASSERT_EQ(snapshots.size(), SnapshotStore::kKeep);
  for (const auto& path : snapshots) flip_byte(path, SnapshotStore::kHeaderSize + 5);
  h.start();
  ASSERT_TRUE(h.engine().ready());
  EXPECT_EQ(h.state_bytes(), before);
  EXPECT_EQ(h.engine().status().recovery().warnings_size(), 2);
  EXPECT_EQ(h.engine().status().recovery().snapshot_sequence(), 0U);
}

TEST(Corruption, LogShorterThanASnapshotStopsTheEngine) {
  Harness h;
  scenario(h);
  h.engine().take_snapshot();
  h.stop();
  const auto offsets = record_offsets(wal_of(h));
  std::filesystem::resize_file(wal_of(h), offsets[offsets.size() - 2]);
  h.start();
  expect_fail_closed(h);
}

TEST(Corruption, LeftoverTemporarySnapshotIsIgnored) {
  Harness h;
  scenario(h);
  const auto before = h.state_bytes();
  h.stop();
  std::ofstream(h.dir() / "snapshot-00000000000000000009.snap.tmp") << "half written";
  h.start();
  ASSERT_TRUE(h.engine().ready());
  EXPECT_EQ(h.state_bytes(), before);
}

TEST(Durability, DataDirectoryHasOneWriter) {
  Harness h;
  EngineOptions options;
  options.data_dir = h.dir();
  EXPECT_THROW(Engine second(options), IoError);
}

#ifdef MP_FAULT_INJECTION

// Runs one command in a child process armed to die at `point`.
void crash_during(Harness& h, const char* point, const std::function<void(Harness&)>& action) {
  h.stop();
  const pid_t child = ::fork();
  ASSERT_GE(child, 0);
  if (child == 0) {
    h.start();
    ::setenv("MP_FAULT_POINT", point, 1);
    action(h);
    ::_exit(0);
  }
  int status = 0;
  ASSERT_EQ(::waitpid(child, &status, 0), child);
  ASSERT_TRUE(WIFEXITED(status));
  ASSERT_EQ(WEXITSTATUS(status), 137) << "the crash point was not reached: " << point;
  h.start();
}

SubmitCommand crossing_buy() {
  SubmitCommand command;
  command.account_id = "bob";
  command.idempotency_key = "crash";
  command.instrument = "ALPHA";
  command.side = pb::SIDE_BUY;
  command.type = pb::ORDER_TYPE_LIMIT;
  command.limit_price = 10'000;
  command.quantity = 3;
  return command;
}

struct CrashCase {
  const char* point;
  bool committed;  // is the command in the log after the crash?
};

class Crash : public ::testing::TestWithParam<CrashCase> {};

TEST_P(Crash, RecoversToExactlyOnceExecution) {
  Harness h(0, Durability::kSync);
  h.open({"alice", "bob"});
  h.sell("alice", 10'000, 10);
  crash_during(h, GetParam().point, [](Harness& child) { child.engine().submit(crossing_buy()); });
  ASSERT_TRUE(h.engine().ready()) << h.engine().status().failure();
  h.check();
  EXPECT_EQ(h.position("bob").available(), GetParam().committed ? 1'003 : 1'000);

  // The client never got an answer, so it retries.
  const auto retry = h.submit(crossing_buy());
  EXPECT_EQ(retry.duplicate, GetParam().committed);
  EXPECT_EQ(h.position("bob").available(), 1'003);
  EXPECT_EQ(h.book().asks(0).quantity(), 7);
}

INSTANTIATE_TEST_SUITE_P(Points, Crash,
                         ::testing::Values(CrashCase{"before_wal_append", false},
                                           CrashCase{"mid_wal_append", false},
                                           CrashCase{"after_wal_append", true},
                                           CrashCase{"after_apply", true}),
                         [](const auto& test) { return std::string(test.param.point); });

TEST(CrashSnapshot, DuringSnapshotGenerationKeepsThePreviousOne) {
  Harness h(0, Durability::kSync);
  scenario(h);
  h.engine().take_snapshot();
  h.sell("alice", 10'800, 1);
  const auto before = h.state_bytes();
  crash_during(h, "mid_snapshot", [](Harness& child) { child.engine().take_snapshot(); });
  ASSERT_TRUE(h.engine().ready());
  EXPECT_EQ(h.state_bytes(), before);
}

TEST(Durability, FailedSyncIsNeverAcknowledged) {
  Harness h(0, Durability::kSync);
  h.open({"alice", "bob"});
  h.sell("alice", 10'000, 10);
  const auto before = h.state_bytes();
  ::setenv("MP_FAULT_POINT", "wal_sync_error", 1);
  try {
    h.engine().submit(crossing_buy());
    ADD_FAILURE() << "acknowledged a command that was not durable";
  } catch (const EngineError& error) {
    EXPECT_EQ(error.code(), Code::kUnavailable);
  }
  ::unsetenv("MP_FAULT_POINT");
  // Memory may be ahead of the disk, so none of it may be readable.
  EXPECT_THROW(h.engine().account_state("bob"), EngineError);
  EXPECT_THROW(h.engine().order_book("ALPHA", 0), EngineError);
  Sequence next = 1;
  EXPECT_THROW(h.engine().read_batches(1, 10, 0, &next), EngineError);
  EXPECT_EQ(h.engine().status().state(), pb::EngineStatus::STATE_PERSISTENCE_FAILED);
  EXPECT_THROW(h.engine().submit(crossing_buy()), EngineError) << "stays closed";
  h.restart();
  EXPECT_EQ(h.state_bytes(), before);
  EXPECT_FALSE(h.submit(crossing_buy()).duplicate);
}

#endif  // MP_FAULT_INJECTION

}  // namespace
}  // namespace mp::test
