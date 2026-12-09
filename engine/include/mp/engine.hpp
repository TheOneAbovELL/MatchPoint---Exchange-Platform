#pragma once

#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <deque>
#include <exception>
#include <filesystem>
#include <functional>
#include <memory>
#include <mutex>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include "mp/domain/state.hpp"
#include "mp/matching/planner.hpp"
#include "mp/persistence/snapshot_store.hpp"
#include "mp/persistence/wal.hpp"
#include "mp/util/histogram.hpp"

namespace mp {

// A request that could not be processed. Business rejections are not errors:
// they come back in the command outcome.
class EngineError : public std::runtime_error {
 public:
  enum class Code { kInvalidArgument, kNotFound, kConflict, kUnavailable };
  EngineError(Code code, const std::string& message) : std::runtime_error(message), code_(code) {}
  [[nodiscard]] Code code() const { return code_; }

 private:
  Code code_;
};

struct EngineOptions {
  std::filesystem::path data_dir;
  Durability durability = Durability::kSync;
  // Minimum events between snapshots; 0 disables periodic snapshots.
  std::uint64_t snapshot_every_events = 10'000;
  // A snapshot stalls commands for time proportional to the state, so the next
  // one also waits until this many times the last one's duration has passed:
  // 20 keeps snapshotting near 5% of the engine's time over a long run (a single
  // snapshot still stalls for its whole duration). 0 removes the wait.
  std::uint32_t snapshot_duty_factor = 20;
  // Most commands that may share one log sync (group commit); 1 syncs each
  // command on its own.
  std::size_t max_commit_group = 128;
  AccountGrant grant;
  std::vector<pb::Instrument> instruments = default_instruments();  // used at genesis
  std::function<std::int64_t()> clock_ms;                           // defaults to wall clock
};

struct CommandResult {
  pb::CommandOutcome outcome;
  bool duplicate = false;
};

// The single writer. Commands queue, and whichever thread finds no leader
// executes the queued ones in order while holding the state mutex.
//
// Commit protocol, per group: for each command plan (pure) -> write its batch
// -> apply; then one fdatasync for the group; then publish and acknowledge. The
// mutex is held until the sync returns, so no reader, subscriber or caller can
// observe anything that is not durable. If a write or sync fails the engine
// stops serving, since it can no longer tell what is on disk; a restart
// recovers from the log.
class Engine {
 public:
  // Runs recovery. A failed recovery does not throw: the engine comes up
  // refusing every command and reports why through status().
  explicit Engine(EngineOptions options);
  ~Engine();
  Engine(const Engine&) = delete;
  Engine& operator=(const Engine&) = delete;

  [[nodiscard]] bool ready() const;

  pb::AccountState open_account(const std::string& account_id);
  CommandResult deposit(const DepositCommand& command);
  CommandResult submit(const SubmitCommand& command);
  CommandResult cancel(const CancelCommand& command);
  pb::Instrument set_instrument_status(const std::string& symbol, pb::InstrumentStatus status);
  // Expires due good-till-date orders; returns how many.
  std::size_t expire_due();

  pb::Order get_order(const std::string& account_id, OrderId id) const;
  pb::ListOpenOrdersResponse list_open_orders(const std::string& account_id) const;
  pb::OrderBookSnapshot order_book(const std::string& symbol, std::uint32_t depth) const;
  pb::AccountState account_state(const std::string& account_id) const;
  pb::ListInstrumentsResponse list_instruments() const;
  pb::EngineStatus status() const;
  pb::ReconcileResponse reconcile() const;
  Sequence take_snapshot();

  // Serialised batches starting with the one containing from_sequence, for
  // event consumers. Waits up to wait_ms for the first one.
  std::vector<std::string> read_batches(Sequence from_sequence, std::size_t max_batches,
                                        int wait_ms, Sequence* next_sequence) const;
  [[nodiscard]] Sequence last_sequence() const;

  // Canonical state, for determinism checks.
  [[nodiscard]] pb::Snapshot export_state() const;

 private:
  // A command waiting to be executed by the leader.
  struct Pending {
    std::function<void()> run;  // called with mutex_ held
    std::exception_ptr error;
    bool done = false;
  };
  // A batch written and applied, waiting for the group's sync.
  struct Staged {
    Sequence first_sequence;
    std::uint64_t offset;
  };

  void recover();
  void require_ready() const;
  // Runs work as part of a commit group and returns once it is durable.
  void sequenced(std::function<void()> work);
  void commit_group(const std::vector<Pending*>& group);
  void expire_due_locked(std::size_t* count = nullptr);
  // Writes a planned batch to the log and applies it. Durable after the group.
  void stage(const Plan& plan);
  void flush_locked();
  void record_command_latency(std::chrono::steady_clock::time_point start);
  [[noreturn]] void fail_persistence(const std::string& reason);
  void write_snapshot_locked();
  [[nodiscard]] pb::AccountState account_state_locked(const std::string& account_id) const;
  [[nodiscard]] const pb::CommandRecord* find_duplicate(const std::string& account_id,
                                                        const std::string& key,
                                                        const std::string& fingerprint) const;
  [[nodiscard]] std::int64_t now_ms() const { return options_.clock_ms(); }

  EngineOptions options_;
  std::mutex queue_mutex_;
  std::condition_variable group_done_;
  std::deque<Pending*> queue_;
  bool leader_active_ = false;
  std::vector<Staged> staged_;
  std::uint64_t log_syncs_ = 0;

  mutable std::mutex mutex_;
  mutable std::condition_variable committed_;
  int lock_fd_ = -1;
  std::unique_ptr<Wal> wal_;
  std::unique_ptr<SnapshotStore> snapshots_;
  State state_;
  // (first sequence, file offset) of every record, in order.
  std::vector<std::pair<Sequence, std::uint64_t>> index_;

  pb::EngineStatus::State health_ = pb::EngineStatus::STATE_RECOVERY_FAILED;
  std::string failure_;
  pb::RecoveryReport recovery_;
  Sequence last_snapshot_sequence_ = 0;
  std::chrono::steady_clock::time_point next_snapshot_allowed_{};
  std::int64_t started_at_ms_ = 0;

  std::uint64_t orders_received_ = 0;
  std::uint64_t orders_accepted_ = 0;
  std::uint64_t orders_rejected_ = 0;
  std::uint64_t trades_executed_ = 0;
  std::uint64_t orders_cancelled_ = 0;
  std::uint64_t commands_processed_ = 0;
  std::uint64_t duplicate_commands_ = 0;
  // Recorded by callers after their group has committed. It has its own lock:
  // taking mutex_ there would make a finished caller wait for the next leader's
  // sync before it could queue again, which defeats grouping.
  mutable std::mutex latency_mutex_;
  LatencyHistogram command_latency_;
  LatencyHistogram matching_latency_;
  LatencyHistogram sync_latency_;
};

}  // namespace mp
