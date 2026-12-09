#include "mp/engine.hpp"

#include <sys/file.h>

#include <algorithm>
#include <chrono>
#include <random>

#include "mp/persistence/fault.hpp"
#include "mp/util/log.hpp"

namespace mp {
namespace {

std::uint64_t nanos_since(std::chrono::steady_clock::time_point start) {
  return static_cast<std::uint64_t>(
      std::chrono::duration_cast<std::chrono::nanoseconds>(std::chrono::steady_clock::now() - start)
          .count());
}

std::string new_engine_id() {
  std::random_device random;
  static constexpr char kHex[] = "0123456789abcdef";
  std::string id;
  for (int i = 0; i < 32; ++i) id += kHex[random() % 16];
  return id;
}

bool valid_identifier(const std::string& value, std::size_t max_length) {
  return !value.empty() && value.size() <= max_length &&
         std::all_of(value.begin(), value.end(), [](unsigned char c) {
           return std::isalnum(c) != 0 || c == '-' || c == '_' || c == ':' || c == '.';
         });
}

void require_account_id(const std::string& id) {
  if (!valid_identifier(id, 64) || id == kSystemAccount) {
    throw EngineError(EngineError::Code::kInvalidArgument, "invalid account id");
  }
}

void require_key(const std::string& key) {
  if (!valid_identifier(key, 128)) {
    throw EngineError(EngineError::Code::kInvalidArgument, "invalid idempotency key");
  }
}

}  // namespace

Engine::Engine(EngineOptions options) : options_(std::move(options)) {
  if (!options_.clock_ms) {
    options_.clock_ms = [] {
      return std::chrono::duration_cast<std::chrono::milliseconds>(
                 std::chrono::system_clock::now().time_since_epoch())
          .count();
    };
  }
  started_at_ms_ = now_ms();
  std::filesystem::create_directories(options_.data_dir);

  // Two engines appending to one log would destroy it.
  const auto lock_path = options_.data_dir / "LOCK";
  lock_fd_ = ::open(lock_path.c_str(), O_RDWR | O_CREAT | O_CLOEXEC, 0600);
  if (lock_fd_ < 0 || ::flock(lock_fd_, LOCK_EX | LOCK_NB) != 0) {
    if (lock_fd_ >= 0) ::close(lock_fd_);
    throw IoError("engine: data directory is in use: " + options_.data_dir.string());
  }

  const auto start = std::chrono::steady_clock::now();
  try {
    recover();
    health_ = pb::EngineStatus::STATE_READY;
    recovery_.set_succeeded(true);
  } catch (const std::exception& error) {
    failure_ = error.what();
    recovery_.set_succeeded(false);
    recovery_.set_failure(failure_);
    state_ = State();
    index_.clear();
    log::error("recovery failed; refusing all commands", {{"reason", failure_}});
  }
  recovery_.set_duration_micros(static_cast<std::int64_t>(nanos_since(start) / 1000));
  recovery_.set_completed_at_ms(now_ms());
}

Engine::~Engine() {
  if (lock_fd_ >= 0) ::close(lock_fd_);
}

void Engine::recover() {
  wal_ = std::make_unique<Wal>(options_.data_dir / "wal.log", options_.durability);
  snapshots_ = std::make_unique<SnapshotStore>(options_.data_dir);

  // First pass: verify the whole log before trusting any of it.
  const WalScan scan = wal_->scan([this](const WalRecord& record) {
    index_.emplace_back(record.first_sequence, record.offset);
  });

  const auto snapshot_files = snapshots_->list();
  for (const auto& path : snapshot_files) {
    // A snapshot newer than the log proves that committed records are gone.
    if (SnapshotStore::sequence_of(path) > scan.last_sequence) {
      throw CorruptionError("log ends at sequence " + std::to_string(scan.last_sequence) +
                            " but a snapshot exists for " + path.filename().string());
    }
  }

  // Newest intact snapshot wins. Falling back is safe because the log is kept
  // whole, but it is always reported.
  for (const auto& path : snapshot_files) {
    try {
      state_ = State::from_snapshot(SnapshotStore::load(path));
      recovery_.set_snapshot_sequence(state_.last_sequence());
      last_snapshot_sequence_ = state_.last_sequence();
      break;
    } catch (const std::exception& error) {
      const std::string warning =
          "ignored snapshot " + path.filename().string() + ": " + error.what();
      recovery_.add_warnings(warning);
      log::warn("snapshot rejected", {{"reason", warning}});
      state_ = State();
    }
  }

  const Sequence snapshot_sequence = state_.last_sequence();
  std::uint64_t replayed = 0;
  for (const auto& [first_sequence, offset] : index_) {
    if (first_sequence <= snapshot_sequence) continue;
    const WalRecord record = wal_->read(offset);
    pb::EventBatch batch;
    if (!batch.ParseFromString(record.payload) ||
        batch.events_size() != static_cast<int>(record.event_count)) {
      throw CorruptionError("wal: record at sequence " + std::to_string(first_sequence) +
                            " does not decode");
    }
    state_.apply(batch);
    replayed += record.event_count;
  }
  recovery_.set_replayed_events(replayed);

  if (state_.last_sequence() != scan.last_sequence) {
    throw CorruptionError("replay stopped before the end of the log");
  }
  const auto violations = state_.check_invariants();
  if (!violations.empty()) {
    throw CorruptionError("recovered state violates invariants: " + violations.front());
  }

  // Only now that the state is proven good is the log modified.
  if (scan.truncated_bytes > 0) {
    recovery_.set_truncated_bytes(scan.truncated_bytes);
    const std::string warning = "discarded an incomplete " + std::to_string(scan.truncated_bytes) +
                                " byte record at the end of the log (never acknowledged)";
    recovery_.add_warnings(warning);
    log::warn("torn tail", {{"bytes", scan.truncated_bytes}});
  }
  wal_->discard_tail();

  if (state_.last_sequence() == 0) {
    const Plan genesis = plan_genesis(new_engine_id(), options_.instruments, now_ms());
    std::string payload;
    genesis.batch.SerializeToString(&payload);
    const auto offset = wal_->append(1, 1, payload);
    state_.apply(genesis.batch);
    index_.emplace_back(1, offset);
  }
  log::info("engine recovered", {{"engine_id", state_.engine_id()},
                                 {"sequence", state_.last_sequence()},
                                 {"snapshot_sequence", snapshot_sequence},
                                 {"replayed_events", replayed}});
}

bool Engine::ready() const {
  const std::lock_guard lock(mutex_);
  return health_ == pb::EngineStatus::STATE_READY;
}

void Engine::require_ready() const {
  if (health_ != pb::EngineStatus::STATE_READY) {
    throw EngineError(EngineError::Code::kUnavailable, "engine is not ready: " + failure_);
  }
}

void Engine::sequenced(std::function<void()> work) {
  Pending pending{std::move(work), nullptr, false};
  std::unique_lock queue(queue_mutex_);
  queue_.push_back(&pending);
  while (!pending.done) {
    if (leader_active_) {
      group_done_.wait(queue, [&] { return pending.done || !leader_active_; });
      continue;
    }
    leader_active_ = true;
    std::vector<Pending*> group;
    const std::size_t limit = std::max<std::size_t>(1, options_.max_commit_group);
    while (!queue_.empty() && group.size() < limit) {
      group.push_back(queue_.front());
      queue_.pop_front();
    }
    queue.unlock();
    commit_group(group);
    queue.lock();
    for (Pending* member : group) member->done = true;
    leader_active_ = false;
    group_done_.notify_all();
  }
  queue.unlock();
  if (pending.error) std::rethrow_exception(pending.error);
}

void Engine::commit_group(const std::vector<Pending*>& group) {
  const std::lock_guard lock(mutex_);
  for (Pending* member : group) {
    try {
      member->run();
    } catch (...) {
      member->error = std::current_exception();
    }
  }
  try {
    flush_locked();
  } catch (...) {
    // Nothing in this group may be reported as done.
    for (Pending* member : group) {
      if (!member->error) member->error = std::current_exception();
    }
    return;
  }
  // A failed write part way through a group also voids the commands before it.
  if (health_ == pb::EngineStatus::STATE_PERSISTENCE_FAILED) {
    for (Pending* member : group) {
      if (!member->error) {
        member->error = std::make_exception_ptr(
            EngineError(EngineError::Code::kUnavailable,
                        "the command was not confirmed; retry with the same idempotency key"));
      }
    }
  }
}

void Engine::fail_persistence(const std::string& reason) {
  health_ = pb::EngineStatus::STATE_PERSISTENCE_FAILED;
  failure_ = reason;
  staged_.clear();
  log::error("engine stopped accepting commands", {{"reason", reason}});
  throw EngineError(EngineError::Code::kUnavailable,
                    "the command was not confirmed; retry with the same idempotency key");
}

void Engine::stage(const Plan& plan) {
  if (plan.batch.events_size() == 0) return;
  std::string payload;
  if (!plan.batch.SerializeToString(&payload)) {
    throw EngineError(EngineError::Code::kUnavailable, "could not serialise the batch");
  }
  const Sequence first = plan.batch.events(0).sequence();
  std::uint64_t offset = 0;
  try {
    offset = wal_->write(first, static_cast<std::uint32_t>(plan.batch.events_size()), payload);
    state_.apply(plan.batch);
  } catch (const std::exception& error) {
    fail_persistence(error.what());
  }
  staged_.push_back({first, offset});

  for (const auto& event : plan.batch.events()) {
    switch (event.body_case()) {
      case pb::Event::kOrderAccepted:
        ++orders_accepted_;
        break;
      case pb::Event::kOrderRejected:
        ++orders_rejected_;
        break;
      case pb::Event::kTradeExecuted:
        ++trades_executed_;
        break;
      case pb::Event::kOrderClosed:
        ++orders_cancelled_;
        break;
      default:
        break;
    }
  }
}

void Engine::flush_locked() {
  if (staged_.empty()) return;
  const auto sync_start = std::chrono::steady_clock::now();
  try {
    wal_->sync();
  } catch (const std::exception& error) {
    // The state is ahead of the disk. It is never read again: every operation
    // is refused until a restart rebuilds it from the log.
    fail_persistence(error.what());
  }
  sync_latency_.record(nanos_since(sync_start));
  ++log_syncs_;
  fault::crash_if_armed("after_wal_append");
  for (const Staged& batch : staged_) index_.emplace_back(batch.first_sequence, batch.offset);
  staged_.clear();
  fault::crash_if_armed("after_apply");
  committed_.notify_all();

  if (options_.snapshot_every_events > 0 &&
      state_.last_sequence() - last_snapshot_sequence_ >= options_.snapshot_every_events &&
      std::chrono::steady_clock::now() >= next_snapshot_allowed_) {
    write_snapshot_locked();
  }
}

void Engine::write_snapshot_locked() {
  try {
    const auto start = std::chrono::steady_clock::now();
    snapshots_->write(state_.to_snapshot());
    last_snapshot_sequence_ = state_.last_sequence();
    // Commands wait while this runs, so its duration is worth watching.
    const auto finish = std::chrono::steady_clock::now();
    next_snapshot_allowed_ = finish + (finish - start) * options_.snapshot_duty_factor;
    log::info("snapshot written", {{"sequence", last_snapshot_sequence_},
                                   {"duration_micros", nanos_since(start) / 1000}});
  } catch (const std::exception& error) {
    // The log is authoritative; a missing snapshot only slows recovery.
    log::warn("snapshot failed", {{"reason", std::string(error.what())}});
  }
}

Sequence Engine::take_snapshot() {
  const std::lock_guard lock(mutex_);
  require_ready();
  write_snapshot_locked();
  return last_snapshot_sequence_;
}

void Engine::expire_due_locked(std::size_t* count) {
  const std::int64_t now = now_ms();
  if (state_.due_expiries(now).empty()) return;
  const Plan plan = plan_expiry(state_, now);
  stage(plan);
  if (count != nullptr) *count = static_cast<std::size_t>(plan.batch.events_size());
}

std::size_t Engine::expire_due() {
  {
    // Cheap check first: this is polled several times a second.
    const std::lock_guard lock(mutex_);
    if (health_ != pb::EngineStatus::STATE_READY || state_.due_expiries(now_ms()).empty()) return 0;
  }
  std::size_t count = 0;
  sequenced([&] {
    require_ready();
    expire_due_locked(&count);
  });
  return count;
}

const pb::CommandRecord* Engine::find_duplicate(const std::string& account_id,
                                                const std::string& key,
                                                const std::string& fingerprint) const {
  const pb::CommandRecord* record = state_.command(account_id, key);
  if (record != nullptr && record->fingerprint() != fingerprint) {
    throw EngineError(EngineError::Code::kConflict,
                      "idempotency key was already used for a different request");
  }
  return record;
}

pb::AccountState Engine::open_account(const std::string& account_id) {
  require_account_id(account_id);
  pb::AccountState result;
  sequenced([&] {
    require_ready();
    stage(plan_open_account(state_, account_id, options_.grant, now_ms()));
    result = account_state_locked(account_id);
  });
  return result;
}

CommandResult Engine::deposit(const DepositCommand& command) {
  require_account_id(command.account_id);
  require_key(command.idempotency_key);
  const auto start = std::chrono::steady_clock::now();
  CommandResult result;
  sequenced([&] {
    require_ready();
    if (!state_.ledger().has(command.account_id)) {
      throw EngineError(EngineError::Code::kNotFound, "unknown account");
    }
    ++commands_processed_;
    if (const auto* record =
            find_duplicate(command.account_id, command.idempotency_key, command.fingerprint())) {
      ++duplicate_commands_;
      result = {record->outcome(), true};
      return;
    }
    const Plan plan = plan_deposit(state_, command, now_ms());
    stage(plan);
    result = {plan.outcome, false};
  });
  record_command_latency(start);
  return result;
}

CommandResult Engine::submit(const SubmitCommand& command) {
  require_account_id(command.account_id);
  require_key(command.idempotency_key);
  if (!command.client_order_id.empty() && !valid_identifier(command.client_order_id, 64)) {
    throw EngineError(EngineError::Code::kInvalidArgument, "invalid client order id");
  }
  if (command.instrument.size() > 16) {
    throw EngineError(EngineError::Code::kInvalidArgument, "invalid instrument");
  }
  const auto start = std::chrono::steady_clock::now();
  CommandResult result;
  sequenced([&] {
    require_ready();
    if (!state_.ledger().has(command.account_id)) {
      throw EngineError(EngineError::Code::kNotFound, "unknown account");
    }
    ++commands_processed_;
    if (const auto* record =
            find_duplicate(command.account_id, command.idempotency_key, command.fingerprint())) {
      ++duplicate_commands_;
      result = {record->outcome(), true};
      return;
    }
    ++orders_received_;
    expire_due_locked();  // an expired order must never be matched
    const auto match_start = std::chrono::steady_clock::now();
    const Plan plan = plan_submit(state_, command, now_ms());
    matching_latency_.record(nanos_since(match_start));
    stage(plan);
    result = {plan.outcome, false};
  });
  record_command_latency(start);
  return result;
}

CommandResult Engine::cancel(const CancelCommand& command) {
  require_account_id(command.account_id);
  require_key(command.idempotency_key);
  const auto start = std::chrono::steady_clock::now();
  CommandResult result;
  sequenced([&] {
    require_ready();
    ++commands_processed_;
    if (const auto* record =
            find_duplicate(command.account_id, command.idempotency_key, command.fingerprint())) {
      ++duplicate_commands_;
      result = {record->outcome(), true};
      return;
    }
    expire_due_locked();
    const Plan plan = plan_cancel(state_, command, now_ms());
    stage(plan);
    result = {plan.outcome, false};
  });
  record_command_latency(start);
  return result;
}

void Engine::record_command_latency(std::chrono::steady_clock::time_point start) {
  const std::uint64_t elapsed = nanos_since(start);  // includes queueing and sync
  const std::lock_guard lock(latency_mutex_);
  command_latency_.record(elapsed);
}

pb::Instrument Engine::set_instrument_status(const std::string& symbol,
                                             pb::InstrumentStatus status) {
  if (status != pb::INSTRUMENT_STATUS_ACTIVE && status != pb::INSTRUMENT_STATUS_HALTED) {
    throw EngineError(EngineError::Code::kInvalidArgument, "invalid instrument status");
  }
  pb::Instrument result;
  sequenced([&] {
    require_ready();
    if (state_.instrument(symbol) == nullptr) {
      throw EngineError(EngineError::Code::kNotFound, "unknown instrument");
    }
    stage(plan_instrument_status(state_, symbol, status, now_ms()));
    result = state_.instrument(symbol)->config;
  });
  return result;
}

pb::Order Engine::get_order(const std::string& account_id, OrderId id) const {
  const std::lock_guard lock(mutex_);
  require_ready();
  const Order* order = state_.order(id);
  if (order == nullptr || order->account_id != account_id) {
    throw EngineError(EngineError::Code::kNotFound, "order not found");
  }
  pb::Order out;
  to_proto(*order, &out);
  return out;
}

pb::ListOpenOrdersResponse Engine::list_open_orders(const std::string& account_id) const {
  const std::lock_guard lock(mutex_);
  require_ready();
  pb::ListOpenOrdersResponse out;
  for (const Order* order : state_.open_orders(account_id)) to_proto(*order, out.add_orders());
  out.set_sequence(state_.last_sequence());
  return out;
}

pb::OrderBookSnapshot Engine::order_book(const std::string& symbol, std::uint32_t depth) const {
  const std::lock_guard lock(mutex_);
  require_ready();
  const InstrumentState* instrument = state_.instrument(symbol);
  if (instrument == nullptr) {
    throw EngineError(EngineError::Code::kNotFound, "unknown instrument");
  }
  pb::OrderBookSnapshot out;
  out.set_instrument(symbol);
  out.set_book_sequence(instrument->book_sequence);
  out.set_engine_sequence(state_.last_sequence());
  out.set_status(instrument->config.status());
  out.set_last_price(instrument->last_price);
  const auto copy = [depth](const auto& levels, auto* target) {
    std::uint32_t taken = 0;
    for (const auto& [price, level] : levels) {
      if (depth != 0 && taken++ == depth) break;
      pb::BookLevel* item = target->Add();
      item->set_price(price);
      item->set_quantity(level.total);
      item->set_order_count(static_cast<std::uint32_t>(level.queue.size()));
    }
  };
  copy(instrument->book.bids(), out.mutable_bids());
  copy(instrument->book.asks(), out.mutable_asks());
  return out;
}

pb::AccountState Engine::account_state_locked(const std::string& account_id) const {
  const Account* account = state_.ledger().find(account_id);
  if (account == nullptr || account_id == kSystemAccount) {
    throw EngineError(EngineError::Code::kNotFound, "unknown account");
  }
  pb::AccountState out;
  out.set_account_id(account_id);
  out.set_currency(account->currency);
  const Balance cash = account->balance(kCashAsset);
  out.set_cash_available(cash.available);
  out.set_cash_reserved(cash.reserved);
  for (const auto& [symbol, instrument] : state_.instruments()) {
    const Balance held = account->balance(symbol);
    const Position position = account->position(symbol);
    pb::AssetPosition* item = out.add_positions();
    item->set_instrument(symbol);
    item->set_available(held.available);
    item->set_reserved(held.reserved);
    item->set_cost_basis(position.cost_basis);
    item->set_realized_pnl(position.realized_pnl);
    item->set_mark_price(instrument.mark_price());
  }
  out.set_sequence(state_.last_sequence());
  return out;
}

pb::AccountState Engine::account_state(const std::string& account_id) const {
  const std::lock_guard lock(mutex_);
  require_ready();
  return account_state_locked(account_id);
}

pb::ListInstrumentsResponse Engine::list_instruments() const {
  const std::lock_guard lock(mutex_);
  require_ready();
  pb::ListInstrumentsResponse out;
  for (const auto& [symbol, instrument] : state_.instruments()) {
    pb::InstrumentSummary* item = out.add_instruments();
    *item->mutable_instrument() = instrument.config;
    item->set_last_price(instrument.last_price);
    item->set_best_bid(instrument.book.best_bid());
    item->set_best_ask(instrument.book.best_ask());
    item->set_traded_volume(instrument.traded_volume);
    item->set_trade_count(instrument.trade_count);
    item->set_book_sequence(instrument.book_sequence);
  }
  out.set_sequence(state_.last_sequence());
  return out;
}

pb::EngineStatus Engine::status() const {
  const std::lock_guard lock(mutex_);
  pb::EngineStatus out;
  out.set_state(health_);
  out.set_failure(failure_);
  out.set_engine_id(state_.engine_id());
  out.set_last_sequence(state_.last_sequence());
  out.set_last_snapshot_sequence(last_snapshot_sequence_);
  out.set_started_at_ms(started_at_ms_);
  out.set_orders_received(orders_received_);
  out.set_orders_accepted(orders_accepted_);
  out.set_orders_rejected(orders_rejected_);
  out.set_trades_executed(trades_executed_);
  out.set_orders_cancelled(orders_cancelled_);
  out.set_commands_processed(commands_processed_);
  out.set_duplicate_commands(duplicate_commands_);
  out.set_open_orders(state_.open_order_count());
  // The SYSTEM ledger account is not a customer.
  const auto accounts = state_.ledger().accounts().size();
  out.set_accounts(accounts == 0 ? 0 : accounts - 1);
  out.set_wal_bytes(wal_ ? wal_->size() : 0);
  out.set_log_syncs(log_syncs_);
  {
    const std::lock_guard latency(latency_mutex_);
    command_latency_.summarise(out.mutable_command_latency());
  }
  matching_latency_.summarise(out.mutable_matching_latency());
  sync_latency_.summarise(out.mutable_sync_latency());
  *out.mutable_recovery() = recovery_;
  out.set_durability(options_.durability == Durability::kSync ? "fdatasync-per-command"
                                                              : "buffered (unsafe)");
  return out;
}

pb::ReconcileResponse Engine::reconcile() const {
  const std::lock_guard lock(mutex_);
  require_ready();
  pb::ReconcileResponse out;
  const auto violations = state_.check_invariants();
  out.set_consistent(violations.empty());
  for (const auto& violation : violations) {
    if (out.violations_size() == 100) break;
    out.add_violations(violation);
  }
  out.set_sequence(state_.last_sequence());
  return out;
}

Sequence Engine::last_sequence() const {
  const std::lock_guard lock(mutex_);
  return state_.last_sequence();
}

std::vector<std::string> Engine::read_batches(Sequence from_sequence, std::size_t max_batches,
                                              int wait_ms, Sequence* next_sequence) const {
  std::vector<std::uint64_t> offsets;
  {
    std::unique_lock lock(mutex_);
    require_ready();
    from_sequence = std::max<Sequence>(from_sequence, 1);
    committed_.wait_for(lock, std::chrono::milliseconds(wait_ms),
                        [&] { return state_.last_sequence() >= from_sequence; });
    *next_sequence = from_sequence;
    if (state_.last_sequence() < from_sequence) return {};

    // The record containing from_sequence is the last one starting at or before.
    auto it =
        std::upper_bound(index_.begin(), index_.end(), from_sequence,
                         [](Sequence value, const auto& entry) { return value < entry.first; });
    if (it != index_.begin()) --it;
    for (; it != index_.end() && offsets.size() < max_batches; ++it) {
      offsets.push_back(it->second);
    }
  }
  // Committed records never change, so they are read without the lock.
  std::vector<std::string> batches;
  batches.reserve(offsets.size());
  for (const std::uint64_t offset : offsets) {
    WalRecord record = wal_->read(offset);
    *next_sequence = record.first_sequence + record.event_count;
    batches.push_back(std::move(record.payload));
  }
  return batches;
}

pb::Snapshot Engine::export_state() const {
  const std::lock_guard lock(mutex_);
  return state_.to_snapshot();
}

}  // namespace mp
