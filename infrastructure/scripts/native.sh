#!/usr/bin/env bash
# Runs the whole stack as plain Linux processes (inside WSL on Windows), for
# machines where Docker is not available. Data lives in $MP_HOME/run.
#
#   native.sh build            compile engine, API and web proxy
#   native.sh up               start everything in the background
#   native.sh run              up, then stay in the foreground (keeps WSL alive)
#   native.sh down             stop everything, keeping data
#   native.sh status
#   native.sh is-running       exit 0 if any native service is up
#   native.sh restart <name>   engine | api | web | postgres | redis
#   native.sh stop-one <name>  / start-one <name>
#   native.sh logs <name>
#   native.sh walctl dump|verify  inspect the engine log
#   native.sh reset --yes      stop and DELETE all native data
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$ROOT/infrastructure/scripts/env.sh"

RUN="${MP_RUN:-$MP_HOME/run}"
LOGS="$RUN/logs"
PIDS="$RUN/pids"
BIN="$MP_HOME/bin"
PGBIN="$(ls -d /usr/lib/postgresql/*/bin 2>/dev/null | sort -V | tail -1 || true)"

PG_PORT="${PG_PORT:-55432}"
REDIS_PORT="${REDIS_PORT:-56379}"
ENGINE_PORT="${ENGINE_PORT:-50051}"
API_PORT="${API_PORT:-8085}"
WEB_PORT="${WEB_PORT:-3000}"
METRICS_PORT="${METRICS_PORT:-9100}"

"$ROOT/infrastructure/scripts/init-env.sh" >/dev/null
set -a
source "$ROOT/.env"
set +a
mkdir -p "$LOGS" "$PIDS" "$RUN/engine" "$RUN/redis"

alive() { [[ -f "$PIDS/$1.pid" ]] && kill -0 "$(cat "$PIDS/$1.pid")" 2>/dev/null; }

spawn() { # name command...
  local name="$1"
  shift
  alive "$name" && return 0
  setsid nohup "$@" >>"$LOGS/$name.log" 2>&1 </dev/null &
  echo $! >"$PIDS/$name.pid"
}

wait_for() { # description command...
  local what="$1"
  shift
  for _ in $(seq 1 150); do
    "$@" >/dev/null 2>&1 && return 0
    sleep 0.2
  done
  echo "timed out waiting for $what" >&2
  return 1
}

port_open() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }

start_postgres() {
  [[ -n "$PGBIN" ]] || { echo "PostgreSQL server binaries not found in /usr/lib/postgresql" >&2; exit 1; }
  if [[ ! -f "$RUN/pg/PG_VERSION" ]]; then
    printf '%s' "$POSTGRES_PASSWORD" >"$RUN/pg.password"
    "$PGBIN/initdb" -D "$RUN/pg" -U matchpoint --auth=scram-sha-256 --pwfile="$RUN/pg.password" -E UTF8 >"$LOGS/initdb.log"
    rm "$RUN/pg.password"
  fi
  if ! "$PGBIN/pg_ctl" -D "$RUN/pg" status >/dev/null 2>&1; then
    "$PGBIN/pg_ctl" -D "$RUN/pg" -l "$LOGS/postgres.log" -w \
      -o "-p $PG_PORT -c listen_addresses=127.0.0.1 -c unix_socket_directories=$RUN" start >/dev/null
  fi
  export PGPASSWORD="$POSTGRES_PASSWORD"
  psql -h 127.0.0.1 -p "$PG_PORT" -U matchpoint -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname='matchpoint'" | grep -q 1 ||
    createdb -h 127.0.0.1 -p "$PG_PORT" -U matchpoint matchpoint
}

stop_postgres() {
  [[ -f "$RUN/pg/PG_VERSION" ]] && "$PGBIN/pg_ctl" -D "$RUN/pg" -m fast -w stop >/dev/null 2>&1 || true
}

start_redis() {
  spawn redis redis-server --port "$REDIS_PORT" --bind 127.0.0.1 --dir "$RUN/redis" --save '' --appendonly no
  wait_for redis port_open "$REDIS_PORT"
}

start_engine() {
  spawn engine env MP_ENGINE_ADDR="127.0.0.1:$ENGINE_PORT" MP_ENGINE_DATA_DIR="$RUN/engine" \
    MP_ENGINE_TOKEN="$ENGINE_TOKEN" "$BIN/matchpoint-engine"
  wait_for engine env MP_ENGINE_ADDR="127.0.0.1:$ENGINE_PORT" MP_ENGINE_TOKEN="$ENGINE_TOKEN" "$BIN/matchpoint-engine" --healthcheck
}

