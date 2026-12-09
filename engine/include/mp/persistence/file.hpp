#pragma once

// Small POSIX file helpers and the little-endian codec shared by the log and
// snapshot formats.

#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>

#include <cerrno>
#include <cstdint>
#include <cstring>
#include <filesystem>
#include <stdexcept>
#include <string>
#include <string_view>

namespace mp {

class IoError : public std::runtime_error {
  using std::runtime_error::runtime_error;
};

// The stored bytes are not what was written. Never skipped over.
class CorruptionError : public std::runtime_error {
  using std::runtime_error::runtime_error;
};

class File {
 public:
  File() = default;
  File(const std::filesystem::path& path, int flags, mode_t mode = 0600)
      : fd_(::open(path.c_str(), flags | O_CLOEXEC, mode)) {
    if (fd_ < 0) throw IoError("open " + path.string() + ": " + std::strerror(errno));
  }
  ~File() {
    if (fd_ >= 0) ::close(fd_);
  }
  File(const File&) = delete;
  File& operator=(const File&) = delete;
  File(File&& other) noexcept : fd_(other.fd_) { other.fd_ = -1; }
  File& operator=(File&& other) noexcept {
    if (this != &other) {
      if (fd_ >= 0) ::close(fd_);
      fd_ = other.fd_;
      other.fd_ = -1;
    }
    return *this;
  }

  [[nodiscard]] int fd() const { return fd_; }

  [[nodiscard]] std::uint64_t size() const {
    struct stat info{};
    if (::fstat(fd_, &info) != 0) throw IoError(std::string("fstat: ") + std::strerror(errno));
    return static_cast<std::uint64_t>(info.st_size);
  }

  void write_at(std::string_view data, std::uint64_t offset) const {
    while (!data.empty()) {
      const ssize_t n = ::pwrite(fd_, data.data(), data.size(), static_cast<off_t>(offset));
      if (n < 0) {
        if (errno == EINTR) continue;
        throw IoError(std::string("pwrite: ") + std::strerror(errno));
      }
      data.remove_prefix(static_cast<std::size_t>(n));
      offset += static_cast<std::uint64_t>(n);
    }
  }

  // Reads exactly `length` bytes; false if the file ends first.
  [[nodiscard]] bool read_at(std::string& out, std::size_t length, std::uint64_t offset) const {
    out.resize(length);
    std::size_t done = 0;
    while (done < length) {
      const ssize_t n =
          ::pread(fd_, out.data() + done, length - done, static_cast<off_t>(offset + done));
      if (n < 0) {
        if (errno == EINTR) continue;
        throw IoError(std::string("pread: ") + std::strerror(errno));
      }
      if (n == 0) return false;
      done += static_cast<std::size_t>(n);
    }
    return true;
  }

  void sync() const {
    if (::fdatasync(fd_) != 0) throw IoError(std::string("fdatasync: ") + std::strerror(errno));
  }

  void truncate(std::uint64_t length) const {
    if (::ftruncate(fd_, static_cast<off_t>(length)) != 0) {
      throw IoError(std::string("ftruncate: ") + std::strerror(errno));
    }
  }

 private:
  int fd_ = -1;
};

// Makes a newly created or renamed file's directory entry durable.
inline void sync_directory(const std::filesystem::path& directory) {
  const File dir(directory, O_RDONLY | O_DIRECTORY);
  if (::fsync(dir.fd()) != 0) throw IoError(std::string("fsync dir: ") + std::strerror(errno));
}

template <typename T>
void put_le(std::string& out, T value) {
  for (std::size_t i = 0; i < sizeof(T); ++i) {
    out.push_back(static_cast<char>((static_cast<std::uint64_t>(value) >> (8 * i)) & 0xFF));
  }
}

template <typename T>
[[nodiscard]] T get_le(std::string_view in, std::size_t offset) {
  std::uint64_t value = 0;
  for (std::size_t i = 0; i < sizeof(T); ++i) {
    value |= static_cast<std::uint64_t>(static_cast<unsigned char>(in[offset + i])) << (8 * i);
  }
  return static_cast<T>(value);
}

}  // namespace mp
