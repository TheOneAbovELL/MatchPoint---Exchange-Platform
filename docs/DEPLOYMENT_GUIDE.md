# Deployment guide

Two modes run the same code, and both have been tested on Windows 11 with Ubuntu 26.04 under WSL 2.

`matchpoint.ps1` follows whichever stack is already running. When nothing is running, `start` chooses Docker if your WSL user can reach it. Force a mode with `-Mode docker` or `-Mode native`; the two use the same ports, and starting Docker stops the native stack.

WSL stops a distribution soon after its last Windows session ends, taking Docker with it. `start` therefore leaves one hidden WSL session running until `stop`. After a reboot, or any restart of WSL (`wsl --shutdown`, a Windows or WSL update), run `start` again: the containers do not come back by themselves. Data is kept; the engine recovers from its log.

## Native mode (WSL)

Requirements: WSL 2 Ubuntu 26.04 with `g++`, `curl`, `python3` and PostgreSQL server binaries (`/usr/lib/postgresql/*/bin`); Node.js 22 on Windows to build the web app.

```powershell
.\matchpoint.ps1 start -Mode native
```

The first run downloads Go from go.dev and Ubuntu packages (gRPC, protobuf, CMake, GoogleTest, Redis) into `~/.matchpoint` without root. Data is in `~/.matchpoint/run`; logs in `~/.matchpoint/run/logs`.

| Command | Effect |
|---|---|
| `.\matchpoint.ps1 status` | what is running and whether it is ready |
| `.\matchpoint.ps1 logs engine` | recent log lines (`api`, `web`, `postgres`, `redis`) |
| `.\matchpoint.ps1 restart-engine` | restart only the engine |
| `.\matchpoint.ps1 stop` | stop; data is kept |
| `.\matchpoint.ps1 reset -Yes` | **delete all data** |

Native mode does not start Prometheus or Grafana; metrics are at `http://127.0.0.1:9100/metrics` inside WSL.

After changing code, rebuild with `bash infrastructure/scripts/native.sh build` inside WSL (and `npm run build` in `apps/web`).

## Docker Compose mode

Needs a Docker daemon your WSL user may use. Adding a user to the `docker` group gives that user root-equivalent control of the WSL machine; decide accordingly.

```powershell
wsl -d Ubuntu -u root usermod -aG docker <your-wsl-user>
```

```powershell
.\matchpoint.ps1 start -Mode docker
```

The first start builds three images and pulls the rest (allow about 3 GB of disk).

| Service | Image | Published on 127.0.0.1 |
|---|---|---|
| web | nginx (unprivileged) | 3000 |
| api | distroless | 8085 |
| engine | Ubuntu 26.04 | none |
| postgres | postgres:17-alpine | none |
| redis | redis:8-alpine | none |
| prometheus | prom/prometheus:v3.5.0 | 9090 |
| grafana | grafana/grafana:12.1.0 | 3001 |

Volumes `pgdata`, `enginedata`, `promdata` and `grafanadata` survive `stop`. Every service has a health check. Check a running deployment (this restarts the stack once):

```powershell
python infrastructure/scripts/check-docker.py
```

![Grafana dashboard](demonstrations/screenshots/grafana-dashboard.png)

## Configuration

`.env` is created from `.env.example` with random secrets on first start.

| API variable | Default |
|---|---|
| `API_ADDR`, `API_METRICS_ADDR` | `:8085`, `:9100` |
| `DATABASE_URL`, `ENGINE_TOKEN` | required |
| `ENGINE_ADDR`, `ENGINE_TIMEOUT` | `127.0.0.1:50051`, `3s` |
| `REDIS_URL` | empty: limit in memory |
| `ACCESS_TOKEN_TTL`, `REFRESH_TOKEN_TTL` | `15m`, `168h` |
| `COOKIE_SECURE`, `ALLOWED_ORIGINS`, `TRUSTED_PROXIES` | `false`, none, none |
| `ADMIN_EMAIL`, `ADMIN_PASSWORD` | create the first administrator |
| `RATE_LIMIT_AUTH_PER_MINUTE`, `..._ORDERS_...`, `..._API_...` | 30, 600, 3000 |

| Engine variable | Default |
|---|---|
| `MP_ENGINE_ADDR`, `MP_ENGINE_DATA_DIR` | `0.0.0.0:50051`, `./data/engine` |
| `MP_ENGINE_TOKEN` | required (`MP_ENGINE_INSECURE=1` for tests only) |
| `MP_ENGINE_DURABILITY` | `sync` |
| `MP_ENGINE_SNAPSHOT_EVERY` | 10000 |
| `MP_ENGINE_COMMIT_GROUP` | 128 (1 disables group commit) |
| `MP_ENGINE_LOG_COMMANDS` | 1 |

## Health

| Check | Meaning |
|---|---|
| `matchpoint-engine --healthcheck` | engine answers and recovery succeeded |
| `GET /healthz` | API process alive |
| `GET /readyz` | database reachable and engine ready |

## Backup

Back up the engine data directory (stop the engine, or copy `wal.log`, which is append-only) and the PostgreSQL identity tables. Projections can be rebuilt.
