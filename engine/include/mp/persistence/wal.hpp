#pragma once

// Append-only write-ahead log.
//
//   file header (16 bytes):  "MPWAL001" | u32 format version | u32 zero
//   record header (32 bytes):
//       u32 magic | u16 version | u16 type | u64 first sequence |
//       u32 event count | u32 payload length | u32 payload CRC32C |
//       u32 header CRC32C (over the 28 bytes before it)
//   payload: a serialised EventBatch (event ids, types and the command id
//            are inside it)
//
// All integers are little endian. One record holds one command's whole batch,
// so a command is either entirely in the log or not at all.

#include <cstdint>
#include <filesystem>
#include <functional>
#include <string>

#include "mp/persistence/file.hpp"

namespace mp {

enum class Durability {
  kSync,     // fdatasync before every acknowledgement (the default)
  kBuffered  // for benchmarking the non-disk cost only; loses data on power loss
};

struct WalRecord {
  std::uint64_t offset = 0;
  std::uint64_t first_sequence = 0;
  std::uint32_t event_count = 0;
  std::string payload;
};

struct WalScan {
  std::uint64_t end_offset = 0;       // where the next record goes
  std::uint64_t truncated_bytes = 0;  // incomplete tail found after end_offset
  std::uint64_t last_sequence = 0;
  std::uint64_t records = 0;
};

class Wal {
 public:
  static constexpr std::size_t kFileHeaderSize = 16;
  static constexpr std::size_t kRecordHeaderSize = 32;
  static constexpr std::uint32_t kFormatVersion = 1;
  static constexpr std::uint32_t kMaxPayload = 16 * 1024 * 1024;

  Wal(std::filesystem::path path, Durability durability);

  // Validates every record in order and passes it to visit.
  //
  // A tail that ends before its record does is what a crash during an append
  // leaves behind; it was never acknowledged, and is reported as
  // truncated_bytes. Anything else that fails validation throws
  // CorruptionError.
  WalScan scan(const std::function<void(const WalRecord&)>& visit);

  // Removes the incomplete tail found by scan(). Call before appending.
  void discard_tail();

  // Writes a record without making it durable and returns its offset. Nothing
  // may be acknowledged until sync() has returned.
  std::uint64_t write(std::uint64_t first_sequence, std::uint32_t event_count,
                      const std::string& payload);
  // Makes every record written so far durable.
  //
  // write() and sync() throw IoError, after which the log must not be used
  // again: the outcome is unknown. Unsynced records are discarded best effort.
  void sync();
  // write() followed by sync().
  std::uint64_t append(std::uint64_t first_sequence, std::uint32_t event_count,
                       const std::string& payload);

  // Reads one already validated record.
  [[nodiscard]] WalRecord read(std::uint64_t offset) const;

  [[nodiscard]] std::uint64_t size() const { return end_; }

 private:
  std::filesystem::path path_;
  Durability durability_;
  File file_;
  void discard_unsynced() noexcept;

  std::uint64_t end_ = kFileHeaderSize;
  std::uint64_t synced_end_ = kFileHeaderSize;
};

}  // namespace mp
