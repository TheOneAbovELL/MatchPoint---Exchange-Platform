# Testing strategy

Priority follows the project's order: correctness, durability, reliability, performance. Critical paths are tested against real components; fakes are used only for unit tests of a single layer.

Run everything with `.\matchpoint.ps1 test`, or some of it:

```powershell
python infrastructure/scripts/run-tests.py --only engine-unit,integration
```

Latest evidence: [testing/TEST_RESULTS.md](testing/TEST_RESULTS.md).

## Suites

| Suite | Proves |
|---|---|
| `engine-unit` | matching rules and edge cases, lifecycle, ledger, log, snapshots, recovery, crash points, idempotency, concurrency |
| `engine-asan-ubsan` | the same without memory errors or undefined behaviour |
| `engine-tsan` | no data races in the concurrent paths |
| `engine-randomised-extended` | thousands of random commands per seed against a naive reference matcher, invariants after each, identical replay |
| `cpp-static` | clang-format and cppcheck |
| `go-lint`, `go-unit` | formatting, vet; passwords, request decoding, rate limiting, WebSocket protocol and backpressure, RPC deadlines and error mapping, route protection, API document |
| `integration` | REST to engine to database to WebSocket with real processes; authorisation, sessions, idempotency, pagination, concurrency, reconciliation; projector gap, replay and divergence handling; migration rollback |
| `resilience` | kills, outages, corruption; expected and observed behaviour |
| `web-lint`, `web-typecheck`, `web-unit`, `web-build` | book replica, socket reconnection, order form (never claims a fill early), session expiry, states |
| `end-to-end` | two traders in a real browser, engine restart, administrator, accessibility, keyboard, phone and tablet layouts |
| `demo` | the demonstration script's own checks |
| `deploy-files` | Compose configuration, image tags, Dockerfile build steps from only the copied files |
| `docker-runtime` | running containers: health, exposure, non-root users, data surviving a full restart, Prometheus and Grafana |
| `dependency-scan` | known advisories |

## Differential testing

`engine/tests/random_test.cpp` contains a second matcher written as plainly as possible (one list, linear scans). Trades and book depth must agree after every command; published book deltas alone must rebuild the same book; and the log must replay to byte-identical state both from snapshots and from genesis. `MP_RANDOM_SEEDS` and `MP_RANDOM_STEPS` enlarge a run.

## Fault injection

Test builds (`MP_FAULT_INJECTION`) honour `MP_FAULT_POINT`: `before_wal_append`, `mid_wal_append`, `after_wal_append`, `after_apply`, `mid_snapshot`, `wal_sync_error`. Release builds contain none of this.

## System tests

`tests/harness` starts a private PostgreSQL cluster, Redis, engine and API on free ports, on a real disk (not `/tmp`, which may be memory-backed and would make syncs meaningless).

## Where the browser suites run

`end-to-end` and `demo` use whichever stack is running and record its mode (`-docker` or `-native`). Set `E2E_BROWSER=msedge` for Edge.

## What is not covered

See [known limitations](KNOWN_LIMITATIONS.md#not-verified).
