# Demonstration guide

## Set-up

```powershell
.\matchpoint.ps1 start
```

```powershell
.\matchpoint.ps1 demo
```

The script creates two users, builds books and checks a partial fill, a safe retry, a cancellation and reconciliation. Open http://localhost:3000 in two browser profiles (or one normal and one private window) and sign in as `maya@demo.matchpoint.test` and `tariq@demo.matchpoint.test` with `DEMO_PASSWORD` from `.env`. The administrator is `ADMIN_EMAIL` / `ADMIN_PASSWORD`.

## Five minutes: a trade

1. Show both users' balances (Trade screen, Account panel).
2. Choose ALPHA. Point out the live book and the spread.
3. As Maya, **Sell** 10 at a price inside the spread. It appears in Tariq's book without a reload.
4. As Tariq, **Buy** 4 at a higher price. It fills at Maya's price.
5. Show Maya's order turning "Partially filled", both balances, the trade tape.

## Fifteen minutes: add

1. Place two sells at one price from Maya, buy part, and show the older order filled first (Orders, open each).
2. Cancel the remainder; reserved units return.
3. Try a market order, and an order you cannot afford.
4. Switch instrument. Show Markets.
5. Portfolio: positions, realised P/L, double-entry ledger.
6. Administrator: health, throughput, latency; halt ALPHA and watch Tariq's order button disable. In Docker mode, show the Grafana dashboard at http://localhost:3001.

## Twenty-five minutes: add the engineering

1. Walk through `planner.cpp`: plan without mutating; then `engine.cpp`: stage, one sync, publish.
2. Show the data structures in `order_book.hpp` and why cancel does not scan.
3. Inspect the log. In Docker mode:

```powershell
wsl -d Ubuntu -- docker exec matchpoint-engine-1 matchpoint-walctl dump /var/lib/matchpoint 10
```

   `verify` instead of `dump` replays the whole log and compares it with the snapshots. In native mode:

```powershell
wsl -d Ubuntu -- bash infrastructure/scripts/native.sh walctl dump
```

4. Leave a resting order, then:

```powershell
.\matchpoint.ps1 restart-engine
```

   The browser reconnects, the order is still there, and System health > Last recovery shows what was replayed.

5. Press **Reconcile ledger**.
6. Run the crash tests and read their observations:

```powershell
python infrastructure/scripts/run-tests.py --only resilience
```

7. Discuss the [performance report](PERFORMANCE_REPORT.md): the snapshot and group-commit findings.
