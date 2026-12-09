#include "mp/persistence/wal.hpp"

#include <algorithm>
#include <string_view>

#include "mp/persistence/crc32c.hpp"
#include "mp/persistence/fault.hpp"

namespace mp {
namespace {

constexpr std::string_view kFileMagic = "MPWAL001";
constexpr std::uint32_t kRecordMagic = 0x3152504D;  // "MPR1"
constexpr std::uint16_t kRecordBatch = 1;

bool all_zero(std::string_view data) {
  return std::all_of(data.begin(), data.end(), [](char c) { return c == 0; });
}

struct Header {
  std::uint64_t first_sequence;
  std::uint32_t event_count;
  std::uint32_t payload_length;
  std::uint32_t payload_crc;
};

Header parse_header(std::string_view raw, std::uint64_t offset) {
  const std::string at = " at offset " + std::to_string(offset);
  if (crc32c(raw.substr(0, 28)) != get_le<std::uint32_t>(raw, 28)) {
    throw CorruptionError("wal: header checksum mismatch" + at);
  }
  if (get_le<std::uint32_t>(raw, 0) != kRecordMagic) {
    throw CorruptionError("wal: bad record magic" + at);
  }
  if (get_le<std::uint16_t>(raw, 4) != Wal::kFormatVersion ||
      get_le<std::uint16_t>(raw, 6) != kRecordBatch) {
    throw CorruptionError("wal: unsupported record version or type" + at);
  }
  Header header{get_le<std::uint64_t>(raw, 8), get_le<std::uint32_t>(raw, 16),
                get_le<std::uint32_t>(raw, 20), get_le<std::uint32_t>(raw, 24)};
  if (header.payload_length > Wal::kMaxPayload || header.event_count == 0) {
    throw CorruptionError("wal: impossible record dimensions" + at);
  }
  return header;
}

}  // namespace

Wal::Wal(std::filesystem::path path, Durability durability)
    : path_(std::move(path)), durability_(durability), file_(path_, O_RDWR | O_CREAT) {
  const std::uint64_t size = file_.size();
  if (size < kFileHeaderSize) {
    // New file, or a crash while creating it: no record can exist yet.
    std::string header(kFileMagic);
    put_le<std::uint32_t>(header, kFormatVersion);
    put_le<std::uint32_t>(header, 0);
    file_.truncate(0);
    file_.write_at(header, 0);
    file_.sync();
    sync_directory(path_.parent_path());
    return;
  }
  std::string header;
  if (!file_.read_at(header, kFileHeaderSize, 0) || header.substr(0, 8) != kFileMagic) {
    throw CorruptionError("wal: not a MatchPoint log: " + path_.string());
  }
  if (get_le<std::uint32_t>(header, 8) != kFormatVersion) {
    throw CorruptionError("wal: unsupported file format version");
  }
}

WalScan Wal::scan(const std::function<void(const WalRecord&)>& visit) {
  const std::uint64_t size = file_.size();
  WalScan result;
  std::uint64_t offset = kFileHeaderSize;
  std::uint64_t expected_sequence = 1;
  std::string raw;

  while (offset < size) {
    const std::uint64_t remaining = size - offset;
    if (remaining < kRecordHeaderSize) break;  // torn header
    if (!file_.read_at(raw, kRecordHeaderSize, offset)) throw IoError("wal: short read");
    if (all_zero(raw)) {
      // Preallocated but never written space is a tail only if it is all zero.
      std::string rest;
      if (!file_.read_at(rest, remaining, offset)) throw IoError("wal: short read");
      if (all_zero(rest)) break;
      throw CorruptionError("wal: zeroed record inside the log at offset " +
                            std::to_string(offset));
    }
    const Header header = parse_header(raw, offset);
    if (remaining - kRecordHeaderSize < header.payload_length) break;  // torn payload

    WalRecord record{offset, header.first_sequence, header.event_count, {}};
    if (!file_.read_at(record.payload, header.payload_length, offset + kRecordHeaderSize)) {
      throw IoError("wal: short read");
    }
    if (crc32c(record.payload) != header.payload_crc) {
      throw CorruptionError("wal: payload checksum mismatch at offset " + std::to_string(offset) +
                            " (sequence " + std::to_string(header.first_sequence) + ")");
    }
    if (header.first_sequence != expected_sequence) {
      throw CorruptionError("wal: expected sequence " + std::to_string(expected_sequence) +
                            " but found " + std::to_string(header.first_sequence));
    }
    expected_sequence += header.event_count;
    visit(record);
    offset += kRecordHeaderSize + header.payload_length;
    ++result.records;
  }

  end_ = offset;
  synced_end_ = offset;
  result.end_offset = offset;
  result.truncated_bytes = size - offset;
  result.last_sequence = expected_sequence - 1;
  return result;
}

void Wal::discard_tail() {
  if (file_.size() > end_) {
    file_.truncate(end_);
    file_.sync();
  }
}

std::uint64_t Wal::write(std::uint64_t first_sequence, std::uint32_t event_count,
                         const std::string& payload) {
  if (payload.size() > kMaxPayload) throw IoError("wal: batch too large");
  std::string record;
  record.reserve(kRecordHeaderSize + payload.size());
  put_le<std::uint32_t>(record, kRecordMagic);
  put_le<std::uint16_t>(record, static_cast<std::uint16_t>(kFormatVersion));
  put_le<std::uint16_t>(record, kRecordBatch);
  put_le<std::uint64_t>(record, first_sequence);
  put_le<std::uint32_t>(record, event_count);
  put_le<std::uint32_t>(record, static_cast<std::uint32_t>(payload.size()));
  put_le<std::uint32_t>(record, crc32c(payload));
  put_le<std::uint32_t>(record, crc32c(record));
  record += payload;

  const std::uint64_t offset = end_;
  fault::crash_if_armed("before_wal_append");
  if (fault::armed("mid_wal_append")) {
    file_.write_at(std::string_view(record).substr(0, record.size() / 2), offset);
    file_.sync();
    fault::crash_if_armed("mid_wal_append");
  }
  try {
    file_.write_at(record, offset);
  } catch (const IoError&) {
    discard_unsynced();
    throw;
  }
  end_ = offset + record.size();
  return offset;
}

void Wal::sync() {
  try {
    if (fault::armed("wal_sync_error")) throw IoError("wal: injected sync failure");
    if (durability_ == Durability::kSync) file_.sync();
  } catch (const IoError&) {
    discard_unsynced();
    throw;
  }
  synced_end_ = end_;
}

// Do not leave unacknowledged records behind, if the device still lets us.
void Wal::discard_unsynced() noexcept {
  if (::ftruncate(file_.fd(), static_cast<off_t>(synced_end_)) == 0) (void)::fdatasync(file_.fd());
  end_ = synced_end_;
}

std::uint64_t Wal::append(std::uint64_t first_sequence, std::uint32_t event_count,
                          const std::string& payload) {
  const std::uint64_t offset = write(first_sequence, event_count, payload);
  sync();
  return offset;
}

WalRecord Wal::read(std::uint64_t offset) const {
  std::string raw;
  if (!file_.read_at(raw, kRecordHeaderSize, offset)) throw IoError("wal: short read");
  const Header header = parse_header(raw, offset);
  WalRecord record{offset, header.first_sequence, header.event_count, {}};
  if (!file_.read_at(record.payload, header.payload_length, offset + kRecordHeaderSize)) {
    throw IoError("wal: short read");
  }
  if (crc32c(record.payload) != header.payload_crc) {
    throw CorruptionError("wal: payload checksum mismatch at offset " + std::to_string(offset));
  }
  return record;
}

}  // namespace mp
