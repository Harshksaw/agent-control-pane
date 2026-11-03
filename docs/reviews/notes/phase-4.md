# Phase 4 notes: supervised-runs code that is not on `main`

Date: 2026-10-17. Reviewer: DeepSeek (read-only, per the playbook).
Scope: `runs/land-a2-a5`, `runs/a6-with-a5-fix`, `runs/a8-service`, against
`docs/architecture/failure-model.md` F1–F12 and the spec
`docs/superpowers/specs/2026-10-15-supervised-runs-design.md`.

How this was done (read-only, nothing committed):

- `git worktree add /tmp/opencode/ro-review-land runs/land-a2-a5`,
  `/tmp/opencode/ro-review-main` (detached `main`),
  `/tmp/opencode/ro-review-a6 runs/a6-with-a5-fix`,
  `/tmp/opencode/ro-review-a8 runs/a8-service` (local tip `b5585ce`). The
  main checkout's branch was never switched.
- `cd go && go test -race -count=3 ./...` on `runs/land-a2-a5`: **FAIL** –
  one data race in the gateway package; every other package passed. Log:
  `/tmp/opencode/land-test.log`.
- The race is **pre-existing on `main`**, not introduced here (see P4-06).
- `go build ./internal/controlplane/...` on `runs/a8-service`: passes;
  `go test ./internal/controlplane/runs/...`: **build fails** (see P4-02).
- The A5/A6 worker code in `runs/a6-with-a5-fix` is byte-identical to the
  same files in `runs/land-a2-a5` (only a comment differs in
  `acpclient.go`), so every A5/A6 finding below applies to both branches.

Branch facts:

| Branch | Contents | Off `main` |
|---|---|---|
| `runs/land-a2-a5` | A2, A3, A4, A5 (and A6 via merge `a30d2d6`) | 19 commits |
| `runs/a6-with-a5-fix` | A5 + A6 + the mode-pin fix `69fb016` | 4 commits; no A2/A3/A4 store |
| `runs/a8-service` | `go/internal/controlplane/runs/` (+ `events` change); tip is a WIP save | 1 commit over `origin/runs/a8-service` |

The mode-pin fix (`69fb016`, "Don't judge mode reports before the pin is
set") is present in `runs/land-a2-a5` too: `modeReported` returns early when
the pin is not set (`go/internal/worker/executor/acpclient.go:138-141`), and
`pinMode` checks the agent's own answer
(`go/internal/worker/executor/execution.go:429-457`). It is correct.

## Known findings re-checked

Status: **open** (still present), **fixed**, or **wrong** (record is wrong).

| # | Finding (from 16 Oct) | Status | Where on `runs/land-a2-a5` |
|---|---|---|---|
| A2-1 | Symlinks not resolved in `inWorktree`; an edit through a committed symlink is allowed under `ask` | **fixed** (A7) | The pure policy still compares paths as written; every real permission request is decided through `executor.Classify`, which resolves the worktree and each path on the host first (D-042; `go/internal/worker/executor/approvals.go`). Tested on a real tool call: `TestPolicyFollowsCommittedSymlinksAndAsksForPathlessReads` |
| A2-2 | `Accepted` does not carry the accepting instance, so a restarted worker gets writer rights instead of recovery | **fixed** | `go/internal/domain/execution/execution.go:130` (instance comes from the connection); `CheckSender` refuses another instance `execution.go:192-202`; tested `store/storetest/runs.go:292,545-585` |
| A2-3 | Path-less reads are allowed | **fixed** (D-042, A7) | `Classify` sends a read or search with no path to a person (`policy.go`, `len(c.Paths) > 0`); on real tool calls through `executor.Classify` since A7, same test |
| A2-4 | `Admit` does not bound a gap's end; a huge one wraps `last` | **open · Verified** | `go/internal/domain/execution/seq.go:48-57` |
| A3-1 | An approval can be stored as decided by another tenant's account, or inserted already decided | **open** (store); mitigated in A8 | `store/postgres/runs.go:249-259` (no check that `r` is pending or that `DecidedBy.AccountID` is the run's owner) |
| A3-2 | Execution and approval reads are not scoped to an account | **open** (store); mitigated in A8 | `store/store.go:82-90`; `store/postgres/runs.go:45-71` (`GetExecution`/`ListExecutions`/`GetApprovalRequest`/`ListApprovalRequests` take no account) |
| A3-3 | Lock order: execution, then session | **open** (latent) | `store/postgres/runs.go:149` (`executions FOR UPDATE`) then `:158` (`worker_sessions FOR SHARE`) |
| A4-1 | A refused worker's backoff grows to ~65 s, not 30 s | **open** | `go/internal/worker/connection/connection.go:119-146`; `gateway/gateway.go:40-43` |
| A4-2 | An old binary that is refused exits instead of retrying | **open** | `go/cmd/ro-worker/main.go:46-51` (exit 1; systemd restarts it, `infra/deploy/systemd/ro-worker.service:10-11`) |
| A5-1 | A failed write can cut off fsynced, sent events, so their seqs are reused | **open** | `go/internal/worker/executor/buffer.go:159-185`, `:105-132` |
| A5-2 | Ended executions keep a file handle and a goroutine forever | **open** | `go/internal/worker/executor/executor.go:406-423`, `:210-228` |
| A5-3 | An unknown policy runs Codex as `workspace-write` | **open** | `go/internal/worker/agents/acp.go:43-48` |
| A5-4 | `SSH_AUTH_SOCK` and `GH_TOKEN` reach the agent | **open** | `go/internal/worker/executor/executor.go:488-502` |
| #41-1 | A recovery end report says `verified` when the stop was not confirmed (F5) | **fixed** | `go/internal/worker/executor/executor.go:271-274` (unverified ⇒ not reported / silent) |
| #41-2 | Nothing keeps the agent away from the host's git/`gh` credentials | **open** | same as A5-4 |

