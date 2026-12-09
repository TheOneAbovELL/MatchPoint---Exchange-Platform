#!/usr/bin/env bash
# Runs both benchmark suites and writes their raw results to docs/benchmarks.
#   bench.sh [engine|load|all]     MP_BENCH_SCALE, MP_BENCH_SECONDS adjust size.
# Stop other work first; numbers from a busy machine are not comparable.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT/infrastructure/scripts/env.sh"
OUT="$ROOT/docs/benchmarks"
mkdir -p "$OUT"
WHAT="${1:-all}"

bash "$ROOT/infrastructure/scripts/build-engine.sh" release >/dev/null
BUILD="$MP_HOME/build/engine-release"

if [[ "$WHAT" == engine || "$WHAT" == all ]]; then
  # The log must be on a real Linux filesystem for fdatasync to mean anything.
  work="$MP_HOME/build/bench-work"
  mkdir -p "$work"
  (cd "$work" && "$BUILD/matchpoint-bench" --scale "${MP_BENCH_SCALE:-1.0}" \
    --seconds "${MP_BENCH_SECONDS:-10}" --out "$work/engine.md" >/dev/null)
  cp "$work/engine.md" "$OUT/engine-results.md"
  rm -rf "$work"
  echo "engine results: docs/benchmarks/engine-results.md"
fi

if [[ "$WHAT" == load || "$WHAT" == all ]]; then
  cd "$ROOT"
  go build -trimpath -o "$MP_HOME/bin/matchpoint-api" ./apps/api/cmd/api
  MP_LOAD=1 MP_LOAD_OUT="$OUT/load-results.md" MP_LOAD_SECONDS="${MP_BENCH_SECONDS:-20}" \
    MP_ENGINE_BIN="$BUILD/matchpoint-engine" MP_API_BIN="$MP_HOME/bin/matchpoint-api" \
    go test -count=1 -timeout 20m ./tests/load/ >/dev/null
  echo "load results: docs/benchmarks/load-results.md"
fi
