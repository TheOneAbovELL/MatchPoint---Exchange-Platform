// Engine-only benchmarks. No network, no database.
//
//   matchpoint-bench [--out results.md] [--scale 1.0] [--seconds 10]
//   matchpoint-bench --layer buffered [--scale 0.02]   one layer only, for profilers
//
// Three layers are measured separately so that disk latency is never mixed into
// a matching number:
//   core      plan + apply in memory (no serialisation, no log)
//   buffered  the real commit path without fdatasync
//   durable   the real commit path with fdatasync before every acknowledgement

#include <sys/resource.h>
#include <sys/utsname.h>

#include <algorithm>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <fstream>
#include <functional>
#include <iostream>
#include <memory>
#include <random>
#include <sstream>
#include <string>
#include <thread>
#include <vector>

#include "mp/engine.hpp"

namespace {

using namespace mp;
using Clock = std::chrono::steady_clock;

struct Row {
  std::string layer;
  std::string scenario;
  std::size_t operations = 0;
  double seconds = 0;
  std::vector<std::uint32_t> nanos;
  std::size_t errors = 0;
};

double percentile(std::vector<std::uint32_t>& sorted, double p) {
  if (sorted.empty()) return 0;
  const auto index = static_cast<std::size_t>(p * static_cast<double>(sorted.size() - 1));
  return sorted[index] / 1000.0;  // microseconds
}

std::string read_field(const std::string& path, const std::string& key) {
  std::ifstream file(path);
  std::string line;
  while (std::getline(file, line)) {
    if (line.rfind(key, 0) == 0) {
      const auto colon = line.find(':');
      const auto start = line.find_first_not_of(" \t", colon + 1);
      return line.substr(start);
    }
  }
  return "unknown";
}

double cpu_seconds() {
  rusage usage{};
  getrusage(RUSAGE_SELF, &usage);
  const auto seconds = [](const timeval& t) { return t.tv_sec + t.tv_usec / 1e6; };
  return seconds(usage.ru_utime) + seconds(usage.ru_stime);
}

class TempDir {
 public:
  TempDir() {
    // Next to the working directory rather than /tmp, which is often a RAM disk
    // and would make fdatasync look free.
    std::string pattern = "./bench-data-XXXXXX";
    if (::mkdtemp(pattern.data()) == nullptr) std::abort();
    path_ = pattern;
  }
  ~TempDir() { std::filesystem::remove_all(path_); }
  const std::filesystem::path& path() const { return path_; }

