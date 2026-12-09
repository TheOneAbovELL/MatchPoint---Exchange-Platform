#pragma once

// One JSON object per line on stderr.

#include <chrono>
#include <cstdint>
#include <cstdio>
#include <initializer_list>
#include <mutex>
#include <string>
#include <string_view>
#include <utility>

namespace mp::log {

struct Field {
  std::string_view key;
  std::string value;
  bool quoted = true;

  Field(std::string_view k, std::string v) : key(k), value(std::move(v)) {}
  Field(std::string_view k, const char* v) : key(k), value(v) {}
  Field(std::string_view k, std::uint64_t v) : key(k), value(std::to_string(v)), quoted(false) {}
  Field(std::string_view k, std::int64_t v) : key(k), value(std::to_string(v)), quoted(false) {}
  Field(std::string_view k, int v) : key(k), value(std::to_string(v)), quoted(false) {}
};

inline std::string escape(std::string_view in) {
  std::string out;
  out.reserve(in.size());
  for (const char c : in) {
    if (c == '"' || c == '\\') {
      out += '\\';
      out += c;
    } else if (static_cast<unsigned char>(c) < 0x20) {
      char buffer[8];
      std::snprintf(buffer, sizeof(buffer), "\\u%04x", c);
      out += buffer;
    } else {
      out += c;
    }
  }
  return out;
}

inline void write(std::string_view level, std::string_view message,
                  std::initializer_list<Field> fields = {}) {
  static std::mutex mutex;
  const auto now = std::chrono::duration_cast<std::chrono::milliseconds>(
                       std::chrono::system_clock::now().time_since_epoch())
                       .count();
  std::string line = "{\"ts_ms\":" + std::to_string(now) + ",\"level\":\"" + std::string(level) +
                     "\",\"service\":\"engine\",\"msg\":\"" + escape(message) + "\"";
  for (const Field& field : fields) {
    line += ",\"" + escape(field.key) + "\":";
    line += field.quoted ? "\"" + escape(field.value) + "\"" : field.value;
  }
  line += "}\n";
  const std::lock_guard lock(mutex);
  std::fputs(line.c_str(), stderr);
}

inline void info(std::string_view message, std::initializer_list<Field> fields = {}) {
  write("info", message, fields);
}
inline void warn(std::string_view message, std::initializer_list<Field> fields = {}) {
  write("warn", message, fields);
}
inline void error(std::string_view message, std::initializer_list<Field> fields = {}) {
  write("error", message, fields);
}

}  // namespace mp::log
