# Event model

The contract is [`proto/engine/v1/engine.proto`](../proto/engine/v1/engine.proto). The same messages are the payload of the write-ahead log and of the `SubscribeEvents` stream. Compatibility rule: never renumber or reuse a field.

## Batch

One command produces at most one `EventBatch`, the unit of atomic commit:

| Field | Meaning |
|---|---|
| `engine_id` | identity of this history, fixed at genesis |
| `timestamp_ms` | when the command was executed |
| `events[]` | events with consecutive `sequence` numbers (the event id), each with its ledger postings |
| `book_deltas[]` | new totals of changed price levels, with a per-instrument `book_sequence` that increases by exactly one |
| `command` | idempotency record: account, key, request fingerprint, outcome |

## Events

| Event | When |
|---|---|
| `EngineInitialized` | genesis: engine id and instruments |
| `AccountOpened`, `FundsDeposited`, `InventoryDeposited` | account set-up and deposits |
| `OrderAccepted` / `OrderRejected` | outcome of validation, with the full order |
| `TradeExecuted` | one fill: price, quantity, both orders after the fill, seller's cost removed and realised P/L |
| `OrderRested` | the remainder joined the book |
| `OrderClosed` | cancelled or expired, with the reason |
| `InstrumentStatusChanged` | halt or resume |

A typical crossing order produces `OrderAccepted`, one `TradeExecuted` per fill, then either nothing more, `OrderRested`, or `OrderClosed`.

## Consumers

| Consumer | Starts at | Guarantees |
|---|---|---|
| Projector | checkpoint + 1 | applies each event once (checkpoint in the same transaction), refuses gaps and a different `engine_id` |
| Market feed | engine head | resumes where it stopped; tells clients to resync if that is impossible |

## WebSocket messages

```json
{"id":"128:orderbook.delta:ALPHA","type":"orderbook.delta","sequence":128,"bookSequence":41,
 "timestamp":"…","schemaVersion":1,"instrument":"ALPHA","payload":{"bids":[],"asks":[{"price":10010,"quantity":0,"orders":0}]}}
```

Types: `orderbook.snapshot`, `orderbook.delta`, `trade.executed`, `order.updated`, `account.updated`, `market.status`, `connection.status`. `accountId` replaces `instrument` on private messages. Public trades never name a counterparty.

## Book synchronisation

```mermaid
sequenceDiagram
  participant C as Client
  participant S as Server
  C->>S: subscribe orderbook ALPHA
  Note over S: register first, then read the book
  S-->>C: delta 12 (buffered by client)
  S-->>C: snapshot, bookSequence 11
  Note over C: apply buffered deltas newer than 11
  S-->>C: delta 13
  S-->>C: delta 15
  Note over C: gap: expected 14
  C->>S: resync ALPHA
  S-->>C: snapshot, bookSequence 15
```

The client logic is in `apps/web/src/services/book.ts` and tested in `apps/web/tests/book.test.ts`.
