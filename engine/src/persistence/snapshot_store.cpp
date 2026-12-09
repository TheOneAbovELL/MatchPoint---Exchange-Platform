#include "mp/persistence/snapshot_store.hpp"

#include <algorithm>
#include <cstdio>
#include <string>
#include <string_view>

#include "mp/persistence/crc32c.hpp"
#include "mp/persistence/fault.hpp"
#include "mp/persistence/file.hpp"

namespace mp {
namespace {
constexpr std::string_view kMagic = "MPSNAP01";
constexpr std::string_view kPrefix = "snapshot-";
constexpr std::string_view kSuffix = ".snap";
}  // namespace

SnapshotStore::SnapshotStore(std::filesystem::path directory) : directory_(std::move(directory)) {}

void SnapshotStore::write(const pb::Snapshot& snapshot) const {
  std::string payload;
  if (!snapshot.SerializeToString(&payload)) throw IoError("snapshot: serialisation failed");

  std::string header(kMagic);
  put_le<std::uint32_t>(header, kFormatVersion);
  put_le<std::uint64_t>(header, snapshot.last_sequence());
  put_le<std::uint64_t>(header, payload.size());
  put_le<std::uint32_t>(header, crc32c(payload));
  put_le<std::uint32_t>(header, crc32c(header));

  char name[64];
  std::snprintf(name, sizeof(name), "snapshot-%020llu.snap",
                static_cast<unsigned long long>(snapshot.last_sequence()));
  const auto target = directory_ / name;
  const auto temporary = directory_ / (std::string(name) + ".tmp");
  {
    const File file(temporary, O_WRONLY | O_CREAT | O_TRUNC);
    file.write_at(header, 0);
    if (fault::armed("mid_snapshot")) {
      file.write_at(std::string_view(payload).substr(0, payload.size() / 2), header.size());
      file.sync();
      fault::crash_if_armed("mid_snapshot");
    }
    file.write_at(payload, header.size());
    file.sync();
  }
  std::filesystem::rename(temporary, target);
  sync_directory(directory_);

  const auto existing = list();
  for (std::size_t i = kKeep; i < existing.size(); ++i) std::filesystem::remove(existing[i]);
}

std::vector<std::filesystem::path> SnapshotStore::list() const {
  std::vector<std::filesystem::path> files;
  for (const auto& entry : std::filesystem::directory_iterator(directory_)) {
    const std::string name = entry.path().filename().string();
    if (name.starts_with(kPrefix) && name.ends_with(kSuffix)) files.push_back(entry.path());
  }
  // Zero padded sequence numbers make name order equal sequence order.
  std::sort(files.rbegin(), files.rend());
  return files;
}

Sequence SnapshotStore::sequence_of(const std::filesystem::path& path) {
  const std::string name = path.filename().string();
  const std::string digits =
      name.substr(kPrefix.size(), name.size() - kPrefix.size() - kSuffix.size());
  if (digits.empty() || digits.find_first_not_of("0123456789") != std::string::npos) {
    throw CorruptionError("snapshot: unrecognised file name " + name);
  }
  return std::stoull(digits);
}

pb::Snapshot SnapshotStore::load(const std::filesystem::path& path) {
  const File file(path, O_RDONLY);
  const std::uint64_t size = file.size();
  std::string header;
  if (size < kHeaderSize || !file.read_at(header, kHeaderSize, 0)) {
    throw CorruptionError("snapshot: file is shorter than its header");
  }
  const std::string_view view(header);
  if (view.substr(0, 8) != kMagic ||
      crc32c(view.substr(0, 32)) != get_le<std::uint32_t>(view, 32)) {
    throw CorruptionError("snapshot: bad header");
  }
  if (get_le<std::uint32_t>(view, 8) != kFormatVersion) {
    throw CorruptionError("snapshot: unsupported format version");
  }
  const auto sequence = get_le<std::uint64_t>(view, 12);
  const auto length = get_le<std::uint64_t>(view, 20);
  std::string payload;
  if (length != size - kHeaderSize || !file.read_at(payload, length, kHeaderSize)) {
    throw CorruptionError("snapshot: wrong length");
  }
  if (crc32c(payload) != get_le<std::uint32_t>(view, 28)) {
    throw CorruptionError("snapshot: payload checksum mismatch");
  }
  pb::Snapshot snapshot;
  if (!snapshot.ParseFromString(payload) || snapshot.last_sequence() != sequence) {
    throw CorruptionError("snapshot: payload does not parse");
  }
  return snapshot;
}

}  // namespace mp
