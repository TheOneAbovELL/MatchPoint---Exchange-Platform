# Engine design

## Structure

| Part | Files | Role |
|---|---|---|
| Domain state | `domain/state.{hpp,cpp}` | all authoritative state; `apply()` is the only mutator |
| Order book | `orderbook/order_book.{hpp,cpp}` | price levels with FIFO queues |
| Planner | `matching/planner.{hpp,cpp}` | pure functions: state + command -> batch of events |
| Ledger | `ledger/` | balances changed only by postings; invariant checks |
| Persistence | `persistence/` | log, snapshots, fault points |
| Sequencer | `engine.{hpp,cpp}` | ordering, idempotency, commit, recovery |
| RPC | `rpc/` | gRPC service and process entry point |

## Plan, then apply

A command is first **planned**: the planner reads the state and produces events without changing anything. The batch is then written to the log and **applied**. Replay uses the same `apply()`, so recovery cannot diverge from live execution. Events carry the resulting facts (order states, ledger postings, cost removed), so replay does not re-run matching and a change to matching code cannot rewrite history.

`apply()` rejects sequence gaps, illegal state transitions, quantity inconsistencies and negative balances by throwing; the caller treats that as fatal.

## Data structures

| Data | Structure |
|---|---|
| Bids | `std::map<price, level, greater>` |
| Asks | `std::map<price, level>` |
| Level | `std::list<Order*>` in arrival order plus a running total |
| Orders by id | `std::unordered_map` (stable addresses); each resting order keeps its list iterator |
| Open orders by account | `std::set` of ids |
| Good-till-date expiries | `std::set<(expiry, id)>` |
| Accounts | `std::unordered_map`; balances per asset in `std::map` |
| Idempotency records | `std::map<(account, key), record>` |

## Complexity

P is the number of price levels on a side, F the number of fills.

| Operation | Cost |
|---|---|
| Best price | O(1) |
| Add a resting order | O(log P), then O(1) in the level |
| Find an order by id | O(1) average |
| Cancel | O(1) average lookup, O(log P) level lookup, O(1) unlink; no queue scan |
| Match | O(F log P) |
| Fill-or-kill pre-check | O(orders it would consume) |
| Idempotency lookup | O(log C), C = commands retained |
| Invariant check, snapshot | O(size of the state) |

Memory grows with history: every order and idempotency record is retained (see limitations).

## Single writer and group commit

Callers queue. A thread that finds no leader becomes it, takes up to 128 queued commands and, holding the state mutex, runs each one (plan, write, apply) in queue order, then calls `fdatasync` **once** and only then lets anyone see the results: the mutex is released, the event index is published and the callers are woken. Reads take the same mutex, so no reader, subscriber or caller can observe something that is not durable.

The commit order is the queue order, which is the log order. With one caller, behaviour is the same as one sync per command.

```mermaid
sequenceDiagram
  participant C as Callers
  participant L as Leader
  participant W as Log
  C->>L: queue commands
  loop each command in order
    L->>L: plan
    L->>W: write
    L->>L: apply
  end
  L->>W: fdatasync once
  L-->>C: acknowledge all
```

If a write or sync fails, memory may be ahead of the disk. The engine then refuses every operation, including reads, until a restart rebuilds from the log.

## Validation

The engine validates every command itself, whatever the caller already checked: identifiers (length and character set, `SYSTEM` reserved), instrument, side, type, time in force, quantity bounds, price bounds and tick, expiry, client order id reuse, funds and inventory, and ownership on cancel. Prices are bounded to 100,000,000 minor units and quantities to 1,000,000 so that no product can overflow 64 bits.
