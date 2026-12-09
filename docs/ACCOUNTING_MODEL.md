# Accounting model

## Double entry

Balances are kept per `(account, asset, bucket)`: asset is `CASH` or an instrument symbol, bucket is `AVAILABLE` or `RESERVED`. They change **only** through postings attached to events, and the postings of one event sum to zero for every asset.

Deposits come from a `SYSTEM` account, the only one allowed to be negative. So for every asset, the sum over all accounts is always zero.

## Postings

L is an order's limit price (for market orders, the protection price), p the execution price, q a quantity.

| Event | Postings |
|---|---|
| Cash grant or deposit X | SYSTEM CASH −X; account CASH available +X |
| Inventory grant q | SYSTEM units −q; account units available +q |
| Buy accepted | CASH available −L·Q; CASH reserved +L·Q |
| Sell accepted | units available −Q; units reserved +Q |
| Trade q at p | buyer CASH reserved −p·q; seller CASH available +p·q; seller units reserved −q; buyer units available +q |
| Price improvement (buyer, L > p) | buyer CASH reserved −(L−p)·q; available +(L−p)·q |
| Cancel or expiry with r unfilled | buy: CASH reserved −L·r, available +L·r; sell: units reserved −r, available +r |

A rejected order has no postings. No fees are simulated.

## Cost and profit

Per `(account, instrument)` the engine keeps a cost basis and realised P/L. Quantity held is the inventory balance (available + reserved).

- Buy: `basis += p·q`
- Sell: `removed = basis·q / held` (integer division; selling the whole holding removes the whole basis), `realised += p·q − removed`, `basis −= removed`
- Granted inventory enters at the instrument's reference price.

Rounding therefore never leaves a basis on an empty position.

## Valuation (display only)

Mark price is the last trade, or the reference price before the first trade. `market value = held × mark`; `unrealised = market value − basis`; average price is basis / held rounded to the nearest cent.

## Invariants

Checked by `State::check_invariants()` after recovery, on request (`Reconcile`), and after every command in the engine tests:

1. No negative available or reserved balance except SYSTEM.
2. Every asset sums to zero across all accounts.
3. Reserved cash equals `Σ L·remaining` of the account's open buys; reserved units equal `Σ remaining` of its open sells.
4. `filled + remaining = quantity`; filled orders have nothing remaining; rejected orders have no fills.
5. Every open order is in its price level, in time order; closed orders are in none; level totals match; no book is crossed.
6. No cost basis without a holding.

The database has its own checks (`POST /api/v1/admin/engine/reconcile`): every journal sequence balances per asset; balances equal the sum of journal entries; each order's filled quantity equals its trades; reserved balances equal what open orders require.
