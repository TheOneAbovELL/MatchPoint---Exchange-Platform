# System architecture

## Components and ownership

| Component | Owns | Never does |
|---|---|---|
| Matching engine (C++) | order books, order state, balances, reservations, ledger postings, sequence numbers, idempotency records, instrument status | authentication, user data |
| API (Go) | users, passwords, sessions, authorisation, rate limits, REST, WebSocket fan-out, projections | matching or balance decisions |
| PostgreSQL | identity (authoritative), read models (derived) | act as a matching authority |
| Redis | rate-limit counters | hold anything financial |
| Web app | presentation | decide that something executed |

```mermaid
flowchart TB
  subgraph API["Go API"]
    H["HTTP handlers<br/>auth, accounts, orders, trades, portfolio, admin"]
    WS["WebSocket hub"]
    PR["Projector"]
    FEED["Market feed"]
  end
  H -->|commands and live reads| EC["engine client<br/>deadline + token"]
  H -->|history reads| PG[(PostgreSQL)]
  EC --> ENGINE["Engine"]
  ENGINE -- SubscribeEvents --> PR
  ENGINE -- SubscribeEvents --> FEED
  PR -->|one transaction: rows + checkpoint| PG
  PR -->|after commit: order.updated, account.updated| WS
  FEED -->|orderbook.delta, trade.executed| WS
```

The projector and the market feed read the event stream separately, so public market data keeps flowing when the database is down, and private notifications are only sent once the database already shows the change.

## Submitting an order

```mermaid
sequenceDiagram
  participant B as Browser
  participant A as API
  participant E as Engine
  participant D as Disk
  participant P as PostgreSQL
  B->>A: POST /api/v1/orders (Idempotency-Key)
  A->>A: authenticate, authorise, rate limit, check shape
  A->>E: SubmitOrder (own account id)
  E->>E: check idempotency record
  E->>E: plan (validate, reserve, match) without mutating
  E->>D: write batch, apply, fdatasync (shared by the commit group)
  E-->>A: outcome: order and fills
  A-->>B: 201 with the authoritative result
  E-->>A: event stream
  A->>P: project batch and checkpoint together
  A-->>B: order.updated, account.updated, orderbook.delta
```

## Consistency model

- **Commands** are strictly ordered by the engine and acknowledged only after the log is synced.
- **Live reads** (order book, account, positions, open orders, one order) come from the engine and reflect every acknowledged command.
- **History reads** (order lists by status, trades, ledger, performance) come from PostgreSQL and may lag. Their `meta` says `"source": "projection"` and the last event included.
- If the engine is unreachable, `GET /orders/{id}` may answer from the projection and says so.
- A `503 ENGINE_UNAVAILABLE` on a command means **outcome unknown**. Retrying with the same `Idempotency-Key` returns the original result or executes it once.

## Failure behaviour

| Failure | Behaviour | Tested by |
|---|---|---|
| Engine down | commands 503, readiness fails, WebSocket clients told `engine_unavailable` | resilience |
| Engine restart | recovers from snapshot and log; clients told to resync | resilience, end-to-end |
| Engine dies after commit, before answering | retry returns the committed result | resilience (4 crash points) |
| Log write or sync fails | engine refuses everything until restarted | engine tests |
| Corrupt log record | engine stays up but refuses commands, reports why, leaves the file alone | resilience |
| Corrupt snapshot | warning, full replay of the log | engine tests, resilience |
| PostgreSQL down | authenticated requests 503; engine unaffected; projector resumes from checkpoint | resilience |
| Redis down | rate limiting falls back to memory; trading unaffected | resilience |
| API restart | projector resumes after its checkpoint, nothing applied twice | resilience |
| Engine data replaced | projector stops and reports divergence | resilience |
| Slow WebSocket client | disconnected with code 1013 instead of buffering | API tests |

## Scaling boundary

One engine process serves all instruments. That keeps one total order over events and makes cross-instrument cash reservation trivial. Partitioning instruments across engines would require a separate reservation service for shared cash; it is deliberately not attempted.
