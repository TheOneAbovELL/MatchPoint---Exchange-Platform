# Performance report

These numbers describe one laptop running a simulator. They are not exchange-grade or high-frequency-trading figures, and they should not be read as such.

## Environment

| | |
|---|---|
| CPU | AMD Ryzen 5 7530U, 6 cores / 12 threads |
| Memory | 15.3 GB host; 7.4 GiB visible in WSL 2 |
| OS | Windows 11; Ubuntu 26.04 under WSL 2, kernel 6.6.87.2 |
| Disk | WSL 2 virtual disk (ext4) on a nearly full Windows system drive |
| Compiler | g++ 15.2.0, `-O3 -DNDEBUG`, C++20 |
| Software | Go 1.27.4, gRPC C++ 1.51.1, protoc 3.21.12, PostgreSQL 18.6, Redis 8.0.5 |
| Date | December 2026 |

**Noise.** Disk sync time dominates every durable figure and varied a lot between runs on this machine: median sync 3.3 to 14.7 ms, with occasional 100 ms stalls. In-memory figures also moved by up to about 2x between runs. Compare only numbers taken back to back.

## Method

- **Engine only** (`engine/benchmarks/bench.cpp`): no network, no database. Three layers: `core` (plan + apply in memory), `buffered` (real commit path without sync), `durable` (with `fdatasync`).
- **Whole application** (`tests/load`): load generator, API, engine, PostgreSQL and Redis on the same machine, competing for CPU.
- Percentiles are from every sample, not estimates. Error means an unexpected response; business rejections are not errors.
- Invariants are checked after each engine scenario; a violation aborts the run.

Reproduce:

```powershell
.\matchpoint.ps1 bench
```

Raw output: [engine](benchmarks/engine-results.md), [application](benchmarks/load-results.md).

## Engine only

From the latest full run. Latency in microseconds; single caller.

| Scenario | core /s | core p50 / p99 | buffered /s | buffered p50 / p99 | durable /s |
|---|---:|---|---:|---|---:|
| Insert, no match | 86,958 | 8.6 / 59.6 | 44,780 | 15.1 / 124 | 204 |
| Cancel | 87,542 | 8.8 / 58.3 | 39,520 | 19.3 / 170 | 196 |
| Single-level match | 84,818 | 8.1 / 52.4 | 32,082 | 23.3 / 197 | 94 |
| 10-level sweep | 14,725 | 63 / 222 | 7,091 | 122 / 412 | 152 |
| Partial fill | 86,220 | 8.1 / 54.8 | 30,492 | 25.2 / 178 | 202 |
| Mixed, 100,000 resting orders | 72,211 | 9.4 / 79.0 | 33,989 | 21.4 / 164 | 205 (2,000 resting) |
| 4 instruments, 40% cancels | 126,759 | 5.4 / 38.4 | 31,409 | 22.3 / 191 | 98 |

Reading: matching itself costs microseconds; serialising and writing the batch roughly doubles that; syncing costs about a thousand times more. A durable single caller can never exceed one command per sync.

## Group commit (engine only, durable)

| Callers | Without: /s | Without: p50 / p99 ms | With: /s | With: p50 / p99 ms | Commands per sync |
|---:|---:|---|---:|---|---:|
| 1 | 164 | 5.4 / 17 | 107 | 5.1 / 121 | 1.0 |
| 4 | 67 | 23 / 792 | 382 | 10 / 18 | 2.2 |
| 16 | 160 | 93 / 256 | 1,179 | 13 / 24 | 8.2 |
| 64 | 120 | 520 / 729 | 2,972 | 21 / 35 | 32.1 |

With one caller there is nothing to group; the difference in that row (and the slow tail in the 4-caller "without" row) is disk noise.

## Whole application

Latest full run (median sync 14.7 ms, a slow period for the disk):

| Workload | Requests/s | p50 ms | p95 ms | p99 ms | Errors |
|---|---:|---:|---:|---:|---:|
| POST /orders, one client | 57 | 15.4 | 30.7 | 45.8 | 0% |
| GET order book | 235 | 3.9 | 6.2 | 12.0 | 0% |
| GET account | 218 | 3.9 | 8.8 | 17.7 | 0% |
| GET order history (database) | 206 | 4.3 | 7.6 | 15.5 | 0% |
| Submit, 16 clients | 222 | 45.7 | 97.9 | 176 | 0% |
| Cancel, same run | 94 | 44.0 | 84.1 | 173 | 0% |
| WebSocket: order sent to delta received, 200 subscribers | 4,058 messages/s | 27.2 | 88.7 | 211 | 0 of 60,000 lost |

