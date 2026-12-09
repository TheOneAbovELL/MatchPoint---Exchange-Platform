#!/usr/bin/env bash
# WSL stops a distribution, and the Docker daemon and containers with it, soon
# after the last Windows-side session ends. While the containers should stay up,
# one hidden session runs this.
#
#   keepalive.sh run     stay in the foreground until `stop`
#   keepalive.sh stop
set -euo pipefail
marker="${MP_HOME:-$HOME/.matchpoint}/keepalive.pid"
mkdir -p "$(dirname "$marker")"

case "${1:-}" in
  run)
    # One holder is enough.
    if [[ -f "$marker" ]] && kill -0 "$(cat "$marker")" 2>/dev/null; then exit 0; fi
    echo $$ >"$marker"
    while [[ -f "$marker" && "$(cat "$marker")" == "$$" ]]; do sleep 2; done
    ;;
  stop) rm -f "$marker" ;;
  *) echo "usage: keepalive.sh run|stop" >&2; exit 2 ;;
esac
