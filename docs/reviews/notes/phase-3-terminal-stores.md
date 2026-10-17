# Phase 3 review notes: terminal path (3.3) and stores (3.4)

Reviewer: DeepSeek, read-only pass. Date: 2026-10-17. Branch: `main`.
Playbook: `docs/reviews/2026-10-16-deepseek-review-playbook.md`.

Scope: Phase 3.3 (`controlplane/terminals/*`, `worker/session`, `worker/pty`)
and Phase 3.4 (`controlplane/store/*`, migrations). Findings are written in
the Phase 8 format. Nothing here changes code.

Findings are marked **Verified** (reproduced by a command, test or run) or
**Reasoned** (read from code; what would prove it is stated). Appendix A
items are not re-reported.

---

## Terminal path (3.3)

### T-01 · Medium · Reasoned · terminal path — a snapshot larger than the fixed 32 MiB viewer budget is undeliverable (drop → reconnect → drop)

**Where:** `go/internal/controlplane/terminals/hub.go:13-19` (`viewerQueueBytes
= 32 << 20`), `hub.go:200-214` (`enqueue`), `hub.go:132-144`/`148-167`
(`Broadcast`/`sendTo`), `hub.go:189-195` (`drop`); snapshot production at
`go/internal/worker/session/session.go:592-624` (`emitSnapshot`, 32 KiB
frames), `session.go:44` (`maxChunk`).

**What:** `viewerQueueBytes` is a per-viewer byte budget that is meant to hold
"a whole snapshot with room for live output behind it" (comment at
`hub.go:13-19`), but the snapshot size it must hold is not bounded by any
constant: it is `RO_SNAPSHOT_LINES` lines of `tmux capture-pane -e` output,
and `RO_SNAPSHOT_LINES` defaults to `RO_TMUX_HISTORY_LIMIT` = 50000 with no
upper bound (`go/internal/worker/daemon/daemon.go:68-70`, `.env.example:68-71`).

**How it fails:** A tab opens on a session whose scrollback captures to more
than 32 MiB. The worker feeds the snapshot to the control plane in 32 KiB
frames at memory speed while the browser drains the same frames at network
speed; the per-viewer queue accumulates the un-drained remainder. Once
`v.queued + len(f) > viewerQueueBytes` (`hub.go:202`), `enqueue` returns
false, and `sendTo`/`Broadcast` call `drop`, which removes the viewer and
closes the socket with `StatusTryAgainLater` ("viewer too slow; reconnect",
`hub.go:194`). The browser reconnects (the documented behaviour), the worker
sends a fresh snapshot, and the drop repeats: an unbounded reconnect loop
that never renders, plus repeated large transfers. The same happens for any
snapshot large enough that the browser cannot drain 32 MiB during the burst,
so lowering the effective budget (slow link, high `RO_SNAPSHOT_LINES`) brings
it within reach.

**Evidence:** Arithmetic from the code: a snapshot of N bytes is queued as
`ceil(N / 32768)` frames; the queue grows whenever the writer drains slower
than the worker feeds, and `enqueue` fails as soon as the outstanding total
passes `32 << 20 = 33 554 432` bytes. D-013 itself says a 50,000-line snapshot
"can be several megabytes" (`docs/context/DECISIONS.md:203-205`), and the
comment at `hub.go:15` asserts the budget "holds a whole snapshot" without any
bound tying the two numbers together. Not reproduced end to end here (needs a
slow WebSocket reader plus a >32 MiB capture); the mechanism is `hub.go:202`.

**Fix direction:** Derive the budget from the snapshot bound
(`viewerQueueBytes >= maxSnapshotBytes + liveHeadroom`), cap
`RO_SNAPSHOT_LINES` (or the capture size) at startup, or re-snapshot
incrementally instead of dropping. Owner: Claude Code.

### T-02 · Question (not a finding) — snapshot bytes are rewritten `\n` → `\r\n`

**Where:** `go/internal/worker/pty/tmux.go:100-108` (`Capture`).