Notes on the two "fixed" rows:

- A2-2 is fixed *on the wire's terms*: the dispatch/accept message still does
  not carry an instance, but the store fills `Execution.InstanceID` from the
  reporting connection (`Reporter.InstanceID`), never from the message
  (`store/memory/runs.go:177`, `store/postgres/runs.go:169`), and
  `CheckSender` refuses a different instance except for one recovery end
  report. The contract test asserts both. So the old concern no longer holds.
- #41-1 is fixed in the A5/A6 code on this branch: `recover` sets
  `TerminationVerified` only when the containment verified, or when the boot
  id changed; an unverified recovery is recorded silently and never sent
  (`finish(x, end, true)`).

The A2-4 wrap is **Verified**: a scratch unit test (created and deleted under
the land worktree) showed `Admit(0, 1, &SeqRange{1, MaxUint64-1})` returns
`AdmitNext` with `To = 18446744073709551614`; a following real event at
seq 2 is then `AdmitRepeat`, and `Admit(MaxUint64-1, MaxUint64)` leaves
`last = MaxUint64` so `last + 1` wraps to 0 and no later event can ever be
`AdmitNext`. Secondary effect (Reasoned): the store writes
`int64(e.LastContiguousSeq)` (`store/postgres/runs.go:123,142`) against
`CHECK (last_contiguous_seq >= 0)`
(`migrations/00004_runs.sql:53`), so a seq above `MaxInt64` becomes a
negative int64 and the write is rejected.

## New findings

### P4-01 · High · Verified · migration / hard rule

**Where:** `go/internal/controlplane/store/postgres/migrations/00004_runs.sql:14,43,85`
**What:** The migration creates `agent_runs`, `executions` and
`approval_requests`, entities the state model still lists as not approved.
**How it fails:** `docs/architecture/state-model.md:92-94` says
"Proposed: supervised runs (awaiting the owner's approval) … Not approved. No
migration may add these tables until the owner approves this section." The
migration file's own header repeats it ("this migration must not merge before
the owner approves that section"). `AGENTS.md` makes it a hard rule ("No
table is added for an entity until state-model.md approves it"). Merging
`runs/land-a2-a5` applies all three tables, plus `events.subject_seq`.
**Evidence:** the two file headers above; `state-model.md:94`; the `CREATE
TABLE` statements at the cited lines.
**Fix direction:** keep this branch unmerged until A1 (the owner approves the
state-model section and records the D-0xx entries). Owner: Claude Code.

### P4-02 · High · Verified · a8 test build

**Where:** `go/internal/controlplane/runs/fixture_test.go:85,87,108`
**What:** The `runs/a8-service` package's own tests do not compile.
**How it fails:** `cd go && go test ./internal/controlplane/runs/...` →
`undefined: execExecution` (twice) and `declared and not used: ctx`. So the
WIP's tests cannot run at all; its production code does build
(`go build ./internal/controlplane/...` passes).
**Evidence:** the test output above, from the `ro-review-a8` worktree.
**Fix direction:** the WIP needs `execExecution` renamed to
`execution.Execution` (or defined) and the unused `ctx` removed. Owner:
Claude Code. This is a save point, so it may already be in flight.

### P4-03 · Medium · Reasoned · failure model F1/F4 (worker replay)

