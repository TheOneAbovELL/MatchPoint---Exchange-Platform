#!/usr/bin/env bash
# Builds the engine. Usage: build-engine.sh [release|test|sanitize|tsan] [extra cmake args]
#   release   optimised, no fault injection (what ships)
#   test      optimised, with crash points, for the recovery and resilience tests
#   sanitize  AddressSanitizer + UBSan with crash points
#   tsan      ThreadSanitizer with crash points (concurrency tests)
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT/infrastructure/scripts/env.sh"

FLAVOUR="${1:-release}"
shift || true
case "$FLAVOUR" in
  release)  ARGS=(-DCMAKE_BUILD_TYPE=Release) ;;
  test)     ARGS=(-DCMAKE_BUILD_TYPE=Release -DMP_FAULT_INJECTION=ON) ;;
  sanitize) ARGS=(-DCMAKE_BUILD_TYPE=Debug -DMP_SANITIZE=ON -DMP_FAULT_INJECTION=ON) ;;
  tsan)     ARGS=(-DCMAKE_BUILD_TYPE=RelWithDebInfo -DMP_TSAN=ON -DMP_FAULT_INJECTION=ON) ;;
  *) echo "unknown flavour: $FLAVOUR" >&2; exit 2 ;;
esac

BUILD="$MP_HOME/build/engine-$FLAVOUR"
cmake -S "$ROOT/engine" -B "$BUILD" -G Ninja "${ARGS[@]}" "$@" >"$MP_HOME/build/configure-$FLAVOUR.log" 2>&1 \
  || { cat "$MP_HOME/build/configure-$FLAVOUR.log"; exit 1; }
cmake --build "$BUILD" -j "${JOBS:-6}"
echo "built: $BUILD"
