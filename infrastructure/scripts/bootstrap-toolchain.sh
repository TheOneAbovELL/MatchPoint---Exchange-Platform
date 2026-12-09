#!/usr/bin/env bash
# Installs the native build toolchain into $MP_HOME (default ~/.matchpoint).
# No root needed and nothing is installed system wide: Ubuntu packages are
# downloaded with `apt-get download` and unpacked into a private sysroot.
set -euo pipefail

MP_HOME="${MP_HOME:-$HOME/.matchpoint}"
SYSROOT="$MP_HOME/sysroot"
DEBS="$MP_HOME/debs"
GO_VERSION="${GO_VERSION:-}"
mkdir -p "$SYSROOT" "$DEBS" "$MP_HOME/build" "$MP_HOME/bin"

PACKAGES=(
  cmake ninja-build pkg-config
  libgrpc++-dev libprotobuf-dev protobuf-compiler protobuf-compiler-grpc
  libgtest-dev libgmock-dev
  redis-server redis-tools
  clang-format cppcheck valgrind
)

# The system package lists can be stale and refreshing them needs root, so keep
# a private copy of the lists under $MP_HOME.
mkdir -p "$MP_HOME/apt/lists/partial" "$MP_HOME/apt/cache/archives/partial"
APT=(apt-get -o "Dir::State::Lists=$MP_HOME/apt/lists" -o "Dir::Cache=$MP_HOME/apt/cache")
echo "== refreshing private package lists"
"${APT[@]}" update >/dev/null

echo "== resolving package closure"
mapfile -t CLOSURE < <("${APT[@]}" install --simulate --no-install-recommends "${PACKAGES[@]}" \
  | awk '/^Inst /{print $2}')
echo "   ${#CLOSURE[@]} packages to unpack"

if ((${#CLOSURE[@]})); then
  (cd "$DEBS" && "${APT[@]}" download "${CLOSURE[@]}" >/dev/null)
  for deb in "$DEBS"/*.deb; do dpkg-deb -x "$deb" "$SYSROOT"; done
fi

# -dev packages link to runtime libraries that may already be installed system
# wide; point those dangling links at the system copy.
while IFS= read -r link; do
  target="$(readlink "$link")"
  name="$(basename "$target")"
  for dir in /usr/lib/x86_64-linux-gnu /lib/x86_64-linux-gnu; do
    if [[ -e "$dir/$name" ]]; then ln -sfn "$dir/$name" "$link"; break; fi
  done
done < <(find "$SYSROOT" -xtype l)

if [[ ! -x "$MP_HOME/go/bin/go" ]]; then
  [[ -n "$GO_VERSION" ]] || GO_VERSION="$(curl -fsSL 'https://go.dev/VERSION?m=text' | head -1)"
  echo "== downloading $GO_VERSION from go.dev"
  curl -fsSL "https://go.dev/dl/${GO_VERSION}.linux-amd64.tar.gz" -o "$MP_HOME/go.tar.gz"
  tar -xzf "$MP_HOME/go.tar.gz" -C "$MP_HOME"
  rm "$MP_HOME/go.tar.gz"
fi

# cppcheck finds its data next to its own executable, not under the sysroot.
if [[ -x "$SYSROOT/usr/bin/cppcheck" ]]; then
  cp "$SYSROOT/usr/bin/cppcheck" "$MP_HOME/bin/"
  data="$(dirname "$(find "$SYSROOT/usr" -name std.cfg -path '*cfg*' | head -1)")"
  ln -sfn "$data" "$MP_HOME/bin/cfg"
  ln -sfn "$(dirname "$data")/platforms" "$MP_HOME/bin/platforms"
fi

rm -rf "$DEBS"
echo "== done"