`Capture` replaces every `\n` with `\r\n` and drops the trailing newline
before the snapshot is sent. Live output is passed through unchanged (this is
tested), but the snapshot path is a transform of pane contents, not a copy of
the byte stream that was printed. It is deliberate and documented
(`tmux.go:92-99`), and `capture-pane -p` output is a tmux re-render rather
than the original bytes, so it does not obviously violate "bytes travel end to
end unchanged" (`AGENTS.md`). It is listed as a question because a strict
reading of the hard rule might call it a violation; the owner should confirm
that "unchanged" applies to the live pty stream only.

### Checked and cleared (terminal path)

- **Fuzz (`wire.go` `DecodeClient`).** Ran a scratch `FuzzDecodeClient` via a
  Go `-overlay` (no repo file touched): `120s`, `1 555 129` execs, no crash,
  `PASS`, `ok ... 120.243s`. Covers truncated/empty/oversized frames, unknown
  tags and non-5-byte resizes (`wire.go:95-114`).
- **No terminal byte parsing / no input persistence.** `RecordInput` stores
  only `{"bytes": n}` (`terminals/service.go:142-151`); `bridge.go:278-324`
  splits input into ≤32 KiB chunks and logs only session id and counts;
  `stream.go` logs no frame contents. No code path stores or logs input bytes.
- **Input-buffer aliasing.** `DecodeClient` returns `Data: frame[1:]`
  (`wire.go:92,101`), an alias of the frame. The frame comes from
  `conn.Read` (`stream.go:136,194`), which in `coder/websocket@v1.8.15`
  returns a freshly allocated slice via `io.ReadAll` (`read.go:41-49`), so the
  buffer is not reused across reads and the async split/send in `bridge.Input`
  is safe. Worker→CP (`workerws.Read`) and CP→worker (`proto`) both copy.
- **Worker output buffer reuse.** `pump` clones the read buffer before
  publishing (`session.go:374-385`); `emitSnapshot` only re-slices the capture
  and never mutates it.
- **tmux argument construction.** `pty/tmux.go` builds argv slices
  (`[]string{"tmux", ...}`) for `exec.CommandContext`; no shell is used, and
  the session name and workspace dir are passed as single arguments
  (`tmux.go:32-63,100-103`). No injection path found.
- **Hub lock order / deadlock.** Broadcast path is `Hub.mu → viewer.qmu`
  (`hub.go:132-167,200-214`); the writer releases `qmu` before taking `Hub.mu`
  in `remove` (`hub.go:97-111,115-129`). No cycle.
- **Backpressure is bounded.** A slow viewer cannot stall the worker: sends
  never block, the per-viewer queue is byte-capped, and an over-budget viewer
  is dropped and closed on its own goroutine (`hub.go:88-112,189-195`).
  Dropping live output on the worker side advances `seq` so the tab sees a gap
  and resyncs (`session.go:410-414`; `apps/web/lib/terminal-stream.ts`
  "output" case → resync).
- **Multi-viewer ordering / resync.** Snapshot goes to exactly one viewer
  (`bridge.go:142-148`); the worker holds live output while any attach is in
  progress and flushes it after the final snapshot frame (`session.go:551-590,
  592-624`), so a joiner sees snapshot then output. Reconnect re-attaches at
  the viewer's last size (`bridge.go:114-130`).

---

## Stores (3.4)

### Tenant-isolation query inventory

"Scoped" means the SQL itself restricts rows to the caller's `account_id`.
"Gated" means the store query is not scoped but every production caller first
resolves ownership (`terminals.Service.checkOwner`, or the worker id from an
authenticated connection). Only the control plane imports `pgx`
(`package postgres`); no worker/CLI package does.

