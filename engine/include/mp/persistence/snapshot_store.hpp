#pragma once

// Versioned, checksummed snapshots, published atomically by rename.
//
//   header (36 bytes): "MPSNAP01" | u32 version | u64 last sequence |
//                      u64 payload length | u32 payload CRC32C |
//                      u32 header CRC32C
//   payload: a serialised Snapshot

#include <cstdint>
#include <filesystem>
#include <vector>

#include "mp/domain/types.hpp"

namespace mp {

class SnapshotStore {
 public:
  static constexpr std::size_t kHeaderSize = 36;
  static constexpr std::uint32_t kFormatVersion = 1;
  static constexpr std::size_t kKeep = 2;

  explicit SnapshotStore(std::filesystem::path directory);

  void write(const pb::Snapshot& snapshot) const;
  // Snapshot files, newest first.
  [[nodiscard]] std::vector<std::filesystem::path> list() const;
  // Throws CorruptionError if the file is not a complete, intact snapshot.
  [[nodiscard]] static pb::Snapshot load(const std::filesystem::path& path);
  [[nodiscard]] static Sequence sequence_of(const std::filesystem::path& path);

 private:
  std::filesystem::path directory_;
};

}  // namespace mp
