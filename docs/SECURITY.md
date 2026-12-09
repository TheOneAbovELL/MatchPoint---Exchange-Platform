# Security

MatchPoint handles only simulated money, but it is written to protect accounts from each other. It has **not** had an independent security review, and a clean dependency scan does not make it secure.

## Controls

| Area | Implementation |
|---|---|
| Passwords | Argon2id (19 MiB, 2 passes), per-password salt, constant-time check, 10–128 characters, bounded concurrency |
| Sessions | random 256-bit opaque tokens, only hashes stored; access 15 min, refresh 7 days |
| Refresh | HttpOnly, SameSite=Strict cookie scoped to `/api/v1/auth`; rotated on every use; reuse revokes the family (10 s grace for two tabs) |
| CSRF | cookie endpoints require a custom header; all other calls use a bearer token held in memory |
| Authorisation | account taken from the session, never from the order body; other users' resources answer 404; admin routes require the admin role |
| Input | strict JSON, size limits, engine re-validates everything |
| SQL | parameterised queries only |
| Rate limiting | per address and per user; falls back to memory without Redis |
| Client address | `X-Real-IP` believed only from configured proxies |
| Engine RPC | shared token compared in constant time; port not published in Compose; refuses to start without a token |
| WebSocket | token in the first message, origin check, per-user and message limits, revocation checked on heartbeat |
| Browser | Content-Security-Policy without inline scripts, nosniff, no framing |
| Errors and logs | no stack traces or internal errors to clients; passwords and tokens are never logged (tested) |
| Secrets | generated into `.env` (git-ignored); none in source |
| Containers | non-root engine, API (distroless) and web; localhost-only published ports |

## Threats considered

| Threat | Mitigation | Test |
|---|---|---|
| Reading or cancelling another user's data | ownership checks in API and engine | `TestCrossAccountAccessIsRefused` |
| Ordering for another account | no account field accepted | same |
| Duplicate or replayed submissions | durable idempotency records | idempotency, concurrency and crash tests |
| Forged WebSocket subscription | only the session's own account | `TestCannotSubscribeToAnotherAccount` |
| Oversized requests | body and message limits | validation and WebSocket tests |
| Stolen refresh token | rotation and family revocation | `TestSessionsRotateAndRevoke` |
| Calling the engine directly | token, unpublished port, its own validation | `TestEngineRejectsCallersWithoutTheToken` |
| Credential guessing | rate limit, uniform failure response | `TestRateLimiting` |
| Unauthorised administration | role check | integration and end-to-end |

## Known risks

- **No TLS.** HTTP, gRPC and database connections are plain text. This is suitable for one machine only. Set `COOKIE_SECURE=true` behind TLS.
- Anyone who obtains the engine token and network access can act for any account.
- Registration reveals whether an email is already registered.
- Rate limits are per address and per user; there is no per-account lockout, and no multi-factor authentication, email verification or password reset.
- Fixed-window rate limiting allows short bursts at window edges.
- The write-ahead log and database are not encrypted at rest.
- The bootstrap administrator password lives in `.env`; changing it there does not change an existing user.

## Scanning

`python infrastructure/scripts/run-tests.py --only dependency-scan` runs `govulncheck` and `npm audit`. Results are in [testing/TEST_RESULTS.md](testing/TEST_RESULTS.md).
