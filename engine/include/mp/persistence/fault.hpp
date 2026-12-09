#pragma once

// Crash and I/O fault injection for the recovery tests. Compiled out unless the
// build sets MP_FAULT_INJECTION; release images never include it.

#include <string_view>

#ifdef MP_FAULT_INJECTION
#include <unistd.h>

#include <cstdlib>
#endif

namespace mp::fault {

// True when MP_FAULT_POINT names this point.
[[nodiscard]] inline bool armed([[maybe_unused]] std::string_view point) {
#ifdef MP_FAULT_INJECTION
  const char* configured = std::getenv("MP_FAULT_POINT");
  return configured != nullptr && point == configured;
#else
  return false;
#endif
}

// Dies as abruptly as a power cut would, as far as the process is concerned.
inline void crash_if_armed([[maybe_unused]] std::string_view point) {
#ifdef MP_FAULT_INJECTION
  if (armed(point)) ::_exit(137);
#endif
}

}  // namespace mp::fault
