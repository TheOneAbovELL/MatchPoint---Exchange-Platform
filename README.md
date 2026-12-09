# MatchPoint

A simulated electronic exchange and order-management platform: a C++20 matching engine with a write-ahead log, a Go API, PostgreSQL read models, live WebSocket updates and a React trading terminal.

**Everything is simulated.** There is no real money, no market connectivity and no financial advice, and nothing here claims regulatory compliance or high-frequency-trading performance.

![Trading terminal](docs/demonstrations/screenshots/dark-trade.png)

## What it does

- Limit and market orders with GTC, IOC, FOK and GTD; cancel; partial fills; price-time priority
- Market orders bounded by 5% price protection; self-trade prevention
- Double-entry ledger with reservations, average-cost P/L and reconciliation
- Write-ahead log with checksums, group commit, snapshots, deterministic recovery, durable idempotency
- Registration, rotating sessions, account isolation, rate limiting, audit log
- Live order book with gap detection and resynchronisation
- Trading terminal, markets, orders, trades, portfolio and an administrator health screen
- Prometheus metrics, a Grafana dashboard and structured JSON logs

## Architecture

```mermaid
flowchart LR
  Browser["React + TypeScript"] -->|REST and WebSocket| API["Go API"]
  API -->|gRPC with shared token| Engine["C++ matching engine<br/>single writer"]
  Engine --> WAL[("write-ahead log<br/>+ snapshots")]
  Engine -. event stream .-> API
  API --> PG[("PostgreSQL<br/>identity + read models")]
  API --> Redis[("Redis<br/>rate limits only")]
  Prom["Prometheus"] -->|scrape| API
  Grafana --> Prom
```

The engine alone decides matches and owns balances. PostgreSQL holds identity data and projections rebuilt from the engine's events.

## Running it on Windows

Prerequisites: WSL 2 with Ubuntu (tested on 26.04) and Node.js 22 on Windows (for the demo and tests).

- **Docker mode**: Docker Engine with Compose inside WSL, usable by your user. Nothing else is needed.
- **Native mode** (no Docker): PostgreSQL server binaries in WSL. The first start downloads a private C++ and Go toolchain into `~/.matchpoint`; it needs no root and installs nothing system wide.

Developing and running the test suites uses the native toolchain.

```powershell
.\matchpoint.ps1 start
```

```powershell
.\matchpoint.ps1 demo
```

```powershell
.\matchpoint.ps1 stop
```

`start` uses Docker Compose if the WSL user can reach Docker, and otherwise runs the same components as native processes. Both modes have been tested; see [test results](docs/testing/TEST_RESULTS.md) and [known limitations](docs/KNOWN_LIMITATIONS.md).

| Address | What |
|---|---|
| http://localhost:3000 | Application |
| http://localhost:8085 | API |
| http://localhost:8085/swagger | API documentation |
| http://localhost:9090 | Prometheus (Docker mode) |
| http://localhost:3001 | Grafana (Docker mode) |

The API uses 8085 because 8080 is commonly taken.

## Accounts

Register in the application. Each new account receives 100,000.00 of simulated cash and 500 units of each of ALPHA, BETA, GAMMA and DELTA.

The first start creates `.env` with random secrets. `ADMIN_EMAIL` and `ADMIN_PASSWORD` there sign in to the System health screen. The demo script creates `maya@demo.matchpoint.test` and `tariq@demo.matchpoint.test` with `DEMO_PASSWORD`.

## Tests and benchmarks

```powershell
.\matchpoint.ps1 test
```

```powershell
.\matchpoint.ps1 bench
```

The end-to-end, demo and Docker suites need the application running; the others start what they need. Results are in [docs/testing/TEST_RESULTS.md](docs/testing/TEST_RESULTS.md).

## Documentation

| Document | Contents |
|---|---|
| [System architecture](docs/SYSTEM_ARCHITECTURE.md) | Components, ownership, request flow, failure behaviour |
| [Engine design](docs/ENGINE_DESIGN.md) | Data structures, complexity, commit protocol |
| [Matching rules](docs/MATCHING_RULES.md) | Order types, priority, lifecycle, rejections |
| [Accounting model](docs/ACCOUNTING_MODEL.md) | Ledger, reservations, settlement, invariants |
| [Event model](docs/EVENT_MODEL.md) | Events and WebSocket messages |
| [Persistence and recovery](docs/PERSISTENCE_AND_RECOVERY.md) | Log and snapshot formats, crash behaviour |
| [API reference](docs/API_REFERENCE.md) | Endpoints, errors, pagination, WebSocket protocol |
| [Database schema](docs/DATABASE_SCHEMA.md) | Tables, constraints, rebuilding projections |
| [Security](docs/SECURITY.md) | Threat model and known risks |
| [Testing strategy](docs/TESTING_STRATEGY.md) | What each suite proves |
| [Performance report](docs/PERFORMANCE_REPORT.md) | Measurements and optimisations |
| [Deployment guide](docs/DEPLOYMENT_GUIDE.md) | Modes, configuration, operations |
| [Engineering decisions](docs/ENGINEERING_DECISIONS.md) | Choices and alternatives |
| [Known limitations](docs/KNOWN_LIMITATIONS.md) | What is missing or unverified |
| [Demonstration guide](docs/DEMONSTRATION_GUIDE.md) | 5, 15 and 25 minute walkthroughs |
| [Delivery report](docs/FINAL_ENGINEERING_DELIVERY_REPORT.md) | Summary and status |

## Layout

```
engine/          C++ engine: include/mp/{domain,orderbook,matching,ledger,persistence,rpc}, src, tests, benchmarks
apps/api/        Go API
apps/web/        React application
proto/           gRPC contract, also the log's event format
gen/             generated Go code
database/        SQL migrations
infrastructure/  scripts, Dockerfiles, Prometheus and Grafana configuration
tests/           harness, integration, resilience, load, end-to-end
docs/
```
