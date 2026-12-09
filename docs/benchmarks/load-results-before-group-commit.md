## End-to-end results

Load generator, API, engine, PostgreSQL and Redis on one machine (12 logical CPUs).
Engine durability: fdatasync before every acknowledgement.

### REST latency, one client

| Workload | Requests | Per second | p50 ms | p95 ms | p99 ms | max ms | Errors |
|---|---:|---:|---:|---:|---:|---:|---:|
| POST /orders (resting) | 500 | 104 | 9.08 | 13.52 | 19.53 | 61.6 | 0.00% |
| GET order book (engine) | 500 | 310 | 3.11 | 4.29 | 5.09 | 5.9 | 0.00% |
| GET account (engine) | 500 | 290 | 3.37 | 4.43 | 5.08 | 13.2 | 0.00% |
| GET order history (database) | 500 | 261 | 3.67 | 5.13 | 6.87 | 10.0 | 0.00% |

### Sustained mixed order flow, 16 concurrent clients, 20s

| Workload | Requests | Per second | p50 ms | p95 ms | p99 ms | max ms | Errors |
|---|---:|---:|---:|---:|---:|---:|---:|
| submit | 3075 | 153 | 70.76 | 127.57 | 155.53 | 256.8 | 0.00% |
| cancel | 1277 | 64 | 65.46 | 125.98 | 150.96 | 191.1 | 0.00% |

Projection caught up and reconciled 0.19 s after the load stopped.

### WebSocket fan-out: 200 subscribers, 300 order book updates

| Workload | Requests | Per second | p50 ms | p95 ms | p99 ms | max ms | Errors |
|---|---:|---:|---:|---:|---:|---:|---:|
| order sent to delta received | 60000 | 9290 | 10.78 | 17.13 | 27.73 | 79.8 | 0.00% |

"Errors" here counts expected deliveries that did not arrive (0 of 60000).

### Resource use (whole run)

| Process | Peak RSS (MiB) | CPU seconds |
|---|---:|---:|
| engine | 36.6 | 10.5 |
| api | 100.8 | 37.0 |

### Inside the engine during the run

| Stage | Samples | p50 µs | p95 µs | p99 µs |
|---|---:|---:|---:|---:|
| matching decision | 3875 | 26.6 | 57.3 | 131.1 |
| log append + fdatasync | 4010 | 5242.9 | 10485.8 | 13631.5 |
| whole command | 5152 | 62914.6 | 125829.1 | 150994.9 |
