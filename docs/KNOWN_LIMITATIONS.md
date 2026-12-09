# Known limitations

## Not verified

- The CI workflow in `.github/workflows` has never been executed (the project is not published). `run-tests.py` is the automation that has been run.
- Browser tests ran in Chrome and Edge only, both Chromium based. Firefox and Safari are untested. No screen-reader testing; accessibility checks are automated plus keyboard use.
- Power loss, full disks and network faults between hosts were not simulated. Crash tests kill processes.
- Container crash-and-restart (the `restart` policy) was not exercised; process crashes were tested natively.
- No soak test longer than a few minutes.
- All measurements are from a laptop under WSL 2 with a virtual disk, in native mode. The containers were not benchmarked.
- Code coverage is not measured.

## Engine

- Every order and idempotency record stays in memory and in every snapshot. Memory and snapshot time grow with history.
- A snapshot pauses commands; with a few hundred thousand events that is about a second.
- The write-ahead log is never rotated or compacted, and recovery verifies all of it.
- One process, no replication or failover.
- Instruments are fixed at genesis; only their status can change. No order amendment, no fees, no auctions or sessions beyond halt and resume.
- A slow disk stalls reads too, because reads wait for the commit group's sync.
- After a persistence failure, the status call may report a sequence that was not made durable.

## API and data

- No TLS anywhere; the engine is protected by a shared token.
- No password reset, email verification, multi-factor authentication or user administration screen.
- Registration reveals whether an email exists.
- Projections lag the engine briefly; if the engine's data is replaced they must be rebuilt by hand.
- Instrument list queries are polled by the web app rather than pushed.
- Audit events and ledger rows are never archived.

## Web

- The price chart plots the most recent 100 trades, not candles or long history.
- The order search box filters only the loaded page of orders.
- The realised P/L chart shows the newest 500 sales.
