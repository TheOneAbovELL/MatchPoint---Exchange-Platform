# API reference

The complete request and response schemas are in [`api/openapi.json`](api/openapi.json), generated from the server's own route table and types; a test fails if the committed copy is stale. A rendered view is served at `/swagger`.

## Conventions

- Base path `/api/v1`. JSON only; unknown fields are rejected; bodies are limited to 16 KiB.
- Money is integer cents.
- Authentication: `Authorization: Bearer <access token>`.
- Errors: `{"error":{"code","message","details?"},"requestId"}`. Every response carries `X-Request-ID`.
- Pagination: `?limit=` (1–200, default 50) and `?before=<nextCursor>`, newest first.
- `meta.source` is `engine` (authoritative) or `projection` (may lag; complete up to `asOfSequence`).
- `Idempotency-Key` on commands: generated and echoed if you do not send one.

## Endpoints

| Method and path | Access | Notes |
|---|---|---|
| POST `/auth/register` | public | `email`, `displayName`, `password` (10–128) |
| POST `/auth/login` | public | |
| POST `/auth/refresh` | cookie | requires `X-Requested-With: matchpoint` |
| POST `/auth/logout` | cookie | same header |
| GET `/auth/me` | user | |
| GET `/accounts` | user | own accounts |
| GET `/accounts/{accountId}` | owner | state and valuation |
| GET `/accounts/{accountId}/balances` | owner | |
| GET `/accounts/{accountId}/positions` | owner | |
| GET `/accounts/{accountId}/ledger` | owner | paginated journal |
| POST `/accounts/{accountId}/deposits` | owner | `amount`, at most 1,000,000.00 |
| GET `/instruments`, `/instruments/{symbol}` | user | with last, best bid/ask, volume |
| GET `/instruments/{symbol}/orderbook` | user | `depth` 1–500 |
| POST `/orders` | user | see below |
| GET `/orders` | user | `status` (`OPEN` or a status), `instrument` |
| GET `/orders/{orderId}` | owner | with fills |
| POST `/orders/{orderId}/cancel` | owner | |
| GET `/trades` | user | `scope=mine` (default) or `market` with `instrument` |
| GET `/trades/{tradeId}` | party to it | |
| GET `/portfolio`, `/portfolio/summary`, `/portfolio/performance` | user | |
| GET `/admin/engine/status`, `/metrics`, `/recovery` | admin | |
| POST `/admin/engine/reconcile`, `/snapshot` | admin | |
| POST `/admin/instruments/{symbol}/status` | admin | `ACTIVE` or `HALTED` |

Another user's account, order or trade is answered exactly like a missing one (404).

Outside `/api/v1`: `GET /healthz` (alive), `GET /readyz` (database and engine ready; Redis is reported but optional), `GET /api/openapi.json`. Metrics are on a separate port.

## Submitting an order

```json
POST /api/v1/orders
Idempotency-Key: 7f9c0e2a-…
{"instrument":"ALPHA","side":"BUY","type":"LIMIT","timeInForce":"GTC","limitPrice":10025,"quantity":5}
```

`201` returns `{order, fills, duplicate, sequence}` (`200` for a replayed request). A business rejection returns an error code with the recorded order in `error.details`.

## Error codes

| Code | Status | Meaning |
|---|---:|---|
| `INVALID_REQUEST` | 400 | malformed input |
| `UNAUTHENTICATED`, `INVALID_CREDENTIALS` | 401 | |
| `FORBIDDEN` | 403 | |
| `NOT_FOUND`, `ACCOUNT_NOT_FOUND`, `INSTRUMENT_NOT_FOUND`, `ORDER_NOT_FOUND`, `TRADE_NOT_FOUND` | 404 | |
| `METHOD_NOT_ALLOWED` | 405 | |
| `EMAIL_TAKEN`, `ORDER_NOT_CANCELLABLE`, `DUPLICATE_REQUEST`, `DUPLICATE_CLIENT_ORDER_ID` | 409 | |
| `PAYLOAD_TOO_LARGE` / `UNSUPPORTED_MEDIA_TYPE` | 413 / 415 | |
| `INVALID_ORDER`, `INSUFFICIENT_FUNDS`, `INSUFFICIENT_INVENTORY`, `INSTRUMENT_HALTED`, `NO_LIQUIDITY`, `FOK_NOT_FILLABLE`, `DEPOSIT_LIMIT` | 422 | |
| `RATE_LIMIT_EXCEEDED` | 429 | with `Retry-After` |
| `ENGINE_UNAVAILABLE` | 503 | **outcome unknown**; retry with the same key |
| `SERVICE_UNAVAILABLE` | 503 | a dependency is down |
| `INTERNAL` | 500 | details are only in the server log |

## WebSocket: `/api/v1/ws`

The first message must authenticate (tokens are never put in the URL):

```json
{"op":"auth","token":"…"}
{"op":"subscribe","channel":"orderbook","instrument":"ALPHA"}
{"op":"subscribe","channel":"trades","instrument":"ALPHA"}
{"op":"subscribe","channel":"account"}
{"op":"resync","instrument":"ALPHA"}
{"op":"unsubscribe","channel":"trades","instrument":"ALPHA"}
{"op":"ping"}
```

Message types are listed in the [event model](EVENT_MODEL.md). `connection.status` states: `authenticated`, `subscribed`, `unsubscribed`, `pong`, `error`, `engine_unavailable`, `resync`.

| Limit | Value |
|---|---|
| Authentication deadline | 5 s |
| Inbound message | 4,096 bytes |
| Inbound rate | 60 per 10 s |
| Connections | 8 per user, 2,000 total |
| Subscriptions | 16 book or trade subscriptions |
| Outbound queue | 512 messages, then disconnect |
| Heartbeat | 20 s, also checks that the session is not revoked |

Close codes: 4001 authentication failed, expired or revoked; 1013 slow consumer or connection limit; 1008 too many messages; 1009 message too large; 1001 shutdown. Send `auth` again with a new token to extend a connection.

## Rate limits (defaults)

Authentication 30/min per address; all requests 3,000/min per address; commands 600/min per user.
