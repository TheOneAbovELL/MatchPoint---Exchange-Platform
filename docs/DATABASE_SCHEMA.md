# Database schema

Migrations are in [`database/migrations`](../database/migrations), embedded in the API and applied at start-up in order, each in a transaction, under an advisory lock. An applied migration whose file changed stops start-up. Down migrations exist and are run by hand only.

```mermaid
erDiagram
  users ||--o{ sessions : has
  users ||--o| accounts : owns
  instruments ||--o{ trades : "traded as"
  orders ||--o{ trades : "buy and sell side"
  balances }o--|| ledger_entries : "sum of"
```

## Authoritative here

| Table | Notes |
|---|---|
| `users` | unique `lower(email)`, Argon2id hash, role, status |
| `sessions` | SHA-256 of access and refresh tokens, family id for reuse detection |
| `accounts` | one per user; `opened_at` set once the engine confirms |
| `audit_events` | register, sign-in success and failure, sign-out, token reuse, administrator actions |

## Projections (rebuildable)

| Table | Notes |
|---|---|
| `instruments` | configuration and status |
| `orders` | indexed by account and (account, status) |
| `trades` | `buyer <> seller`; indexed by instrument, buyer, seller, order ids |
| `ledger_entries` | primary key (sequence, leg) |
| `balances` | non-negative except SYSTEM |
| `positions` | cost basis and realised P/L |
| `engine_checkpoints` | last applied sequence and engine id |

Projection tables have no foreign keys into identity tables, so they can be rebuilt from the engine's log alone.

## Projection guarantees

One transaction holds the row lock on the checkpoint, applies consecutive events and advances the checkpoint. Events at or below it are skipped, a gap is an error, and order rows are only replaced by newer sequences. Within a transaction each order, balance and position is written once and journal rows are bulk copied.

## Rebuilding after the projector reports divergence

This happens if the engine's data directory was replaced. Stop the API, then:

```sql
TRUNCATE ledger_entries, trades, orders, balances, positions, instruments;
UPDATE engine_checkpoints SET engine_id = '', last_sequence = 0 WHERE name = 'projection';
```

Start the API: it replays from sequence 1. Users whose accounts do not exist in the new engine history have their account opened again on first use.
