# Persistence and recovery

The engine's data directory holds `wal.log`, up to two `snapshot-<sequence>.snap` files and `LOCK` (an exclusive lock: one writer only).

## Write-ahead log

All integers little endian.

```
file header (16 bytes)    "MPWAL001" | u32 format version | u32 zero
record header (32 bytes)  u32 magic | u16 version | u16 type | u64 first sequence |
                          u32 event count | u32 payload length | u32 payload CRC32C |
                          u32 header CRC32C
payload                   serialised EventBatch (event ids, types, command id)
```

One record is one command's batch, so a command is wholly present or absent. The header has its own checksum so that a damaged length field cannot pass for a short file.

## Durability guarantee

**A command is acknowledged only after `fdatasync` has returned for a log that contains its batch.** Commands queued together share one sync (group commit). This relies on the operating system and storage honouring `fdatasync`.

`MP_ENGINE_DURABILITY=buffered` skips the sync. It exists for benchmarks, and the engine warns when it is on.

If a write or sync fails, the engine does not retry: it discards what it can of the unsynced tail, refuses every operation and waits to be restarted. The caller's outcome is unknown and is resolved by retrying with the same idempotency key.

## Snapshots

```
header (36 bytes)  "MPSNAP01" | u32 version | u64 last sequence | u64 payload length |
                   u32 payload CRC32C | u32 header CRC32C
payload            serialised Snapshot: books in queue order, orders, accounts,
                   positions, reservations, idempotency records, instruments
```

Written to a temporary file, synced, renamed, and the directory synced. The newest two are kept.

Taken when at least `MP_ENGINE_SNAPSHOT_EVERY` (10,000) events have passed **and** twenty times the previous snapshot's duration has elapsed (so over a long run snapshotting takes about 5% of engine time; each snapshot still pauses commands for its whole duration), on graceful shutdown, and on request from the System health screen.

## Recovery

1. Verify the header and checksum of **every** log record and that sequences are contiguous.
2. Refuse if any snapshot is newer than the log (committed records are missing).
3. Load the newest snapshot that passes its checksums; each rejected one is reported.
4. Replay the records after it.
5. Check all invariants.
6. Only then truncate an incomplete tail, if there is one.
7. Report ready. A new, empty directory writes the genesis record instead.

The report (duration, snapshot used, events replayed, bytes discarded, warnings, failure) is available from `GET /api/v1/admin/engine/recovery`.

## What is tolerated and what is not

| On disk | Result |
|---|---|
| File ends inside a header or payload (crash during append) | tail discarded and reported; never acknowledged |
| All-zero tail | discarded |
| Checksum mismatch anywhere, including the last record | **recovery fails**; the file is not modified |
| Sequence gap, undecodable record, foreign file | recovery fails |
| Damaged snapshot | skipped with a warning; log replayed |
| Log shorter than a snapshot | recovery fails |
| Leftover `.tmp` snapshot | ignored |

When recovery fails the process stays up, refuses all commands and reports the reason.

## Operator procedure after a failed recovery

1. Stop the engine and copy the whole data directory somewhere safe.
2. `matchpoint-walctl verify <data-dir>` shows the first failing offset or violation; `matchpoint-walctl dump <data-dir>` lists records.
3. Restore the directory from a backup. There is deliberately no command that skips a record.

## Crash scenarios tested

Crash before the write, during it, after the sync, after publishing but before the reply, during snapshot creation; sync failure; truncated, zero-filled and bit-flipped logs; damaged snapshots; retry after restart. See `engine/tests/persistence_test.cpp`, `engine/tests/concurrency_test.cpp` and `tests/resilience`.

These are **process** crashes with fault injection. Power loss was not simulated.