start_api() {
  spawn api env \
    API_ADDR="127.0.0.1:$API_PORT" API_METRICS_ADDR="127.0.0.1:$METRICS_PORT" \
    DATABASE_URL="postgres://matchpoint:$POSTGRES_PASSWORD@127.0.0.1:$PG_PORT/matchpoint?sslmode=disable" \
    REDIS_URL="redis://127.0.0.1:$REDIS_PORT/0" ENGINE_ADDR="127.0.0.1:$ENGINE_PORT" ENGINE_TOKEN="$ENGINE_TOKEN" \
    ADMIN_EMAIL="$ADMIN_EMAIL" ADMIN_PASSWORD="$ADMIN_PASSWORD" TRUSTED_PROXIES=127.0.0.1 \
    ALLOWED_ORIGINS="localhost:$WEB_PORT,127.0.0.1:$WEB_PORT" \
    "$BIN/matchpoint-api"
  wait_for api curl -fsS "http://127.0.0.1:$API_PORT/readyz"
}

start_web() {
  spawn web "$BIN/matchpoint-devweb" -dir "$ROOT/apps/web/dist" -listen "127.0.0.1:$WEB_PORT" -api "http://127.0.0.1:$API_PORT"
  wait_for web port_open "$WEB_PORT"
}

stop_one() {
  local name="$1"
  if [[ "$name" == postgres ]]; then
    stop_postgres
    return
  fi
  alive "$name" || { rm -f "$PIDS/$name.pid"; return 0; }
  local pid
  pid="$(cat "$PIDS/$name.pid")"
  kill -TERM "$pid" 2>/dev/null || true
  for _ in $(seq 1 100); do
    kill -0 "$pid" 2>/dev/null || break
    sleep 0.1
  done
  kill -KILL "$pid" 2>/dev/null || true
  rm -f "$PIDS/$name.pid"
}

build() {
  "$ROOT/infrastructure/scripts/build-engine.sh" release
  cp "$MP_HOME/build/engine-release/matchpoint-engine" "$MP_HOME/build/engine-release/matchpoint-walctl" "$BIN/"
  (cd "$ROOT" && go build -trimpath -o "$BIN/matchpoint-api" ./apps/api/cmd/api && go build -trimpath -o "$BIN/matchpoint-devweb" ./apps/api/cmd/devweb)
}

up() {
  [[ -x "$BIN/matchpoint-engine" && -x "$BIN/matchpoint-api" ]] || build
  [[ -f "$ROOT/apps/web/dist/index.html" ]] || { echo "web app not built: run 'npm ci && npm run build' in apps/web" >&2; exit 1; }
  start_postgres
  start_redis
  start_engine
  start_api
  start_web
  cat <<EOF
MatchPoint is running (native mode).
  Application        http://localhost:$WEB_PORT
  API                http://localhost:$API_PORT
  API documentation  http://localhost:$API_PORT/swagger
  Metrics            http://127.0.0.1:$METRICS_PORT/metrics
  Administrator      $ADMIN_EMAIL (password in .env)
EOF
}

down() {
  rm -f "$PIDS/supervisor.pid"
  for name in web api engine redis; do stop_one "$name"; done
  stop_postgres
}

status() {
  for name in redis engine api web; do
    alive "$name" && echo "$name: running (pid $(cat "$PIDS/$name.pid"))" || echo "$name: stopped"
  done
  [[ -f "$RUN/pg/PG_VERSION" ]] && "$PGBIN/pg_ctl" -D "$RUN/pg" status >/dev/null 2>&1 && echo "postgres: running" || echo "postgres: stopped"
  curl -fsS "http://127.0.0.1:$API_PORT/readyz" 2>/dev/null || echo "api not ready"
}

case "${1:-}" in
  build) build ;;
  up) up ;;
  run)
    up
    echo $$ >"$PIDS/supervisor.pid"
    # Stay alive until `down` removes the marker, so WSL keeps the services.
    while [[ -f "$PIDS/supervisor.pid" ]]; do sleep 2; done
    ;;
  down) down; echo "stopped (data kept in $RUN)" ;;
  status) status ;;
  is-running)
    for name in supervisor engine api; do alive "$name" && exit 0; done
    exit 1
    ;;
  restart) stop_one "$2"; "start_$2" ;;
  stop-one) stop_one "$2" ;;
  start-one) "start_$2" ;;
  logs) tail -n "${3:-100}" "$LOGS/$2.log" ;;
  walctl) "$BIN/matchpoint-walctl" "${2:?dump or verify}" "$RUN/engine" "${3:-10}" ;;
  reset)
    [[ "${2:-}" == "--yes" ]] || { echo "This deletes every account, order and the engine log in $RUN. Re-run with: reset --yes" >&2; exit 1; }
    down
    rm -rf "$RUN"
    echo "native data deleted"
    ;;
  *) sed -n '2,17p' "${BASH_SOURCE[0]}"; exit 2 ;;
esac
