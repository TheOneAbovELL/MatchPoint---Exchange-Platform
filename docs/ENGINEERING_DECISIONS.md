# Engineering decisions

| Decision | Alternative | Why |
|---|---|---|
| Plan events from a read-only state, then apply | mutate in place and roll back | nothing to undo when a write fails; replay shares the apply path |
| Log events (with resulting facts) | log commands and re-execute | replay does not depend on today's matching code |
| Protobuf for log payloads and RPC | custom binary layout | one schema, field-number versioning; framing and checksums are our own |
| One log record per command | one per event | atomicity from a single checksum |
| Fail closed on any checksum mismatch | truncate at the first bad record | silently dropping committed money movements is worse than downtime |
| Group commit with the state lock held through the sync | sync per command; or release the lock early | measured need (see performance report); holding the lock means nothing non-durable is observable |
| Wait 20x the last snapshot's duration before the next | fixed event interval | a fixed interval cut sustained throughput by about three quarters as the state grew |
| Prices as integer cents with a tick size | scaled ticks per instrument | one money unit everywhere |
| Market order = IOC limit with 5% protection | unbounded sweep | bounded cost makes the reservation exact |
| Cancel the newer order on self-trade | cancel resting; decrement both | simple and predictable |
| Opaque session tokens in the database | JWT | immediate revocation, no signing key |
| `net/http` router and a route table | a web framework | the table also generates the API document |
| Separate market feed and projector | one consumer | market data survives a database outage |
| Net effect per transaction in the projector | statement per event | the first version fell about 17 s behind a 20 s load test |
| Shared gRPC token, no mTLS | certificates | single-host scope; documented risk |
| No Kafka, Kubernetes or second database | — | nothing measured needs them |
| Hand-written state hooks in the web app | a data-fetching or state library | few screens; keeps dependencies small |
| lightweight-charts | Recharts | built for price series, small |
| Native mode beside Compose | Compose only | the system had to be runnable and testable without Docker access |
| Private toolchain unpacked from Ubuntu packages | system-wide installation | no root required |
