# Final engineering delivery report

MatchPoint 1.0.0, 9 December 2026.

## Status: COMPLETED WITH DOCUMENTED LIMITATIONS

The application is implemented, runs in Docker Compose and natively under WSL, and passes every suite that was run. It is not marked fully verified because some things were not or could not be checked (see [Known limitations](#known-limitations)).

## Executive summary

MatchPoint is a simulated exchange. A C++20 engine is the single authority for matching and balances, writes every change to a checksummed log before acknowledging it, and recovers from that log. A Go API handles identity, REST and WebSockets and keeps PostgreSQL read models. A React application provides the trading screens. No real money or market is involved.

## Implemented features

| Area | Delivered |
|---|---|
| Orders | limit and market; GTC, IOC, FOK, GTD; cancel; partial fills; price-time priority; 5% market protection; self-trade prevention |
| Accounting | double-entry postings, reservations, average-cost P/L, simulated deposits, reconciliation in engine and database |
| Durability | write-ahead log with group commit, snapshots, deterministic recovery, durable idempotency, fail-closed on corruption |
| API | all endpoints in the specification, plus deposits and administrator reconcile, snapshot and halt |
| Security | Argon2id, rotating sessions with reuse detection, ownership checks, rate limits, audit log |
| Real time | authenticated WebSocket, snapshots and sequenced deltas, gap recovery, backpressure |
| Web | sign-in, terminal, markets, orders, trades, portfolio, system health; dark and light; phone to desktop |
| Operations | Docker Compose with seven services and health checks, Prometheus, Grafana, JSON logs, one start script |

## Architecture and stack

```mermaid
flowchart LR
  Web["React, TypeScript, Vite, Tailwind"] --> API["Go: REST, WebSocket, projector"]
  API -->|gRPC| Engine["C++20 engine"]
  Engine --> Log[("log + snapshots")]
  API --> PG[("PostgreSQL")]
  API --> Redis[("Redis")]
  Prometheus --> API
  Grafana --> Prometheus
```

C++20, CMake, GoogleTest, gRPC and protobuf; Go 1.27; PostgreSQL; Redis; React 19, TypeScript, Vite, Tailwind CSS, lightweight-charts; Vitest and Playwright; Docker Compose, Prometheus, Grafana. Detail: [system architecture](SYSTEM_ARCHITECTURE.md), [decisions](ENGINEERING_DECISIONS.md).

## Project structure

```
engine/          C++ engine, tests, benchmarks, walctl
apps/api/        Go API
apps/web/        React application
proto/, gen/     contract and generated Go
database/        migrations
infrastructure/  scripts, Dockerfiles, Prometheus, Grafana
tests/           harness, integration, resilience, load, end-to-end
docs/
```

## Design summaries

**Matching engine** ([design](ENGINE_DESIGN.md), [rules](MATCHING_RULES.md)). Price levels in ordered maps with FIFO lists; each resting order keeps its position, so cancelling never scans a queue. A command is planned from a read-only state into events, written, applied and synced before anyone can see it. Concurrent commands share one sync.

**Accounting** ([model](ACCOUNTING_MODEL.md)). Balances change only through postings that sum to zero per asset. Buys reserve their worst-case cost, sells reserve units.

**Persistence and recovery** ([detail](PERSISTENCE_AND_RECOVERY.md)). One checksummed record per command. Recovery verifies the whole log, loads the newest intact snapshot, replays, checks invariants and only then serves. An incomplete tail is discarded; any other damage stops the engine without modifying the file.

**API** ([reference](API_REFERENCE.md)). Versioned REST with an OpenAPI document generated from the route table. Live reads come from the engine; history reads are labelled as projections.

**Web**. Executions are shown only from engine responses. An unanswered order is shown as unknown, with a retry that cannot duplicate it.

**Security** ([threat model](SECURITY.md)). Cross-account access, unauthorised subscription, duplicate requests, direct engine calls and unauthorised administration are tested.

## Quality gates

| Gate | Result | Evidence |
|---|---|---|
| A Matching correctness | met | engine tests, differential randomised testing |
| B Financial correctness | met | invariants after every command in tests; reconciliation in system tests |
| C Persistence correctness | met for process crashes | crash points, corruption, replay equality; power loss not simulated |
| D Backend correctness | met | go-unit, integration, resilience |
| E Frontend correctness | met in Chrome and Edge | web-unit, end-to-end |
| F Integration | met | two-user flow with engine restart, in both modes |
| G Quality | met | builds, formatting, static analysis, sanitisers, dependency scan |
| H Deployment | met | docker-runtime: fresh volumes, health, persistence, monitoring, demo |

## Test results

Counts are from [TEST_RESULTS.md](testing/TEST_RESULTS.md); nothing failed or was skipped in the recorded runs.

| Suite | Passed |
|---|---:|
| Engine tests | 71 |
| Engine tests under ASan and UBSan | 71 |
| Engine subset under ThreadSanitizer | 54 |
| Extended randomised run (160,000 commands) | 1 |
| Go unit | 19 |
| Integration | 15 |
| Resilience | 13 |
| Web unit and component | 36 |
| Browser, against Docker (Chrome) | 22 |
| Browser, against Docker (Edge) | 22 |
| Browser, native (Chrome) | 22 |
| Docker runtime checks | 30 |
| Demo checks, each mode | 13 |

Formatting, vet, lint, type check, production build, cppcheck, deployment files and dependency scan also pass. The scan found no known vulnerabilities, which is not evidence of security.

Defects found by testing and fixed during the build include: undefined behaviour in a test helper; rejected orders reporting a negative remainder; a scrollable panel unreachable by keyboard; a start script that acted on the wrong stack once Docker became available (which let the engine-restart test pass without a restart); containers stopping when WSL idled; and two races in the tests themselves.

## Performance

Measured on a laptop under WSL 2, native mode. Not exchange-grade, and noisy. Full [report](PERFORMANCE_REPORT.md).

| Measure | Result |
|---|---|
| Matching in memory, one caller | about 60,000–150,000 commands/s, p50 5–13 µs (10-level sweeps about 15,000/s) |
| Durable, one caller | about 100–200 commands/s, p50 about 5 ms (disk sync) |
| Durable, 64 callers, group commit | about 2,970/s, p99 35 ms (120/s without) |
| Whole application, 16 clients, group commit | 450–830 commands/s, p50 18–28 ms (about 200/s without) |
| WebSocket fan-out, 200 subscribers | 0 of 60,000 messages lost; p50 27 ms, p99 211 ms |
| Recovery, 218,000 events | 3.1 s from the log, 1.3 s from a snapshot |

## Commands

```powershell
.\matchpoint.ps1 start
```

```powershell
.\matchpoint.ps1 stop
```

```powershell
.\matchpoint.ps1 demo
```

```powershell
.\matchpoint.ps1 test
```

```powershell
.\matchpoint.ps1 bench
```

Build without starting (inside WSL): `docker compose build`, or `bash infrastructure/scripts/native.sh build` with `npm run build` in `apps/web`.

Application http://localhost:3000, API http://localhost:8085, API documentation http://localhost:8085/swagger, Prometheus http://localhost:9090, Grafana http://localhost:3001. Setup and configuration: [deployment guide](DEPLOYMENT_GUIDE.md). Walkthroughs: [demonstration guide](DEMONSTRATION_GUIDE.md).

Demonstration users are `maya@demo.matchpoint.test` and `tariq@demo.matchpoint.test`; their password, the administrator's and Grafana's are in the generated `.env`.

## Known limitations

The full list is in [KNOWN_LIMITATIONS.md](KNOWN_LIMITATIONS.md). The ones that matter most:

- The CI workflow has never run.
- Chromium browsers only; no screen-reader testing.
- No power-loss, full-disk or long soak testing; container restart policy not exercised.
- Order and idempotency history is unbounded, so memory and snapshot pauses (seconds at a few hundred thousand events) grow with it.
- The log is never rotated. One engine, no failover.
- No TLS; for one machine only.

## Future improvements

1. Bound or archive history, and snapshot without pausing (copy on write).
2. Log segmentation and compaction.
3. Mutual TLS between API and engine; TLS at the edge.
4. Run the CI workflow; add Firefox and WebKit.
5. Push instrument summaries over the WebSocket instead of polling.
6. Faster CRC and arena allocation, if disk sync ever stops dominating.