Peak resident memory: engine 34 MiB, API 104 MiB. CPU seconds over the run: engine 15.8, API 54.9.

### Group commit through the whole application

16 clients, 20 s, alternating runs with comparable disk speed (median sync 5.2 to 6.3 ms):

| Run | Group | Commands/s | Submit p50 ms | Submit p99 ms |
|---|---:|---:|---:|---:|
| 1 | off | 209 | 75 | 145 |
| 2 | on | 825 | 18 | 63 |
| 3 | on | 447 (disk p99 sync 50 ms) | 28 | 122 |
| 4 | off | 185 | 83 | 179 |

## Recovery

| Orders in log | Events | Replay whole log | From a snapshot at the head |
|---:|---:|---:|---:|
| 6,250 | 13,640 | 157 ms | 62 ms |
| 25,000 | 54,548 | 785 ms | 279 ms |
| 100,000 | 218,268 | 3.05 s | 1.26 s |

Every start verifies the checksum of the whole log, so recovery is linear in history even with a snapshot.

## Optimisations, each driven by a measurement

Timing breakdowns (matching decision, log sync, whole command) located these costs. A Valgrind CPU and heap profile was taken afterwards and is summarised below.

### 1. Snapshot spacing

*Measured:* sustained buffered load ran at 9,783 commands/s with pauses up to 930 ms ([raw](benchmarks/engine-results-before-snapshot-fix.md)); snapshots every 10,000 events rewrote an ever larger state.

*Tried:* spacing growing by 25%, then doubling. Neither bounded the cost.

*Change:* the next snapshot also waits 20 times the last one's duration.

*After*, with the no-snapshot control from the same run:

| Run | With snapshots /s | Without /s | Longest pause |
|---|---:|---:|---:|
| A (10 s) | 32,722 | 34,791 | 1.2 s |
| B (10 s) | 26,910 | 24,883 | 1.4 s |
| C (15 s) | 14,859 | 22,535 | 2.5 s |

The cost is much lower but not fixed: in a short window one large snapshot is still visible (run C), and the pause itself grows with history. Fixing that needs bounded history or copy-on-write snapshots.

### 2. Projector

*Measured:* the database was 16.6 s behind when a 20 s load test stopped.

*Change:* one write per order, balance and position per transaction; journal rows bulk copied.

*After:* 0.34 to 0.45 s at about 1,000 commands/s (syncs disabled to recreate the original rate); 0.19 to 0.47 s in durable runs.

### 3. Group commit

*Measured:* 16 clients got about 217 commands/s at 71 ms median: each command waited for its own sync.

*Change:* queued commands share one sync (see [engine design](ENGINE_DESIGN.md)).

*A second finding:* the first version averaged only 4 commands per sync with 64 callers. Finished callers were taking the state lock to record a latency sample and so waited for the next sync before queuing again. With its own lock the average is 32.

## Profile of the commit path

[Raw profile](benchmarks/profile.md), from `infrastructure/scripts/profile.sh` (instruction counts, syncs excluded):

- `Wal::write`, mostly the byte-at-a-time CRC32C, is the largest single function at about 9%.
- Allocation (`malloc`, `free`, `new` and their internals) is about a quarter, much of it protobuf strings.
- Building the idempotency fingerprint is about 3%.
- Peak heap in this small run was a few MiB.

A faster CRC and arena allocation are the obvious next steps for the in-memory path. Neither was done: with durability on, a command costs about 15 µs of CPU and 5,000 µs of disk sync, so they would not change durable throughput measurably.

## Remaining bottlenecks

- Disk sync latency bounds durable throughput and tail latency.
- Each REST request does a session lookup in PostgreSQL.
- Snapshot pauses and memory grow with retained history.
- The API and load generator shared the machine with everything else.

One run of the load tool failed during these measurements and its output was not kept; four further runs of the same configuration passed.
