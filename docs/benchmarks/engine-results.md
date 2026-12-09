## Environment

- CPU: AMD Ryzen 5 7530U with Radeon Graphics (12 logical CPUs)
- Memory visible to the process: 7775436 kB
- Kernel: Linux 6.6.87.2-microsoft-standard-WSL2
- Compiler: g++ 15.2.0, -O3 -DNDEBUG, C++20
- Log device: the filesystem of the working directory

## Engine results

Latency is per command in microseconds. Throughput is commands per second of time spent
inside the measured command (set-up commands are excluded), single threaded.

| Layer | Scenario | Commands | Throughput/s | p50 | p95 | p99 | max | Errors |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| core | insert (no match) | 50000 | 86958 | 8.6 | 22.8 | 59.6 | 5137 | 0 |
| core | cancel (random position) | 50000 | 87542 | 8.8 | 22.0 | 58.3 | 6902 | 0 |
| core | single-level match | 50000 | 84818 | 8.1 | 19.8 | 52.4 | 17673 | 0 |
| core | 10-level sweep | 5000 | 14725 | 63.0 | 120.2 | 221.7 | 2035 | 0 |
| core | partial fill of a large order | 50000 | 86220 | 8.1 | 18.3 | 54.8 | 4713 | 0 |
| core | mixed flow on 100000 resting orders | 50000 | 72211 | 9.4 | 36.1 | 79.0 | 2863 | 0 |
| core | 4 instruments, 40% cancels | 100000 | 126759 | 5.4 | 17.4 | 38.4 | 9606 | 0 |
| buffered | insert (no match) | 50000 | 44780 | 15.1 | 42.4 | 124.2 | 9468 | 0 |
| buffered | cancel (random position) | 50000 | 39520 | 19.3 | 47.9 | 169.9 | 5557 | 0 |
| buffered | single-level match | 50000 | 32082 | 23.3 | 61.8 | 196.5 | 16962 | 0 |
| buffered | 10-level sweep | 5000 | 7091 | 122.4 | 267.9 | 411.8 | 3720 | 0 |
| buffered | partial fill of a large order | 50000 | 30492 | 25.2 | 61.2 | 178.1 | 10814 | 0 |
| buffered | mixed flow on 100000 resting orders | 50000 | 33989 | 21.4 | 69.3 | 164.4 | 1255 | 0 |
| buffered | 4 instruments, 40% cancels | 100000 | 31409 | 22.3 | 69.5 | 191.1 | 16686 | 0 |
| durable | insert (no match) | 1000 | 204 | 4723.4 | 6228.4 | 8067.5 | 16173 | 0 |
| durable | cancel (random position) | 1000 | 196 | 4695.6 | 6742.0 | 10365.9 | 65791 | 0 |
| durable | single-level match | 1000 | 94 | 5005.5 | 20628.9 | 118598.2 | 312891 | 0 |
| durable | 10-level sweep | 100 | 152 | 6192.4 | 10240.2 | 13189.9 | 13518 | 0 |
| durable | partial fill of a large order | 1000 | 202 | 4776.7 | 6582.6 | 8172.1 | 16142 | 0 |
| durable | mixed flow on 2000 resting orders | 1000 | 205 | 4571.0 | 6470.3 | 10265.1 | 22718 | 0 |
| durable | 4 instruments, 40% cancels | 2000 | 98 | 4944.5 | 29885.8 | 113186.0 | 436916 | 0 |
| buffered | sustained 15s without snapshots | 340591 | 22535 | 24.8 | 99.5 | 227.4 | 322739 | 0 |
| buffered | sustained 15s with snapshots | 222888 | 14859 | 25.4 | 92.7 | 280.4 | 2496017 | 0 |
| durable | sustained 15s with snapshots | 1296 | 86 | 5208.2 | 108231.4 | 113288.0 | 200059 | 0 |

## Group commit (durable, concurrent callers)

| Callers | Max group | Throughput/s | p50 us | p95 us | p99 us | Commands per sync |
|---:|---:|---:|---:|---:|---:|---:|
| 1 | 1 | 164 | 5358 | 10155 | 17027 | 1.0 |
| 1 | 128 | 107 | 5099 | 10160 | 120632 | 1.0 |
| 4 | 1 | 67 | 23188 | 336743 | 792382 | 1.0 |
| 4 | 128 | 382 | 10288 | 14133 | 17877 | 2.2 |
| 16 | 1 | 160 | 93308 | 124597 | 255615 | 1.0 |
| 16 | 128 | 1179 | 13352 | 17410 | 23592 | 8.2 |
| 64 | 1 | 120 | 520025 | 673869 | 729313 | 1.0 |
| 64 | 128 | 2972 | 20812 | 27587 | 35356 | 32.1 |

## Recovery time

| Orders in log | Events replayed | Starting point | Recovery (ms) |
|---:|---:|---|---:|
| 6250 | 13640 | log only | 157.167 |
| 6250 | 0 | snapshot at head | 62.042 |
| 25000 | 54548 | log only | 784.607 |
| 25000 | 0 | snapshot at head | 278.635 |
| 100000 | 218268 | log only | 3054.36 |
| 100000 | 0 | snapshot at head | 1260.75 |

## Resource use of the whole run

- Wall time: 230.036 s
- CPU time: 103.332 s
- Peak resident memory: 480080 kB
