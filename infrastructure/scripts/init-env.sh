#!/usr/bin/env bash
# Creates .env with random local secrets, once. An existing .env is untouched.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ENV_FILE="$ROOT/.env"

if [[ -f "$ENV_FILE" ]]; then
  echo ".env already exists"
  exit 0
fi

secret() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

umask 077
sed -e "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=$(secret)/" \
    -e "s/^ENGINE_TOKEN=.*/ENGINE_TOKEN=$(secret)/" \
    -e "s/^ADMIN_PASSWORD=.*/ADMIN_PASSWORD=$(secret)/" \
    -e "s/^GRAFANA_PASSWORD=.*/GRAFANA_PASSWORD=$(secret)/" \
    -e "s/^DEMO_PASSWORD=.*/DEMO_PASSWORD=demo-$(secret)/" \
    "$ROOT/.env.example" | tr -d '\r' >"$ENV_FILE"
echo "created .env with random secrets"
