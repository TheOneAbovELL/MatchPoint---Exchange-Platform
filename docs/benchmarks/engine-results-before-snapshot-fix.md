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
| core | insert (no match) | 50000 | 133097 | 4.7 | 16.8 | 30.8 | 2820 | 0 |
| core | cancel (random position) | 50000 | 136733 | 5.7 | 12.9 | 27.5 | 752 | 0 |
| core | single-level match | 50000 | 94500 | 7.3 | 16.9 | 42.4 | 15497 | 0 |
| core | 10-level sweep | 5000 | 20378 | 38.3 | 84.4 | 138.0 | 2599 | 0 |
| core | partial fill of a large order | 50000 | 112063 | 6.5 | 14.5 | 37.5 | 2825 | 0 |
| core | mixed flow on 100000 resting orders | 50000 | 109171 | 5.3 | 24.3 | 43.2 | 1410 | 0 |
| core | 4 instruments, 40% cancels | 100000 | 143305 | 5.0 | 15.3 | 33.5 | 8146 | 0 |
| buffered | insert (no match) | 50000 | 51563 | 13.0 | 36.4 | 87.2 | 4632 | 0 |
| buffered | cancel (random position) | 50000 | 59537 | 13.4 | 28.8 | 64.6 | 1708 | 0 |
| buffered | single-level match | 50000 | 42637 | 16.4 | 45.3 | 87.2 | 14306 | 0 |
| buffered | 10-level sweep | 5000 | 9619 | 88.0 | 174.4 | 266.8 | 2030 | 0 |
| buffered | partial fill of a large order | 50000 | 50569 | 16.4 | 32.6 | 62.7 | 1532 | 0 |
| buffered | mixed flow on 100000 resting orders | 50000 | 40009 | 15.4 | 62.9 | 120.0 | 3995 | 0 |
| buffered | 4 instruments, 40% cancels | 100000 | 59087 | 13.3 | 36.9 | 70.7 | 7018 | 0 |
| durable | insert (no match) | 1000 | 292 | 3337.6 | 4096.4 | 4908.9 | 9132 | 0 |
| durable | cancel (random position) | 1000 | 221 | 3330.7 | 4916.8 | 10501.6 | 188304 | 0 |
| durable | single-level match | 1000 | 192 | 3366.6 | 4544.3 | 99977.5 | 123434 | 0 |
| durable | 10-level sweep | 100 | 183 | 4534.1 | 5167.9 | 5923.7 | 100204 | 0 |
| durable | partial fill of a large order | 1000 | 181 | 3338.2 | 4312.4 | 99645.7 | 469330 | 0 |
| durable | mixed flow on 2000 resting orders | 1000 | 188 | 3644.4 | 4937.2 | 100027.4 | 125154 | 0 |
| durable | 4 instruments, 40% cancels | 2000 | 111 | 4008.4 | 10177.2 | 109082.0 | 410748 | 0 |
| buffered | sustained 10s with snapshots | 100952 | 9783 | 16.3 | 55.9 | 111.2 | 930032 | 0 |
| durable | sustained 10s with snapshots | 2265 | 226 | 3967.5 | 7283.7 | 10739.4 | 16435 | 0 |

## Recovery time

| Orders in log | Events replayed | Starting point | Recovery (ms) |
|---:|---:|---|---:|
| 6250 | 13640 | log only | 128.76 |
| 6250 | 0 | snapshot at head | 53.977 |
| 25000 | 54548 | log only | 691.129 |
| 25000 | 0 | snapshot at head | 544.155 |
| 100000 | 218268 | log only | 2219.46 |
| 100000 | 0 | snapshot at head | 1004.94 |

## Resource use of the whole run

- Wall time: 112.143 s
- CPU time: 41.8891 s
- Peak resident memory: 224276 kB