| Query (postgres) | File:line | Scoped? |
|---|---|---|
| `ListWorkers` | `postgres/postgres.go:141` | yes — `ownedBy("1")` |
| `GetWorker` | `postgres/postgres.go:151` | yes — `ownedBy("2")` |
| `latestSessionJoin` | `postgres/postgres.go:131` | yes — correlated on `w.id` |
| `GetTerminalSession` | `postgres/postgres.go:186` | no — by id; gated by `checkOwner` (`terminals/service.go:176-195`) |
| `ListTerminalSessions` | `postgres/postgres.go:199` | no — by `worker_id`; gated by `ListOwned`/`checkOwner` |
| `ListEvents` | `postgres/postgres.go:165` | no — by subject; **test-only caller** |
| `GetAccount`, `GetAccountByEmail` | `postgres/auth.go:20,25` | account is the tenant root; legitimate |
| `GetLiveLoginSessionByHash` | `postgres/auth.go:41` | by token hash (auth path) |
| `GetLiveWorkerCredentialByHash` | `postgres/auth.go:50` | by secret hash (auth path) |
| `CountAccounts`, `LockAccounts` | `postgres/auth.go:30,56` | no scope by design (setup/admin) |
| `GetAccountForUpdate`, `SetPasswordHash`, `TouchLogin` | `postgres/auth.go:69,81,86` | by account id (caller resolved from session) |
| `Insert/Touch/RevokeLoginSession` | `postgres/auth.go:91,99,104` | by id |
| `RevokeLoginSessions` | `postgres/auth.go:109` | yes — `account_id = $1` |
| `UseJoinCode` | `postgres/auth.go:128` | by code hash (secret) |
| `ClaimWorker` | `postgres/auth.go:137` | checks `account_id IS NULL OR = $2` |
| `RevokeWorkerCredentials` | `postgres/auth.go:157` | no — by worker id; caller `workers.Service.Revoke` gates with `Get` first (`workers/join.go:172-175`) |
| tx worker/session/terminal/event writes | `postgres.go:309-463` | by id; callers use the authenticated worker id |

No browser route reaches an unscoped terminal/event query without a
`checkOwner`/`Get` step: `GET /api/v1/workers/{id}/sessions` →
`ListForWorker` → `ListOwned` (`routes.go:52-63`); `GET
/api/v1/sessions/{id}/stream` → `GetOwned` before upgrade
(`stream.go:59-70`). `WorkerOf` and `ListEvents` have no production caller.
The `""`-account wildcard in `ownedBy` (`postgres.go:138`) is refused before
the store in every service (`terminals/service.go:189-195`,
`workers/service.go:284-306`).

### S-01 · Low · Verified · stores — memory and Postgres disagree on `LatestSession` when sessions are not inserted in `started_at` order; the `storetest` contract does not cover it

**Where:** `go/internal/controlplane/store/memory/memory.go:109-118`
(`record` picks the last session in insertion order) vs
`go/internal/controlplane/store/postgres/postgres.go:131-135`
(`latestSessionJoin`: `ORDER BY ws.started_at DESC, ws.id DESC`); contract gap
in `go/internal/controlplane/store/storetest/storetest.go:104-146`
(`testOneOpenSession` inserts sessions with increasing `started_at` only).

**What:** `LatestSession` drives the worker's derived status
(`workers/service.go:314-315`). The Postgres implementation picks the row with
the greatest `started_at` (tie-broken by id); the memory implementation picks
the row inserted last, regardless of `started_at`.

**How it fails:** Two sessions for one worker are inserted so the later
insert has an earlier `started_at` — for example the loopback/VM clock steps
backward (NTP) between two worker connections. The store contract passes on
both stores (it never produces that order), but at runtime Postgres reports
the earlier session (typically the ended one, `Status` offline) while memory
reports the later-inserted session (the live one). A memory-backed server and
a Postgres-backed server then show different worker status for the same data.

**Evidence:** Scratch test (`/tmp/opencode/zz_order_test.go`, run via
`-overlay`, not committed), worker with session A at `t0` ended, then session
B at `t0-1min` open:
```
MEMORY latest = wsess_...y1 (open=true);   postgres SQL would pick wsess_...bad
POSTGRES latest = wsess_...b2e (ended, id=wsess_...b2e)
```
Memory returned the open, later-inserted session; Postgres returned the earlier
`started_at` ended session. Same input, different `LatestSession`.

