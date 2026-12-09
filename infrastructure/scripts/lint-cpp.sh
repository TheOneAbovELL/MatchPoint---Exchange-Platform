#!/usr/bin/env bash
# C++ formatting and static analysis. `lint-cpp.sh --fix` reformats in place.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT/infrastructure/scripts/env.sh"
cd "$ROOT/engine"
mapfile -t files < <(find include src tests tools benchmarks -name '*.cpp' -o -name '*.hpp' | sort)

if [[ "${1:-}" == "--fix" ]]; then
  clang-format -i "${files[@]}"
  echo "formatted ${#files[@]} files"
  exit 0
fi

echo "== clang-format (${#files[@]} files)"
clang-format --dry-run -Werror "${files[@]}"

echo "== cppcheck"
cppcheck --quiet --error-exitcode=1 --std=c++20 --language=c++ \
  --enable=warning,performance,portability --inline-suppr \
  --suppress=missingIncludeSystem --suppress=missingInclude \
  -I include src include
echo "no findings"
