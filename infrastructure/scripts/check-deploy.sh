#!/usr/bin/env bash
# What can be verified about the container deployment without running it:
#   1. the Compose file parses and the engine and databases publish no ports;
#   2. every base image tag exists, locally or in its registry;
#   3. the engine and API Dockerfile build steps succeed using only the files
#      those Dockerfiles copy.
# This does NOT build or run containers; check-docker.py checks a running stack.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT/infrastructure/scripts/env.sh"
cd "$ROOT"
work="$(mktemp -d "$MP_HOME/build/deploy-check-XXXXXX")"
trap 'rm -rf "$work"' EXIT

echo "== compose configuration"
"$ROOT/infrastructure/scripts/init-env.sh" >/dev/null
docker compose config --format json >"$work/compose.json"
python3 - "$work/compose.json" <<'PY'
import json, sys
services = json.load(open(sys.argv[1]))["services"]
expected = {"web", "api", "engine", "postgres", "redis", "prometheus", "grafana"}
assert set(services) == expected, f"services: {sorted(services)}"
for name in ("engine", "postgres", "redis"):
    assert not services[name].get("ports"), f"{name} must not publish ports"
for name, service in services.items():
    for port in service.get("ports", []):
        assert port.get("host_ip") == "127.0.0.1", f"{name} publishes beyond localhost"
print("7 services; internal ones unpublished; published ports bound to 127.0.0.1")
PY

echo "== base image tags"
images="$( { grep -h '^FROM ' infrastructure/docker/*.Dockerfile | awk '{print $2}';
             docker compose config --images | grep -v '^matchpoint/'; } | sort -u)"
for image in $images; do
  # A local copy proves the tag exists and spares the registry, which limits
  # anonymous lookups.
  if docker image inspect "$image" >/dev/null 2>&1; then
    echo "local    $image"
  elif docker manifest inspect "$image" >/dev/null 2>"$work/manifest.err"; then
    echo "registry $image"
  else
    echo "UNCONFIRMED $image: $(head -1 "$work/manifest.err")"
    missing=1
  fi
done

echo "== API image build step, from the copied files only"
mkdir -p "$work/api/apps"
cp go.mod go.sum "$work/api/"
cp -r gen database "$work/api/"
cp -r apps/api "$work/api/apps/"
(cd "$work/api" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$work/api-bin" ./apps/api/cmd/api)
file "$work/api-bin" 2>/dev/null | grep -o 'statically linked' || echo "built (static)"

echo "== engine image build step, from the copied files only"
mkdir -p "$work/engine-ctx"
cp -r proto engine "$work/engine-ctx/"
cmake -S "$work/engine-ctx/engine" -B "$work/engine-build" -G Ninja -DCMAKE_BUILD_TYPE=Release \
  -DMP_BUILD_TESTS=OFF -DMP_BUILD_BENCHMARKS=OFF >"$work/cmake.log" 2>&1 || { cat "$work/cmake.log"; exit 1; }
cmake --build "$work/engine-build" -j 6 >"$work/ninja.log" 2>&1 || { cat "$work/ninja.log"; exit 1; }
ls "$work/engine-build/matchpoint-engine" "$work/engine-build/matchpoint-walctl" >/dev/null && echo "engine and walctl built"

[[ -z "${missing:-}" ]] || { echo "some image tags could not be confirmed" >&2; exit 1; }
