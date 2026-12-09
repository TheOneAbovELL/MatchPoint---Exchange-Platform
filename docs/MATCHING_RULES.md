# Matching rules

## Units

Prices and cash are integers in cents of a fictional currency; quantities are whole units. No floating point is used anywhere in the engine, API or database for money.

## Instruments

| Symbol | Tick | Reference price | Quantity | Maximum price |
|---|---:|---:|---|---:|
| ALPHA | 0.01 | 100.00 | 1 – 10,000 | 100,000.00 |
| BETA | 0.05 | 250.00 | 1 – 10,000 | 100,000.00 |
| GAMMA | 0.01 | 45.00 | 1 – 10,000 | 100,000.00 |
| DELTA | 0.10 | 500.00 | 1 – 10,000 | 100,000.00 |

Books are independent. An administrator can halt an instrument: new orders are rejected, cancels still work.

## Priority and price

1. Buys: higher price first. Sells: lower price first.
2. At one price: the order accepted earlier (lower sequence) first. A partial fill does not move an order in the queue.
3. A trade executes at the **resting** order's price.
4. Orders cannot be amended; cancel and submit again.

## Order types

| Type / time in force | Matches | Unfilled remainder |
|---|---|---|
| Limit GTC | at the limit or better | rests until filled or cancelled |
| Limit IOC | at the limit or better | cancelled (`IOC_REMAINDER`) |
| Limit FOK | only if the whole quantity can fill now | otherwise rejected, nothing happens |
| Limit GTD | like GTC | expires at `expiresAt` (`EXPIRED`) |
| Market IOC (default) | within price protection | cancelled (`MARKET_REMAINDER`) |
| Market FOK | whole quantity within protection | otherwise rejected |

**Price protection.** A market order is treated as an immediate limit order at 5% beyond the best opposing price when it arrives (above the best ask for a buy, below the best bid for a sell), rounded to the tick towards the best price. With nothing on the other side it is rejected (`NO_LIQUIDITY`). Market orders never rest.

**Expiry.** Due orders are expired before any command that could match them, and by a timer four times a second.

**Self-trade prevention.** If an incoming order reaches a resting order of the same account, matching stops and the **incoming** remainder is cancelled (`SELF_TRADE_PREVENTION`). Fills already made ahead of it stand. Fill-or-kill does not count liquidity at or beyond the account's own order.

## Lifecycle

```mermaid
stateDiagram-v2
  [*] --> ACCEPTED
  [*] --> REJECTED
  ACCEPTED --> PARTIALLY_FILLED
  ACCEPTED --> FILLED
  ACCEPTED --> CANCELLED
  ACCEPTED --> EXPIRED
  PARTIALLY_FILLED --> PARTIALLY_FILLED
  PARTIALLY_FILLED --> FILLED
  PARTIALLY_FILLED --> CANCELLED
  PARTIALLY_FILLED --> EXPIRED
```

FILLED, CANCELLED, REJECTED and EXPIRED are terminal; the transition table is enforced when events are applied. "Pending" and "cancel pending" exist only in the browser while it waits for an answer; the engine never records them.

## Rejections

`UNKNOWN_INSTRUMENT`, `INSTRUMENT_HALTED`, `INVALID_ORDER`, `INVALID_QUANTITY`, `INVALID_PRICE`, `INVALID_TICK`, `MAX_ORDER_SIZE`, `INSUFFICIENT_FUNDS`, `INSUFFICIENT_INVENTORY`, `NO_LIQUIDITY`, `FOK_NOT_FILLABLE`, `DUPLICATE_CLIENT_ORDER_ID`, `INVALID_EXPIRY`.

A rejected order is recorded with an order id, has no financial effect and never enters the book. A refused cancel (`ORDER_NOT_FOUND`, `ORDER_NOT_CANCELLABLE`) records nothing.

## Idempotency

- Every submit, cancel and deposit carries a key, scoped to the account.
- The record (key, request fingerprint, outcome) is written in the same log batch as the effects.
- Same key and request: the original outcome is returned with `duplicate: true`, including an original rejection.
- Same key, different request: refused (`DUPLICATE_REQUEST`).
- A refused cancel is not recorded, so retrying it evaluates again.
- `clientOrderId`, if given, must be unique among the account's accepted orders.
