## End-to-end results

Load generator, API, engine, PostgreSQL and Redis on one machine (12 logical CPUs).
Engine durability: fdatasync before every acknowledgement.

### REST latency, one client

| Workload | Requests | Per second | p50 ms | p95 ms | p99 ms | max ms | Errors |
|---|---:|---:|---:|---:|---:|---:|---:|
| POST /orders (resting) | 500 | 57 | 15.41 | 30.68 | 45.82 | 69.0 | 0.00% |
| GET order book (engine) | 500 | 235 | 3.91 | 6.21 | 12.03 | 20.0 | 0.00% |
| GET account (engine) | 500 | 218 | 3.85 | 8.80 | 17.72 | 21.5 | 0.00% |
| GET order history (database) | 500 | 206 | 4.30 | 7.63 | 15.46 | 21.4 | 0.00% |

### Sustained mixed order flow, 16 concurrent clients, 15s

| Workload | Requests | Per second | p50 ms | p95 ms | p99 ms | max ms | Errors |
|---|---:|---:|---:|---:|---:|---:|---:|
| submit | 3327 | 222 | 45.66 | 97.87 | 176.47 | 244.4 | 0.00% |
| cancel | 1407 | 94 | 43.98 | 84.12 | 172.78 | 214.3 | 0.00% |

Projection caught up and reconciled 0.47 s after the load stopped.

### WebSocket fan-out: 200 subscribers, 300 order book updates

| Workload | Requests | Per second | p50 ms | p95 ms | p99 ms | max ms | Errors |
|---|---:|---:|---:|---:|---:|---:|---:|
| order sent to delta received | 60000 | 4058 | 27.17 | 88.65 | 210.59 | 602.5 | 0.00% |

"Errors" here counts expected deliveries that did not arrive (0 of 60000).

### Resource use (whole run)

| Process | Peak RSS (MiB) | CPU seconds |
|---|---:|---:|
| engine | 34.2 | 15.8 |
| api | 104.0 | 54.9 |

### Inside the engine during the run

| Stage | Samples | p50 µs | p95 µs | p99 µs |
|---|---:|---:|---:|---:|
| matching decision | 4127 | 16.4 | 41.0 | 81.9 |
| log append + fdatasync | 1473 | 14680.1 | 41943.0 | 75497.5 |
| whole command | 5534 | 29360.1 | 75497.5 | 167772.2 |
