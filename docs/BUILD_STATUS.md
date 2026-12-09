# Build status (9 December 2026)

**COMPLETED WITH DOCUMENTED LIMITATIONS.** See the [delivery report](FINAL_ENGINEERING_DELIVERY_REPORT.md).

## Milestones

| Phase | State |
|---|---|
| 1 Project foundation | done, verified |
| 2 Matching engine | done, verified |
| 3 Ledger and accounting | done, verified |
| 4 Durability and recovery | done, verified for process crashes |
| 5 Go backend and database | done, verified |
| 6 Real-time updates | done, verified |
| 7 Web application | done, verified in Chrome and Edge |
| 8 Integration | done, verified |
| 9 Testing and hardening | done |
| 10 Performance | done |
| 11 Deployment | done, verified in Docker and native modes |
| 12 Final delivery | done |

Partially done: CI (written, never executed).

## Latest results

[testing/TEST_RESULTS.md](testing/TEST_RESULTS.md) holds each suite's command, time, counts and log. All recorded runs passed.

## Commands used for verification

```
python infrastructure/scripts/run-tests.py                      all suites
python infrastructure/scripts/run-tests.py --only end-to-end    against the running stack
python infrastructure/scripts/check-docker.py
bash infrastructure/scripts/bench.sh                            (inside WSL)
bash infrastructure/scripts/profile.sh                          (inside WSL)
```

## Service status at hand-over

Docker Compose mode, seven containers healthy: web 3000, API 8085, Prometheus 9090, Grafana 3001; engine, PostgreSQL and Redis unpublished. The data includes users and orders created by the test and demo runs; `.\matchpoint.ps1 reset -Yes` deletes it.

A separate set of native-mode data remains in `~/.matchpoint/run` inside WSL.

## Machine notes

- Windows drive C: had about 3.4 GB free at hand-over.
- The private toolchain and build output are in `~/.matchpoint` (about 3.4 GB). Docker images and build cache are shared with other projects on this machine and were not pruned.
- Your WSL user was added to the `docker` group to test containers. To undo: `wsl -d Ubuntu -u root gpasswd -d <user> docker`.

## Open observations

- One run of the load tool failed during performance work and its output was not kept; four repeats passed.
- Remaining limitations: [KNOWN_LIMITATIONS.md](KNOWN_LIMITATIONS.md).