**Fix direction:** Make `record` mimic the SQL ordering (scan for max
`(StartedAt, ID)` instead of last-inserted), or add an out-of-order case to
`testOneOpenSession` so the contract fails on the current memory store. Owner:
Claude Code.

### S-02 · Low · Reasoned · stores — memory keeps sub-microsecond session times that Postgres truncates; the contract sidesteps it with whole seconds

**Where:** `memory/memory.go:190-239` (`InsertSession`, `RecordHeartbeat`,
`EndSession` store times as given) vs `postgres/postgres.go:352-385` and the
`timestamptz` round trip; the contract avoids the difference on purpose
(`storetest/storetest.go:43-44`: "Postgres stores microseconds; use whole
seconds so values round-trip exactly"). `EnsureTerminalSession` /
`EndTerminalSession` in memory *do* normalise (`memory.go:263-282` `pgTime`),
so the two store methods are internally inconsistent.

**What:** A session written through the memory store carries nanosecond
`StartedAt`/`LastHeartbeatAt`/`EndedAt`, while Postgres truncates to the
microsecond on write. Any equality or ordering comparison on those fields can
differ between stores.

**How it fails:** Code that compares a stored heartbeat timestamp to a
nanosecond clock value (rather than with a tolerance) can behave differently
on the two stores; the contract cannot catch it because every test time is
whole-second.

**Evidence:** Read from `memory.go:202` (`t.state.sessions[s.ID] = s`, no
`pgTime`) and `postgres.go:354-356` (`INSERT` into a `timestamptz`). What
would prove it: a contract case that writes a nanosecond time and asserts the
read-back value for both stores.

**Fix direction:** Normalise `StartedAt`/`LastHeartbeatAt`/`EndedAt` with
`pgTime` in the memory `InsertSession`/`RecordHeartbeat`/`EndSession`, and add
a contract case that asserts the normalisation. Owner: Claude Code.

### Checked and cleared (stores)

- **No SQL built with string formatting.** `ownedBy` and column lists are the
  only string concatenation (`postgres.go:124-138,183`); every value is a
  `$n` placeholder (`postgres.go:141-463`, `auth.go:20-177`).
- **Transactions.** Join exchange (`workers/join.go:115-154`), revoke
  (`join.go:177-184`), terminal ensure/exit/input and event append
  (`terminals/service.go:61-77,120-125,147-150`) each run in one `InTx`.
  Concurrent `EnsureTerminalSession` is serialised by
  `pg_advisory_xact_lock` (`postgres.go:398-405`).
- **Only the control plane talks to Postgres.** `go/.golangci.yml` still
  carries `worker-has-no-database` / `domain-is-pure`, and
  `python/pyproject.toml` still bans `psycopg`/`psycopg2`/`asyncpg`/`sqlalchemy`;
  grep for `pgx`/`store` imports confirms only `controlplane` packages. The
  control plane owns the pool; `store.Store` is the only DB interface.

---

## Questions for the owner

1. **T-02**: does "bytes travel end to end unchanged" cover the
   `capture-pane` snapshot transform in `pty/tmux.go:100-108`, or only the
   live pty stream?
2. **Input hot path and Postgres**: `bridge.Input` calls `RecordInput`, a
   store transaction, synchronously in the browser read loop
   (`bridge.go:313,317-324`), with no timeout, on a
   `context.WithoutCancel` context. A slow/contended Postgres delays keystroke
   forwarding for every session. Not filed as a finding (degrades latency, no
   wrong result), but it couples the terminal path to store health.
3. **`viewerQueueBytes` has no configuration knob**; should the snapshot
   budget at least be validated against `RO_SNAPSHOT_LINES` at worker start?

## What was not covered

- No live deployment interaction (production untouched, `ro_prod` never
  opened).
- No end-to-end reproduction of T-01 (needs a slow WebSocket client + >32 MiB
  capture); it is Reasoned with the failure point named.
- Migrations were read for query/constraint context but the state-model
  comparison is Phase 1 work, not repeated here.
- `AppendEvents`/event schema and the auth/account workflows are Phase 3.1
  scope and were only read where 3.4 needed them.