**Where:** `go/internal/worker/executor/executor.go:381-440` (`Resume`,
`Held`, `EndAcked`), `connection.go:80-85` (`Hooks`)
**What:** The worker side of the design §4 reconnect sequence is not
implemented anywhere on `runs/land-a2-a5` (or on `runs/a8-service`): nothing
sends `HeldExecutions` on connect, and nothing consumes
`HeldExecutionsReply` / `ExecutionEventsAck`.
**How it fails:** On reconnect (F1/F2), the design says events are replayed
from `last_contiguous_seq + 1` and pending dispatches/cancels are re-sent.
`Executor.Resume`, `Held` and `EndAcked` exist but have no caller outside
tests (`grep` for `SendEvent|SendEnded|\.Held()|\.Resume(|EndAcked(` finds no
non-test caller). If the executor is ever wired (the plan intends
`daemon.Config.Executions`, `executor.go:20-28`), a worker that reconnects
will resume the ACP session but will not tell the control plane which
executions it holds, so buffered events stop at the ack boundary and never
replay; a recovery end report (F4/F12) can never be sent because no
`HeldExecutions` is sent to trigger `answerHeld`.
**Evidence:** `grep -rln HeldExecutions go/` on both branches matches only
generated code, the gateway/workerws contract tests and the A8
`runs` package; the executor never builds one. `Sender` is only implemented
by `discard{}` (`executor.go:504-507`) and by test doubles.
**Fix direction:** assign the worker-side reconnect sender explicitly in the
plan (it is currently implied only by A8's "reconnect sequence"), then wire
`Held`/`Resume`/`EndAcked` to it. Owner: Claude Code.

### P4-04 · Medium · Reasoned · store tenant footgun

**Where:** `store/postgres/runs.go:24-37`; `store/memory/runs.go:22`
**What:** An empty `accountID` is a wildcard, not "no match".
**How it fails:** `GetAgentRun`/`ListAgentRuns` are
`WHERE id = $1 AND ($2 = '' OR account_id = $2)` and
`WHERE $1 = '' OR account_id = $1`. A caller that passes an empty account
string (an unauthenticated context, a typo, a future route that forgets the
guard) sees every tenant's runs rather than none. On this branch there is no
service layer to keep callers honest; the interface comment even documents
the wildcard (`store/store.go:75-81`). The A8 service guards each HTTP entry
with `accountID == ""` → `ErrNotFound` (`runs/routes.go:431-434`,
`runs/service.go:320,381,487,578,614,636,664`), but its internal calls
deliberately use `""` (`runs/service.go:148,154,210,229`;
`runs/worker.go:130,149,183,327,483`) because they are system context.
**Evidence:** the two SQL predicates above; the guards above.
**Fix direction:** prefer an explicit "all tenants" sentinel (or a separate
system method) over `""`; keep HTTP paths unable to reach the system variant.
Owner: Claude Code.

### P4-05 · Low · Reasoned · a8 reconnect reply

**Where:** `go/internal/controlplane/runs/worker.go:179-192`
**What:** `answerHeld` sends the `HeldExecutionsReply`, then dispatches,
cancels and approval decisions. The reply itself is not retried if `Send`
fails; only a database failure is retried (`worker.go:56-61,83-100`).
**How it fails:** If the worker's connection drops between the reply being
queued and written (or the queue is full, `registry.go:241-255`), the worker
gets no answer for the executions it listed. The control plane keeps the
executions tracked (`holds`), but the worker's own "held" state never
reconciles until its *next* `HeldExecutions` (a later reconnect). A run the
worker is actually holding can be shown unreachable and, once past deadline
+ grace, recorded `lost` until the worker reports again.
**Evidence:** code path above; `Send` returns the error, and `answerHeld`
returns nil for send failures (only `s.send` logs).
**Fix direction:** put the reply on the same retry map as the rest of
`answerHeld`, or re-answer on the next heartbeat/Check round. Owner: Claude
Code. (Only reachable once A8/A9 is wired.)

### P4-06 · Medium · Verified · gateway (pre-existing on `main`, not this branch)

**Where:** `go/internal/controlplane/workers/gateway/gateway.go:158` and
`:181` (on `main`: `:110` and `:133`)
**What:** `h.conns.Add(1)` in `ServeHTTP` races `h.conns.Wait()` in `Drain`.
**How it fails:** In `TestConnectingNeedsALiveCredential` (and under
`-count` repetition), `Drain` starts `Wait()` while a new connection is being
accepted, which `sync.WaitGroup` forbids ("WaitGroup misuse: Add called
concurrently with Wait"). It tripped `go test -race` on `runs/land-a2-a5`
(2 failures in 15 runs) **and on `main`** with the identical pattern.
**Evidence:** logs `/tmp/opencode/land-test.log`,
`/tmp/opencode/land-race50.log`, `/tmp/opencode/main-race.log`; line numbers
on `main` above.
**Fix direction:** count connections with a `sync.Mutex`-guarded counter and
a condition/broadcast, or gate `Add` with the same mutex `Drain` takes. Not
this branch's regression, but it means the branch cannot claim a green
`-race` run. Owner: Claude Code.

## F1–F12 handling map (on `runs/land-a2-a5`)

"Reachable" means a production code path can reach it. On this branch the
whole feature is **inert**: `gateway.WithExecutions` has no caller, no
control-plane service exists, and `daemon.Config.Executions` is always nil
("Nil until the executor exists", `worker/daemon/daemon.go:51-54`, and
`cmd/ro-worker` never sets it), so no worker advertises `managed_runs`. Much
of the model is therefore correct-but-dead code.

| Failure | Where the handling is | State |
|---|---|---|
| F1 CP restarts | worker backoff `connection.go:107-148`; replay needs `Held`/`Resume` (P4-03) and the A8 service (`runs/a8-service`), neither wired | **partial, unreachable** |
| F2 brief blip | same as F1; "unreachable" only after 2 min, in the A8 service (`runs/liveness.go:136-144`), not on this branch | **partial, unreachable** |
| F3 unreachable → lost | domain `MarkLost` (`execution.go:232-240`), store `MarkExecutionLost` (`postgres/runs.go:190-201`); the timer/grace logic is A8-only (`runs/service.go:220-257`) | **domain/store yes, driver absent** |
| F4 worker dies/restarts | executor `recover` (`executor.go:238-285`) with machine/boot checks and one recovery end report; but no sender (P4-03) | **logic yes, unreachable** |
| F5 agent ignores cancel | `stop.go` + `supervisor` scope stop, verification and unverified reporting (`stop.go:71-131`, `scope_linux.go`); tested | **implemented, unreachable** |
| F6 limit reached | clean path timer `execution.go:291`; backstop `RuntimeMaxSec` `execution.go:281`, `scope_linux.go:78-86` | **implemented, unreachable** |
| F7 approval never answered | A7 not done: executor answers every request with `DenyAll` (`acpclient.go:211-223`); `Policy.Classify` is implemented but never called | **not implemented** |
| F8 duplicate/stale message | store `Admit` + integrity errors + connection/instance fence (`store/runs.go:71-131`, `execution.go:177-218`); contract-tested | **implemented** |
| F9 buffer fills | `buffer.go` compaction into gaps, fsync-before-send; tested | **implemented** |
| F10 database fails | A8 only (`retryHeld`, heartbeats need no DB); not on this branch | **A8 only** |
| F11 revoke mid-run | gateway closes + `registry.Disconnect` (`gateway.go:296-322`, `registry.go:228-235`); executor `Shutdown(StopRevoked)` exists (`stop.go:155-168`) but is not wired; "record a cancel intent first" is A8 `CancelWorkerRuns` (`runs/service.go:425-437`), uncalled | **partial, unreachable** |
| F12 one identity, two machines | gateway/registry refuse a second instance (`registry.go:147-167`), instance recorded and recovery end report fenced (`execution.go:177-218`); tested. Executor machine/boot checks present. Missing: the recovery report sender (P4-03) | **gateway yes, worker sender absent** |

## Is `runs/land-a2-a5` safe to open as a PR?

**No, not as-is.**

1. It carries `00004_runs.sql`, which adds tables the state model explicitly
   forbids until the owner approves (P4-01, hard rule). A1 is unchecked in
   the plan.
2. Its `-race` suite is red because of a pre-existing gateway race (P4-06);
   the branch cannot claim a green run without fixing or exempting it.
3. The feature is inert and the design's own reconnect path is only half
   present (P4-03), so merging it would land a large amount of dead code with
   an unapproved schema and no end-to-end behaviour.

If the intent is to *park* the work, keep it on a branch. If a PR is wanted
to make the work reviewable, it should not include the migration (or should
be explicitly blocked on A1) and should say the feature is not wired.

`runs/a6-with-a5-fix` is the smallest useful slice (A5+A6 + mode-pin, no
A2/A3/A4 store), but it shares the A5 findings and the same dead-code/inert
status; it needs A2/A3 to build a run. `runs/a8-service` is an unfinished WIP
whose tests do not compile (P4-02).

## Questions for the owner

- Is the worker side of the design §4 reconnect sequence (sending
  `HeldExecutions`, applying the reply) assigned to a task? It is not in the
  plan text and is absent from every branch reviewed.
- Should `Account`-scoped store reads take an explicit "system" flag rather
  than `""` meaning "all tenants" (P4-04)?
- Phase 4 step 3 asked for `go test -race -count=3 ./...`; the only failure
  is a race that also exists on `main`. Do you want it treated as a Phase 3
  finding against `main` instead of a blocker for this branch?

## What was not covered

- `runs/a8-service` is a WIP save: only a read of the package and a build
  check were done; its tests do not compile, so its behaviour is only
  reasoned from code, not exercised.
- No tests were run for `runs/a6-with-a5-fix` separately: its A5/A6 files are
  identical to `runs/land-a2-a5`, which was tested.
- No end-to-end run of a real agent (A0 is unchecked; it spends quota).
- Production was not touched; nothing was restarted or reconfigured.
