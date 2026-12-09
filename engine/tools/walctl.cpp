// matchpoint-walctl: offline inspection of an engine data directory.
//
//   matchpoint-walctl dump   <data-dir> [limit]   print the newest records
//   matchpoint-walctl verify <data-dir>           replay from the first record,
//                                                 check invariants, and compare
//                                                 with every snapshot
//
// Both are read only apart from removing nothing: the engine must be stopped.

#include <algorithm>
#include <deque>
#include <iostream>
#include <map>
#include <string>

#include "mp/domain/state.hpp"
#include "mp/persistence/snapshot_store.hpp"
#include "mp/persistence/wal.hpp"

namespace {

const char* body_name(const mp::pb::Event& event) {
  switch (event.body_case()) {
    case mp::pb::Event::kEngineInitialized:
      return "EngineInitialized";
    case mp::pb::Event::kAccountOpened:
      return "AccountOpened";
    case mp::pb::Event::kFundsDeposited:
      return "FundsDeposited";
    case mp::pb::Event::kInventoryDeposited:
      return "InventoryDeposited";
    case mp::pb::Event::kOrderAccepted:
      return "OrderAccepted";
    case mp::pb::Event::kOrderRejected:
      return "OrderRejected";
    case mp::pb::Event::kOrderRested:
      return "OrderRested";
    case mp::pb::Event::kTradeExecuted:
      return "TradeExecuted";
    case mp::pb::Event::kOrderClosed:
      return "OrderClosed";
    case mp::pb::Event::kInstrumentStatusChanged:
      return "InstrumentStatusChanged";
    default:
      return "Unknown";
  }
}

int dump(const std::filesystem::path& directory, std::size_t limit) {
  mp::Wal wal(directory / "wal.log", mp::Durability::kSync);
  std::deque<mp::WalRecord> newest;
  const auto scan = wal.scan([&](const mp::WalRecord& record) {
    newest.push_back(record);
    if (newest.size() > limit) newest.pop_front();
  });
  for (const auto& record : newest) {
    mp::pb::EventBatch batch;
    batch.ParseFromString(record.payload);
    std::cout << "offset=" << record.offset << " seq=" << record.first_sequence
              << " events=" << record.event_count << " bytes=" << record.payload.size();
    if (batch.has_command()) std::cout << " command=" << batch.command().idempotency_key();
    std::cout << " [";
    for (int i = 0; i < batch.events_size(); ++i) {
      std::cout << (i ? ", " : "") << body_name(batch.events(i));
    }
    std::cout << "]\n";
  }
  std::cout << scan.records << " records, last sequence " << scan.last_sequence << ", "
            << scan.truncated_bytes << " bytes of incomplete tail\n";
  return 0;
}

int verify(const std::filesystem::path& directory) {
  mp::Wal wal(directory / "wal.log", mp::Durability::kSync);
  mp::SnapshotStore store(directory);
  std::map<mp::Sequence, std::string> snapshots;
  int problems = 0;
  for (const auto& path : store.list()) {
    try {
      const auto snapshot = mp::SnapshotStore::load(path);
      snapshots[snapshot.last_sequence()] = snapshot.SerializeAsString();
    } catch (const std::exception& error) {
      std::cout << "BAD SNAPSHOT " << path.filename().string() << ": " << error.what() << "\n";
      ++problems;
    }
  }
  mp::State state;
  std::size_t compared = 0;
  const auto scan = wal.scan([&](const mp::WalRecord& record) {
    mp::pb::EventBatch batch;
    if (!batch.ParseFromString(record.payload)) throw mp::CorruptionError("undecodable record");
    state.apply(batch);
    const auto it = snapshots.find(state.last_sequence());
    if (it != snapshots.end()) {
      ++compared;
      if (state.to_snapshot().SerializeAsString() != it->second) {
        std::cout << "SNAPSHOT DISAGREES with replay at sequence " << it->first << "\n";
        ++problems;
      }
    }
  });
  for (const auto& violation : state.check_invariants()) {
    std::cout << "INVARIANT " << violation << "\n";
    ++problems;
  }
  std::cout << "replayed " << scan.records << " records to sequence " << state.last_sequence()
            << "; compared " << compared << " snapshots; " << scan.truncated_bytes
            << " bytes of incomplete tail; " << problems << " problems\n";
  return problems == 0 ? 0 : 1;
}

}  // namespace

int main(int argc, char** argv) {
  const std::string mode = argc > 1 ? argv[1] : "";
  if (argc < 3 || (mode != "dump" && mode != "verify")) {
    std::cerr << "usage: matchpoint-walctl dump|verify <data-dir> [limit]\n";
    return 2;
  }
  try {
    if (!std::filesystem::exists(std::filesystem::path(argv[2]) / "wal.log")) {
      std::cerr << "no wal.log in " << argv[2] << "\n";
      return 2;
    }
    if (mode == "verify") return verify(argv[2]);
    return dump(argv[2], argc > 3 ? std::stoul(argv[3]) : 20);
  } catch (const std::exception& error) {
    std::cerr << "error: " << error.what() << "\n";
    return 1;
  }
}