 private:
  std::filesystem::path path_;
};

// A command source and sink common to all layers.
class Target {
 public:
  virtual ~Target() = default;
  virtual void open(const std::string& account) = 0;
  virtual pb::CommandOutcome submit(const SubmitCommand& command) = 0;
  virtual pb::CommandOutcome cancel(const CancelCommand& command) = 0;
  virtual std::size_t open_orders() const = 0;
  virtual std::vector<std::string> violations() const = 0;
};

const AccountGrant kGrant{500'000'000'000'000, 1'000'000'000};

class CoreTarget final : public Target {
 public:
  CoreTarget() { state_.apply(plan_genesis("bench", default_instruments(), 0).batch); }
  void open(const std::string& account) override {
    state_.apply(plan_open_account(state_, account, kGrant, 1).batch);
  }
  pb::CommandOutcome submit(const SubmitCommand& command) override {
    Plan plan = plan_submit(state_, command, 1);
    state_.apply(plan.batch);
    return std::move(plan.outcome);
  }
  pb::CommandOutcome cancel(const CancelCommand& command) override {
    Plan plan = plan_cancel(state_, command, 1);
    state_.apply(plan.batch);
    return std::move(plan.outcome);
  }
  std::size_t open_orders() const override { return state_.open_order_count(); }
  std::vector<std::string> violations() const override { return state_.check_invariants(); }

 private:
  State state_;
};

class EngineTarget final : public Target {
 public:
  explicit EngineTarget(Durability durability, std::uint64_t snapshot_every = 0,
                        std::size_t commit_group = EngineOptions{}.max_commit_group) {
    EngineOptions options;
    options.max_commit_group = commit_group;
    options.data_dir = dir_.path();
    options.durability = durability;
    options.snapshot_every_events = snapshot_every;
    options.grant = kGrant;
    options_ = options;
    engine_ = std::make_unique<Engine>(options);
  }
  void open(const std::string& account) override { engine_->open_account(account); }
  pb::CommandOutcome submit(const SubmitCommand& command) override {
    return engine_->submit(command).outcome;
  }
  pb::CommandOutcome cancel(const CancelCommand& command) override {
    return engine_->cancel(command).outcome;
  }
  std::size_t open_orders() const override { return engine_->status().open_orders(); }
  std::vector<std::string> violations() const override {
    const auto report = engine_->reconcile();
    return {report.violations().begin(), report.violations().end()};
  }
  Engine& engine() { return *engine_; }
  // Stops the engine and starts it again, returning its recovery report.
  pb::RecoveryReport restart() {
    engine_.reset();
    engine_ = std::make_unique<Engine>(options_);
    return engine_->status().recovery();
  }

 private:
  TempDir dir_;
  EngineOptions options_;
  std::unique_ptr<Engine> engine_;
};

struct Workload {
  explicit Workload(Target& t, std::uint64_t seed = 42) : target(t), random(seed) {
    for (int i = 0; i < 16; ++i) {
      accounts.push_back("account-" + std::to_string(i));
      target.open(accounts.back());
    }
  }

  SubmitCommand order(std::size_t account, pb::Side side, Price price, Quantity quantity,
                      const std::string& instrument = "ALPHA") {
    SubmitCommand command;
    command.account_id = accounts[account];
    command.idempotency_key = "k" + std::to_string(++keys);
    command.instrument = instrument;
    command.side = side;
    command.type = pb::ORDER_TYPE_LIMIT;
    command.tif = pb::TIME_IN_FORCE_GTC;
    command.limit_price = price;
    command.quantity = quantity;
    return command;
  }

  std::int64_t pick(std::int64_t low, std::int64_t high) {
    return std::uniform_int_distribution<std::int64_t>(low, high)(random);
  }

  Target& target;
  std::mt19937_64 random;
  std::vector<std::string> accounts;
  std::uint64_t keys = 0;
};

// Times each call of `operation`. `prepare` runs outside the measurement.
Row measure(const std::string& layer, const std::string& scenario, std::size_t operations,
            const std::function<void(std::size_t)>& operation,
            const std::function<void(std::size_t)>& prepare = {}) {
  Row row{layer, scenario, operations, 0, {}, 0};
  row.nanos.reserve(operations);
  Clock::duration busy{};
  for (std::size_t i = 0; i < operations; ++i) {
    if (prepare) prepare(i);
    const auto start = Clock::now();
    operation(i);
    const auto elapsed = Clock::now() - start;
    busy += elapsed;
    row.nanos.push_back(static_cast<std::uint32_t>(std::min<std::int64_t>(
        std::chrono::duration_cast<std::chrono::nanoseconds>(elapsed).count(), UINT32_MAX)));
  }
  row.seconds = std::chrono::duration<double>(busy).count();
  return row;
}

// The scenario set, run against one layer.
void scenarios(const std::string& layer, const std::function<std::unique_ptr<Target>()>& make,
               std::size_t n, std::vector<Row>& rows) {
  const auto finish = [](Target& target, const std::string& scenario) {
    const auto violations = target.violations();
    if (!violations.empty()) {
      std::cerr << "INVARIANT VIOLATION after " << scenario << ": " << violations.front() << "\n";
      std::exit(1);
    }
  };

  {  // Resting inserts across 200 price levels, then cancels in random order.
    auto target = make();
    Workload w(*target);
    std::vector<std::pair<std::size_t, OrderId>> placed;
    placed.reserve(n);
    std::size_t errors = 0;
    SubmitCommand next;
    auto row = measure(
        layer, "insert (no match)", n,
        [&](std::size_t i) {
          const auto outcome = w.target.submit(next);
          if (outcome.reject_reason() != 0) ++errors;
          placed.emplace_back(i % 16, outcome.order().order_id());
        },
        [&](std::size_t i) {
          const bool buy = i % 2 == 0;
          next = w.order(i % 16, buy ? pb::SIDE_BUY : pb::SIDE_SELL,
                         buy ? 9'999 - w.pick(0, 99) : 10'001 + w.pick(0, 99), w.pick(1, 100));
        });
    row.errors = errors;
    rows.push_back(std::move(row));
    std::shuffle(placed.begin(), placed.end(), w.random);
    CancelCommand cancel;
    std::size_t cancel_errors = 0;
    auto cancelled = measure(
        layer, "cancel (random position)", placed.size(),
        [&](std::size_t) {
          if (w.target.cancel(cancel).reject_reason() != 0) ++cancel_errors;
        },
        [&](std::size_t i) {
          cancel = {w.accounts[placed[i].first], "c" + std::to_string(i), placed[i].second};
        });
    cancelled.errors = cancel_errors;
    rows.push_back(std::move(cancelled));
    finish(*target, "insert/cancel");
  }

  {  // One maker, one taker, one price level.
    auto target = make();
    Workload w(*target);
    SubmitCommand taker;
    std::size_t errors = 0;
    auto row = measure(
        layer, "single-level match", n,
        [&](std::size_t) {
          const auto outcome = w.target.submit(taker);
          if (outcome.fills_size() != 1) ++errors;
        },
        [&](std::size_t) {
          w.target.submit(w.order(0, pb::SIDE_SELL, 10'000, 10));
          taker = w.order(1, pb::SIDE_BUY, 10'000, 10);
        });
    row.errors = errors;
    rows.push_back(std::move(row));
    finish(*target, "single-level match");
  }

  {  // The taker walks ten price levels.
    auto target = make();
    Workload w(*target);
    SubmitCommand taker;
    std::size_t errors = 0;
    auto row = measure(
        layer, "10-level sweep", n / 10,
        [&](std::size_t) {
          if (w.target.submit(taker).fills_size() != 10) ++errors;
        },
        [&](std::size_t) {
          for (int level = 0; level < 10; ++level) {
            w.target.submit(w.order(0, pb::SIDE_SELL, 10'000 + level, 5));
          }
          taker = w.order(1, pb::SIDE_BUY, 10'009, 50);
        });
    row.errors = errors;
    rows.push_back(std::move(row));
    finish(*target, "sweep");
  }

  {  // Small takers against one large resting order.
    auto target = make();
    Workload w(*target);
    SubmitCommand taker;
    auto row = measure(
        layer, "partial fill of a large order", n, [&](std::size_t) { w.target.submit(taker); },
        [&](std::size_t i) {
          if (i % 5'000 == 0) w.target.submit(w.order(0, pb::SIDE_SELL, 10'000, 5'000));
          taker = w.order(1 + i % 8, pb::SIDE_BUY, 10'000, 1);
        });
    rows.push_back(std::move(row));
    finish(*target, "partial fills");
  }

  {  // A deep book: 100,000 resting orders, then marketable and passive flow.
    auto target = make();
    Workload w(*target);
    const std::size_t depth = std::max<std::size_t>(1'000, n * 2);
    for (std::size_t i = 0; i < depth; ++i) {
      const bool buy = i % 2 == 0;
      w.target.submit(w.order(i % 16, buy ? pb::SIDE_BUY : pb::SIDE_SELL,
                              buy ? 9'999 - w.pick(0, 1'999) : 10'001 + w.pick(0, 1'999),
                              w.pick(1, 100)));
    }
    SubmitCommand command;
    auto row = measure(
        layer, "mixed flow on " + std::to_string(depth) + " resting orders", n,
        [&](std::size_t) { w.target.submit(command); },
        [&](std::size_t i) {
          const bool buy = w.pick(0, 1) == 0;
          const Price price = buy ? 10'000 + w.pick(-20, 5) : 10'000 + w.pick(-5, 20);
          command = w.order(i % 16, buy ? pb::SIDE_BUY : pb::SIDE_SELL, price, w.pick(1, 50));
        });
    rows.push_back(std::move(row));
    finish(*target, "deep book");
  }

  {  // Four instruments, bursts of orders, 40% cancellations.
    auto target = make();
    Workload w(*target);
    const std::vector<std::pair<std::string, Price>> markets{
        {"ALPHA", 10'000}, {"BETA", 25'000}, {"GAMMA", 4'500}, {"DELTA", 50'000}};
    std::deque<std::pair<std::string, OrderId>> live;
    SubmitCommand submit;
    CancelCommand cancel;
    bool cancelling = false;
    auto row = measure(
        layer, "4 instruments, 40% cancels", n * 2,
        [&](std::size_t) {
          if (cancelling) {
            w.target.cancel(cancel);
          } else {
            const auto outcome = w.target.submit(submit);
            if (outcome.order().status() == pb::ORDER_STATUS_ACCEPTED) {
              live.emplace_back(submit.account_id, outcome.order().order_id());
            }
          }
        },
        [&](std::size_t i) {
          cancelling = w.pick(0, 99) < 40 && !live.empty();
          if (cancelling) {
            cancel = {live.front().first, "x" + std::to_string(i), live.front().second};
            live.pop_front();
            return;
          }
          const auto& [symbol, mid] = markets[static_cast<std::size_t>(w.pick(0, 3))];
          const bool buy = w.pick(0, 1) == 0;
          const Price price = mid + (buy ? w.pick(-10, 2) : w.pick(-2, 10)) * 10;
          submit = w.order(static_cast<std::size_t>(w.pick(0, 15)),
                           buy ? pb::SIDE_BUY : pb::SIDE_SELL, price, w.pick(1, 20), symbol);
        });
    rows.push_back(std::move(row));
    finish(*target, "multi instrument");
  }
}

// Continuous submission for a fixed time, with periodic snapshots as shipped.
Row sustained(const std::string& layer, Durability durability, int seconds, bool snapshots) {
  EngineTarget target(durability, snapshots ? EngineOptions{}.snapshot_every_events : 0);
  Workload w(target);
  Row row{layer,
          "sustained " + std::to_string(seconds) + "s " +
              (snapshots ? "with snapshots" : "without snapshots"),
          0,
          0,
          {},
          0};
  const auto start = Clock::now();
  const auto end = start + std::chrono::seconds(seconds);
  while (Clock::now() < end) {
    const bool buy = w.pick(0, 1) == 0;
    const auto command =
        w.order(static_cast<std::size_t>(w.pick(0, 15)), buy ? pb::SIDE_BUY : pb::SIDE_SELL,
                10'000 + (buy ? w.pick(-10, 3) : w.pick(-3, 10)), w.pick(1, 20));
    const auto before = Clock::now();
    const auto outcome = target.submit(command);
    row.nanos.push_back(static_cast<std::uint32_t>(std::min<std::int64_t>(
        std::chrono::duration_cast<std::chrono::nanoseconds>(Clock::now() - before).count(),
        UINT32_MAX)));
    if (outcome.reject_reason() != 0) ++row.errors;
    ++row.operations;
  }
  row.seconds = std::chrono::duration<double>(Clock::now() - start).count();
  return row;
}

// Many callers at once with real syncs: group commit off (1) against on (128).
std::string group_commit_table(int seconds) {
  std::ostringstream out;
  out << "\n## Group commit (durable, concurrent callers)\n\n"
      << "| Callers | Max group | Throughput/s | p50 us | p95 us | p99 us | Commands per sync |\n"
      << "|---:|---:|---:|---:|---:|---:|---:|\n";
  for (const int callers : {1, 4, 16, 64}) {
    for (const std::size_t group : {std::size_t{1}, std::size_t{128}}) {
      EngineTarget target(Durability::kSync, 0, group);
      Workload w(target);
      const auto syncs_before = target.engine().status().log_syncs();
      std::vector<std::vector<std::uint32_t>> nanos(static_cast<std::size_t>(callers));
      const auto start = Clock::now();
      const auto end = start + std::chrono::seconds(seconds);
      std::vector<std::thread> threads;
      for (int t = 0; t < callers; ++t) {
        threads.emplace_back([&, t] {
          std::mt19937_64 random(static_cast<std::uint64_t>(t));
          for (std::uint64_t i = 0; Clock::now() < end; ++i) {
            SubmitCommand command;
            command.account_id = w.accounts[static_cast<std::size_t>(t) % w.accounts.size()];
            command.idempotency_key = std::to_string(t) + "-" + std::to_string(i);
            command.instrument = "ALPHA";
            command.side = random() % 2 ? pb::SIDE_BUY : pb::SIDE_SELL;
            command.type = pb::ORDER_TYPE_LIMIT;
            command.limit_price = 10'000 + static_cast<Price>(random() % 11) - 5;
            command.quantity = 1 + static_cast<Quantity>(random() % 20);
            const auto before = Clock::now();
            target.engine().submit(command);
            nanos[static_cast<std::size_t>(t)].push_back(
                static_cast<std::uint32_t>(std::min<std::int64_t>(
                    std::chrono::duration_cast<std::chrono::nanoseconds>(Clock::now() - before)
                        .count(),
                    UINT32_MAX)));
          }
        });
      }
      for (auto& thread : threads) thread.join();
      const double elapsed = std::chrono::duration<double>(Clock::now() - start).count();
      std::vector<std::uint32_t> all;
      for (const auto& list : nanos) all.insert(all.end(), list.begin(), list.end());
      std::sort(all.begin(), all.end());
      const auto syncs = target.engine().status().log_syncs() - syncs_before;
      const auto violations = target.violations();
      if (!violations.empty()) {
        std::cerr << "INVARIANT VIOLATION: " << violations.front() << "\n";
        std::exit(1);
      }
      char line[256];
      std::snprintf(line, sizeof(line), "| %d | %zu | %.0f | %.0f | %.0f | %.0f | %.1f |\n",
                    callers, group, static_cast<double>(all.size()) / elapsed,
                    percentile(all, 0.50), percentile(all, 0.95), percentile(all, 0.99),
                    static_cast<double>(all.size()) / static_cast<double>(syncs ? syncs : 1));
      out << line;
    }
  }
  return out.str();
}

std::string recovery_table(std::size_t scale) {
  std::ostringstream out;
  out << "\n## Recovery time\n\n"
      << "| Orders in log | Events replayed | Starting point | Recovery (ms) |\n"
      << "|---:|---:|---|---:|\n";
  for (const std::size_t orders : {scale / 4, scale, scale * 4}) {
    EngineTarget target(Durability::kBuffered);
    Workload w(target);
    for (std::size_t i = 0; i < orders; ++i) {
      const bool buy = w.pick(0, 1) == 0;
      target.submit(w.order(i % 16, buy ? pb::SIDE_BUY : pb::SIDE_SELL,
                            10'000 + (buy ? w.pick(-10, 3) : w.pick(-3, 10)), w.pick(1, 20)));
    }
    const auto full = target.restart();
    out << "| " << orders << " | " << full.replayed_events() << " | log only | "
        << full.duration_micros() / 1000.0 << " |\n";
    target.engine().take_snapshot();
    const auto snapshotted = target.restart();
    out << "| " << orders << " | " << snapshotted.replayed_events() << " | snapshot at head | "
        << snapshotted.duration_micros() / 1000.0 << " |\n";
  }
  return out.str();
}

}  // namespace

int main(int argc, char** argv) {
  std::string out_path;
  double scale = 1.0;
  int seconds = 10;
  std::string only_layer;
  for (int i = 1; i + 1 < argc; i += 2) {
    const std::string flag = argv[i];
    if (flag == "--out") out_path = argv[i + 1];
    if (flag == "--scale") scale = std::stod(argv[i + 1]);
    if (flag == "--seconds") seconds = std::stoi(argv[i + 1]);
    if (flag == "--layer") only_layer = argv[i + 1];
  }
  const auto n = static_cast<std::size_t>(50'000 * scale);
  const auto wall = Clock::now();
  const double cpu = cpu_seconds();

  std::vector<Row> rows;
  if (!only_layer.empty()) {
    const auto durability = only_layer == "durable" ? Durability::kSync : Durability::kBuffered;
    scenarios(
        only_layer,
        [&]() -> std::unique_ptr<Target> {
          if (only_layer == "core") return std::make_unique<CoreTarget>();
          return std::make_unique<EngineTarget>(durability);
        },
        n, rows);
    for (const auto& row : rows)
      std::printf("%s: %zu commands\n", row.scenario.c_str(), row.operations);
    return 0;
  }
  std::cerr << "core...\n";
  scenarios("core", [] { return std::make_unique<CoreTarget>(); }, n, rows);
  std::cerr << "buffered...\n";
  scenarios(
      "buffered", [] { return std::make_unique<EngineTarget>(Durability::kBuffered); }, n, rows);
  std::cerr << "durable...\n";
  scenarios(
      "durable", [] { return std::make_unique<EngineTarget>(Durability::kSync); },
      std::max<std::size_t>(200, n / 50), rows);
  std::cerr << "sustained...\n";
  rows.push_back(sustained("buffered", Durability::kBuffered, seconds, false));
  rows.push_back(sustained("buffered", Durability::kBuffered, seconds, true));
  rows.push_back(sustained("durable", Durability::kSync, seconds, true));
  std::cerr << "group commit...\n";
  const std::string grouped = group_commit_table(std::max(1, seconds / 2));
  std::cerr << "recovery...\n";
  const std::string recovery = recovery_table(std::max<std::size_t>(400, n / 2));

  utsname system{};
  uname(&system);
  std::ostringstream report;
  report
      << "## Environment\n\n"
      << "- CPU: " << read_field("/proc/cpuinfo", "model name") << " ("
      << std::thread::hardware_concurrency() << " logical CPUs)\n"
      << "- Memory visible to the process: " << read_field("/proc/meminfo", "MemTotal") << "\n"
      << "- Kernel: " << system.sysname << " " << system.release << "\n"
      << "- Compiler: g++ " << __VERSION__ << ", -O3 -DNDEBUG, C++20\n"
      << "- Log device: the filesystem of the working directory\n\n"
      << "## Engine results\n\n"
      << "Latency is per command in microseconds. Throughput is commands per second of time spent\n"
      << "inside the measured command (set-up commands are excluded), single threaded.\n\n"
      << "| Layer | Scenario | Commands | Throughput/s | p50 | p95 | p99 | max | Errors |\n"
      << "|---|---|---:|---:|---:|---:|---:|---:|---:|\n";
  for (auto& row : rows) {
    std::sort(row.nanos.begin(), row.nanos.end());
    char line[512];
    std::snprintf(line, sizeof(line),
                  "| %s | %s | %zu | %.0f | %.1f | %.1f | %.1f | %.0f | %zu |\n", row.layer.c_str(),
                  row.scenario.c_str(), row.operations, row.operations / row.seconds,
                  percentile(row.nanos, 0.50), percentile(row.nanos, 0.95),
                  percentile(row.nanos, 0.99), percentile(row.nanos, 1.0), row.errors);
    report << line;
  }
  report << grouped << recovery << "\n## Resource use of the whole run\n\n"
         << "- Wall time: " << std::chrono::duration<double>(Clock::now() - wall).count() << " s\n"
         << "- CPU time: " << cpu_seconds() - cpu << " s\n"
         << "- Peak resident memory: " << read_field("/proc/self/status", "VmHWM") << "\n";

  std::cout << report.str();
  if (!out_path.empty()) std::ofstream(out_path) << report.str();
  return 0;
}
