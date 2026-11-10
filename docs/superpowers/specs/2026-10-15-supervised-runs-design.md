# Supervised runs: design

**Status (updated 9 Nov): approved 17 Oct as D-021–D-028; the backend is
built** (A0–A10, #48–#187) and off by default (`RO_MANAGED_RUNS`, D-062).
The Run UI (plan B2–B4) is not built. Below is the original proposal text
(15 Oct); where it differs, the decisions win.

~~Status: proposal for the owner's review (15 Oct). Nothing here is
approved or built.~~ It answers the questions in
`docs/research/2026-10-13-managed-run-planning-brief.md`, under D-016's
staging. It proposes the entities in `docs/architecture/state-model.md`
("Proposed: supervised runs") and relies on
`docs/architecture/failure-model.md`.

Facts marked **(spike)** come from the ACP compatibility spike (#40,
`experiments/acp-compatibility/RESULTS.md`). **(VPS)** marks something
checked on this machine on 15 Oct. **(untested)** marks what can't be known
without a real-prompt run, which spends model quota (plan task A0).

This version was revised after an independent high-effort review of the
first draft, which found real problems in fencing, worker death, approvals,
event replay and tamper-evidence. §14 lists what changed.

## 1. Goal

The product paragraph, made concrete: **give an agent a task in a
repository on a machine you own, set a wall-clock ceiling, walk away, come
back to one page that says what it did, what it changed, what it asked
permission for, what it cost and where it stopped.** It is also stoppable
from anywhere, at any moment.

Every part names the fear it kills (`docs/product.md`): **$** runaway
spending, **⚠** irreversible damage, **?** can't tell what happened,
**■** wedged and can't stop it.

### Platforms

v1 promises verified stops on **Linux with systemd** (cgroup v2), with
user lingering on or the worker running as a system service with
delegation. Elsewhere, including macOS, a run works but its stop is
reported as **unverified**, and the UI says so.

### Out of scope for v1

- Several attempts per run, or moving a run to another worker.
- Projects and desired state, drift detection and reconcile loops (the
  older `docs/execution-model.md` proposal). They repeat this loop and come
  after it works once.
- Ops runs (declared verbs, no model). They come later on the same
  machinery.
- Pause, resume and steer. Cancel is the only intervention in v1.
- Hard money ceilings (§9).
- Tamper-evidence (§10).
- A separate bulk channel for diffs (§10).

## 2. The answer to "if ACP talks to the agent, what do we do?"

ACP raises questions; we answer them. It sits only between `ro-worker` and
the agent adapter, on one machine:

```text
browser ──▶ control plane: runs, approvals, leases, audit, review, auth
               │ worker protocol (outbound from the worker, through NAT)
               │   orchestrator.worker.v1 + orchestrator.execution.v1 (new, additive)
               ▼
           ro-worker: executor
               ├─ workspace: git worktree (host) or clone (container) per execution
               ├─ containment: one cgroup per execution (systemd scope / container)
               │    with RuntimeMaxSec = deadline + grace: holds even if ro-worker dies
               ├─ limits and policy: evaluated locally
               ├─ event buffer: seq-numbered, fsync'd, bounded, replayed on reconnect
               └─ ACP client (caelis-labs/acp-go-sdk) ──stdio──▶ claude-agent-acp / codex-acp ──▶ the model
```

A supervised run is a **separate backend** from `TerminalSession`. It never
attaches to a tmux CLI, and terminal bytes stay unparsed and unstored
(D-002, D-013). The same worker can do both.

## 3. Model (Q1–Q4)

Proposed in `state-model.md`: **AgentRun** (what was asked), **Execution**
(one physical attempt, the thing with a worktree and processes), and
**ApprovalRequest**. The run's timeline goes in the existing Event ledger,
which gains a per-subject sequence. Project, Objective, WorkUnit, Lease as
a table, Checkpoint and Artifact as a table are cut, each with a reason.

**Q2: Ownership, lease and late results.** In v1 an Execution has exactly
one possible writer: the worker it was dispatched to. Every report about it
must come from that worker's live credential. So there is nothing to fence
*between* writers, and no lease generation is needed. A retry, when one
exists, is a new Execution with its own id, and the old one's reports
cannot touch it.

What a lease decides in v1 is only **what the page shows**, never what is
true:
- **Last heard:** the control plane keeps a per-execution "last heard" in
  memory. Every worker heartbeat (every 10 s) renews every execution that
  worker holds, so a quiet run waiting on an approval or a long build
  stays fresh.
- **Unreachable, not final:** with no word for 2 minutes the execution
  shows **unreachable**. This is not an outcome: nothing is decided, and
  the run can still finish.
- **Lost:** only after the execution's own deadline plus a grace period
  (default 5 min) plus the stop window does the control plane record
  `lost`, with termination unverified. By then the containment has ended
  the processes even if the worker died (§5). This holds on Linux with
  systemd or in a container. In the labelled process-group fallback it is
  not guaranteed.
- **Late reports are accepted:** if the worker comes back after that, its
  buffered events and its end report are stored and marked
  `received_late`. Its true outcome replaces `lost`, and the timeline
  shows both.

A database outage therefore can't mark connected executions lost: "last
heard" lives in memory, and nothing is final before the deadline.

**Q3: Idempotent dispatch.**
- The execution id is the dispatch id.
- The worker writes, and fsyncs, a record for the execution in its state
  directory *before* it starts any process.
- A repeated dispatch is answered with that record's state: `accepted` (or
  `running`) if it is in progress, `ended` with the end report if it has
  finished. It never starts anything twice.
- On every worker hello, the control plane re-sends `ExecutionDispatch`
  for that worker's executions still `dispatched`, and `ExecutionCancel`
  for those with a pending cancel intent (§4, reconnect).

**Q4: Events.**
- The worker numbers every event per execution (`seq` from 1), appends it
  to its on-disk buffer, **fsyncs**, then sends it.
- The control plane accepts only the next expected seq (`last_contiguous +
  1`) and acknowledges `last_contiguous`. After a reconnect the worker
  resends from there.
- Same execution and seq with identical content is a harmless duplicate.
  Different content is an **integrity error**: logged, shown on the run,
  and never silently dropped.
- When the bounded buffer must drop events (failure model F9), it replaces
  a run of tool-progress events with a single `gap` event that *covers*
  their seq range (`covers: [a, b]`). The control plane advances
  `last_contiguous` past it, so the stream stays contiguous and the
  timeline says what is missing.
- **A gap may overlap what was already accepted.** If an ack was lost, the
  worker may compact events the control plane already stored. Events
  already accepted are kept as they are. The gap applies only to the seqs
  past `last_contiguous`, and the control plane advances to `b`. A gap
  wholly at or below `last_contiguous` is an identical repeat and is
  ignored. Accepted content is never replaced.

## 4. The worker protocol (additive)

New package `orchestrator.execution.v1`. Its messages ride in new fields of
the existing `ControlPlaneMessage` / `WorkerMessage` oneofs, gated by a
`managed_runs` feature in the welcome, the same way `terminal_sessions` is
negotiated. Nothing is renumbered, and no terminal frame changes.

| Direction | Message | Carries |
|---|---|---|
| CP → worker | `ExecutionDispatch` | execution id, run id, attempt, agent_type, workspace (repo path, base ref), task, limits (**wall-clock duration**, token limit), policy, isolation |
| worker → CP | `ExecutionAccepted` / `ExecutionRefused` | the record's state (`accepted`, `running`, `ended` + end report), or why refused (unknown agent, no such repo, isolation or lingering unavailable) |
| worker → CP | `ExecutionEvent` | seq, time, one of: started, tool call (title, kind, status, paths), message summary, usage, approval asked, approval answered, limit reached, gap (`covers`) |
| CP → worker | `ExecutionEventsAck` | `last_contiguous` |
| worker → CP | `ApprovalAsked` | approval id, execution, tool call summary, options, expiry |
| CP → worker | `ApprovalDecision` | approval id, allow once / deny, by whom: an *intent*, applied only if the request is still pending on the worker |
| CP → worker | `ExecutionCancel` | execution id (idempotent) |
| worker → CP | `ExecutionEnded` | outcome, stop reason, termination (verified / unverified + leftover pids), usage, diff summary |

**Only the current connection speaks for a worker.** Execution messages go
through the same gateway routing as terminal messages today (#33):
- a message from a superseded connection is dropped, never applied;
- each `ro-worker` process sends a random `instance_id` in its hello (a new
  field). A hello from the same instance replaces the connection (a
  reconnect). A hello from a different instance is refused while the
  current connection is live, and retries; it gets in once that connection
  ends (goodbye, or the heartbeat timeout after a crash). The state-directory
  lock stops a second process on one host. This stops one on another host,
  for example from a copied state directory (failure model F12);
- each execution records the instance that accepted it, and reports about
  it from any other instance are refused, except one **recovery end
  report**. After a restart on the same machine, the new instance may
  send one `ExecutionEnded` for an execution it verified as ended (it
  stopped the scope, found `Result=timeout`, or saw a new boot), or relay
  unchanged the end an earlier process had recorded (D-064). Identical
  repeats are acknowledged and change nothing. The
  worker's record keeps the accepting host's `machine_id` and `boot_id`
  for that check, so a copied state directory elsewhere reports nothing
  (failure model F4, F12).

That fences an old session without a generation number. A worker whose
credential is revoked can't connect at all.

**Reconnect, in order:**
1. Hello.
2. The worker lists the executions it holds and their `last_seq`.
3. The control plane answers, per execution:
   - `continue` (send events from `last_contiguous + 1`),
   - `cancel` (a pending cancel intent),
   - or `unknown` (the control plane has no such execution).

   It also re-sends dispatches still `dispatched`.
4. An `unknown` execution is stopped by the worker (F5 escalation), and its
   worktree is kept.

**Durations, not deadlines.** The dispatch carries a duration. The worker
times it on its monotonic clock and records the start in its execution
record, so clock skew between machines doesn't matter.

**Diffs ride this socket in v1** (§10), as capped, chunked messages
through the worker's existing outbound queue. They are sent only when the
review page asks. A separate bulk channel comes when a remote worker needs
it.

## 5. Stopping (Q5, Q6) ■

- **Cancel intent** is recorded on the AgentRun at once (idempotent), and
  the API returns. The run shows "stopping" until the worker reports the
  end. A pending intent is re-sent on every reconnect (§4).
- **One cgroup per execution.**
  - **Host isolation:** a systemd scope (`systemd-run --user --scope -p
    RuntimeMaxSec=<duration + grace> -p TimeoutStopSec=5s`). **(VPS)**
    Checked on this machine:
    - stopping a scope killed a `setsid` child that escaped its process
      group;
    - systemd stopped a scope at its `RuntimeMaxSec` with no other process
      involved;
    - a child ignoring SIGTERM was SIGKILLed at `RuntimeMaxSec +
      TimeoutStopSec` (gone by 5 s with 2 s + 2 s).
  - **The hard bound** is therefore *duration + grace + stop window* (5 s).
    `lost` is judged only after that (§3).
  - **Container isolation:** the container's cgroup belongs to the Docker
    daemon, not to the worker's scope, and `--stop-timeout` only sets the
    wait after a stop request. So the deadline goes *inside* the container,
    where it needs no worker: the entrypoint is an init (`tini`) running
    `timeout -k 5s <duration + grace> <adapter>`. When it fires, PID 1
    exits and Docker removes every process in the container. The worker
    still enforces the duration itself for the clean path.
  - **(spike)** Neither ACP SDK's own stop is enough: Coder kills only the
    agent, Caelis its process group. A child outside the group survived
    both.
- **The deadline outlives the worker.** `RuntimeMaxSec` (host) and the
  in-container `timeout` (container) are enforced without `ro-worker`. If the worker is SIGKILLed, OOM-killed, or
  exits 3 after a revoke, every execution still ends at its deadline. This
  is the policy for "the supervisor itself dies" that the spike asked for.
- **Lingering is required for user scopes.** A user's systemd manager, and
  every scope in it, stops when the user's last session ends.
  **(VPS)** Lingering is off on this machine (`Linger=no`). At start the
  worker checks `loginctl show-user` and advertises managed runs only if
  lingering is on, or if it runs as a system service with `Delegate=yes`
  (then it creates scopes under its own unit). Otherwise it refuses
  dispatches with "isolation unavailable: enable lingering". It never
  silently falls back.
- **The process-group fallback** (no systemd, e.g. macOS) is labelled, and
  its stops are reported as unverified. Before killing a process group
  found after a restart, the worker checks for its environment tag
  (`RO_EXECUTION_ID`), so a reused PGID is never killed.
- **The escalation** is the same on every path (cancel, deadline, revoke,
  the worker's own shutdown, an `unknown` execution):
  1. Send ACP `session/cancel` explicitly, and answer pending permission
     requests as cancelled. **(spike)** Cancelling the Go context instead
     loses the turn's `stopReason`.
  2. After 10 s, stop the scope (SIGTERM to the cgroup) or `docker stop`.
  3. After 5 s more, SIGKILL the cgroup or `docker kill`.
  4. **Verify** that the cgroup is empty or the container gone, then report.

  `termination = verified` only after verification. Whether the real
  adapters end the turn promptly on `session/cancel` is **(untested)**,
  and the escalation doesn't depend on it.
- **Partial work is kept:** the worktree and branch survive any stop. The
  end report includes the diff summary of what exists.

## 6. Approvals (Q7) ⚠

**What approval can and can't do, said first.** ACP permission is
*cooperative*: the agent decides when to ask. An agent, or a repository's
own agent settings, can act without asking. So on the host, the approval
policy is **advisory**: it governs what the agent asks about, and the
record shows every answer, but it can't stop an action that was never
asked about. Only container isolation (§7) *enforces* anything, through
what is mounted and reachable. The UI and the README say this.

Within that:
- **The session mode is pinned.** At `session/new` the executor sets the
  adapter's mode through ACP `configOptions`, and checks the mode the
  adapter reports back:
  - Claude: `default`, never `acceptEdits` or `bypassPermissions`.
  - Codex: `read-only` or `workspace-write`, never `agent-full-access`.

  A mismatch fails the run before any prompt.
- **Project-level agent settings are neutralised.** A repository's own
  `.claude/settings.json` can pre-allow shell commands. The executor starts
  the adapter so that project settings are not loaded, if the adapter
  allows that **(untested, A0)**. Otherwise it refuses to run in a
  repository that contains agent settings files, rather than run under
  them.
- **Policy is a small typed Go value**, carried in the dispatch and
  evaluated on the worker:
  - **`read-only`:** allow reads and searches; deny edits, commands and
    deletes. Enforced by a read-only mount in a container. Advisory on the
    host.
  - **`ask`** (default): allow reads and searches, and edits inside the
    worktree. Ask a human for every command, delete, or path outside the
    worktree.
  - **`trusted`:** allow everything the agent asks about. **On the host
    this is arbitrary shell as the worker's user**, and the UI says so.
  - OPA only if owners need policies they write themselves.
- **Routing:** "ask a human" sends `ApprovalAsked`. The control plane
  stores an ApprovalRequest and shows it to the owner. If the control plane
  is unreachable at that moment, the worker queues the request and sends
  it on reconnect.
- **One expiry rule:** a request waits until its expiry (default 30 min),
  whether or not the control plane is reachable. At expiry the worker
  denies it (fail closed). A network blip never denies anything by itself.
- **The worker's answer is the record.** A human's click is an intent
  (`ApprovalDecision`), applied only if the request is still pending on
  the worker. The worker's `approval answered` event sets the outcome. A
  click at 29:59 that arrives after expiry is shown as "too late".
- **Scope:** this once only. ACP's "allow always" options are never chosen
  in v1.
- **Classification** uses the tool call's `kind` and paths. The permission
  round-trip works with both SDKs **(spike, mock)**. What each real
  adapter puts in those fields is **(untested, A0)**. Unknown kinds go to a
  human. So does a read, search or edit that names no path, and a path
  that cannot be placed. "Inside the worktree" is judged on the host after
  following symlinks, so a link committed in the repository cannot make an
  outside path look inside (D-042).

## 7. Isolation (Q8) ⚠

The worker advertises what it can do (`host`, `container`), and a run asks
for one. It is negotiated, never assumed.

| | `host` (Milestone A) | `container` (Milestone C) |
|---|---|---|
| Workspace | `git worktree add` on a new branch `ro/<run id>`. **The shared `.git`, including hooks and other branches, is reachable by the agent.** | `git clone --no-local --single-branch` of the base ref into the execution directory: a full, independent copy, with no alternates and no access to sibling branches or the source's hooks |
| Processes | a systemd scope (§5) | a container (Moby client) with only the clone mounted read-write (read-only for the `read-only` policy) |
| Stop | stop the scope: complete for everything inside | `docker kill`: complete |
| Network | the host's | default bridge (egress allowed, for the model provider), no host network |
| Never inside | — | the Docker socket, the worker's `rowk_` credential, its state directory |
| Label in the UI | "**not a sandbox**" | "container" |

arm64 support for the runner image on this VPS is checked in Milestone C
(C1) before anything depends on it.

## 8. Provider credentials and agent config (Q9) ⚠

- **Credentials stay on the worker**, configured by its owner per agent:
  an environment variable (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`) or a file
  (`~/.claude/.credentials.json`, `~/.codex/auth.json`).
- **Each execution gets its own agent config directory**, holding only a
  copy of the credentials: `CLAUDE_CONFIG_DIR` for Claude Code, `CODEX_HOME`
  for Codex. **(spike)** Without this the Claude adapter loads the user's
  whole `~/.claude`, plugins and MCP servers included. On this VPS that
  started a GitKraken MCP server with its own access. The directory is
  deleted when the execution ends.
- **OAuth refresh:** a refreshed token written to the copy would be lost,
  and a refresh that rotates the token could log the owner's own CLI out.
  A0 and C1 test this. If it bites, v1 supports API keys only for
  supervised runs.
- **What never happens:**
  - Credentials never reach the control plane, the log or the event
    ledger.
  - The worker's own `rowk_` secret is never in the agent's environment.
- **What isn't protected:** an agent with egress can read its provider
  token and send it anywhere. This is in "What this does not protect you
  from".
- **(spike) Auth facts:** Claude's adapter advertises no `authMethods` and
  relies on the CLI's login. Codex's offers `api-key` and `chat-gpt`. Both
  report the signed-in account through an `_auth/status_update` extension.
  The executor records which account was used, with the email redacted, so
  the review page can say whose quota a run spent.

## 9. Budgets (Q10) $

| Limit | v1 | How |
|---|---|---|
| Wall clock | **Hard**, within duration + grace + 5 s | The scope's `RuntimeMaxSec` + `TimeoutStopSec` (host) or the in-container `timeout -k` (container), backed by the worker's escalation. Default 30 min, max set by the owner. |
| Tokens | Best effort, **(untested)** | From the adapters' source, both emit ACP `usage_update`. Claude also puts totals in `PromptResponse.usage`, which Caelis's typed API drops, so the executor reads the raw JSON **(spike)**. Not yet seen live (A0). Checked as reports arrive, so it can overshoot by one turn. Labelled as such. |
| Money | **Display only** | Shown if reported. No ceiling until a provider hard cap or request-path enforcement exists. |

## 10. The review page (Q11–Q13) ?

The UI is Gemini's or Codex's (D-017). This spec owns the contract:

- `GET /api/v1/runs/{id}`: task, agent, worker, isolation (with its
  label), outcome, stop reason, termination, wall clock, usage, approvals
  (asked, answered, by whom, too late), diff summary (files, lines,
  sha256), reachability (`unreachable`, `received_late`), integrity errors.
- `GET /api/v1/runs/{id}/events`: the timeline (tool calls, approvals,
  limits, gaps with their ranges), from the ledger.
- `GET /api/v1/runs/{id}/diff`: **pull-through, never stored.**
  - The control plane asks the worker, which streams the diff of the
    execution's branch against its base, in chunks, over its existing
    connection (§4). The control plane relays it to the browser.
  - It includes renames and binary markers. **Amended (D-068, after
    #158's challenge):** it holds only what the agent committed. Work left
    uncommitted, untracked files included, does not come back: committing
    it for the agent would run git in the agent's workspace (S8). The
    agent's prompt says so.
  - It's capped (default 20 MiB), with a "truncated" mark past the cap.
  - The recorded sha256 is compared with the bytes, so a diff that changed
    after the run is shown as changed.
  - If the worker is offline, the page says so; the summary still shows.
- **Source never rests on the control plane.** This resolves the conflict
  in `execution-model.md`: a diff is in transit only while its owner looks
  at it.
- **Tamper-evidence (Q13): a stated non-goal for v1.** The product
  paragraph's "cannot be quietly edited, even by you" is not met.
  - On a localhost install, the same person controls the database and the
    worker.
  - The outcome, approvals and diff hash live in ordinary rows.
  - The owner can delete a run.

  v1 keeps the ledger append-only in code, and says plainly in "What this
  does not protect you from" that the record is not tamper-evident. A real
  answer needs an external witness (the worker's signed chain head,
  published somewhere neither party controls alone). It's a later design.

## 11. The first ten minutes (Q14)

The product's measure is the share of *installs* that reach a first
completed supervised run, on localhost.

- **Milestone B ends with a developer path:** `task dev` brings up the
  control plane, web and a local worker, joined automatically.
- **That is not an install.** It needs the repo's toolchains and Docker.
- **The install path** (one command, no toolchains) is a separate later
  task. It is listed so it isn't mistaken for done.

## 12. Go client in `ro-worker` (Q15)

**Go, in-process, on `github.com/caelis-labs/acp-go-sdk` (spike).** Both Go
SDKs passed all 22 mock cells and both real handshakes, with no
notification-ordering problems, so a TypeScript sidecar would only add a
runtime.

Caelis rather than Coder, because:
- it owns the subprocess lifecycle;
- it has smaller interfaces (2 client methods against 9);
- it joins its goroutines on close;
- it cleaned up the real adapter's processes where Coder left three.

The conditions:
- containment and verification are ours (§5);
- always send `session/cancel` explicitly;
- the agent's PID comes from our launcher;
- usage and other unstable fields are read from the raw JSON;
- the spike's matrix is re-run before upgrading the SDK or an adapter.

**Recovery:** both adapters advertise `loadSession` and resume, but
neither was exercised. v1 does not re-adopt an execution after a worker
restart (failure model F4).

## 13. Decisions to record if approved

Approved by the owner on 17 Oct, as written: D-0xx-a…h are D-021…D-028 in
`docs/context/DECISIONS.md`.

| Proposed | Decision |
|---|---|
| D-0xx-a | Three tables (AgentRun, Execution, ApprovalRequest) and a per-subject sequence on Event, with the cut list and reasons in `state-model.md` |
| D-0xx-b | One possible writer per Execution (the worker instance that accepted it; a second instance of a worker is refused while the first is connected, not swapped in); no Lease table or generation in v1; leases decide display only; `lost` only after deadline + grace; late reports accepted |
| D-0xx-c | Approvals: advisory on the host (stated), session mode pinned and checked, project agent settings neutralised or refused, one expiry rule, fail closed at expiry, the worker's answer is the record, "this once" only |
| D-0xx-d | Diffs: pull-through over the worker's connection, never stored, sha256 recorded |
| D-0xx-e | Wall clock is the only hard limit (systemd `RuntimeMaxSec`); tokens best effort; money display only |
| D-0xx-f | One cgroup per execution; lingering (or a delegated system service) required for managed runs; host isolation labelled "not a sandbox"; container follows |
| D-0xx-g | ACP client in Go, in `ro-worker`, on `caelis-labs/acp-go-sdk`, with the spike's conditions |
| D-0xx-h | Tamper-evidence is a stated non-goal for v1 |

## 14. What changed after the review

The first draft was reviewed independently at high effort. These are the
findings and their fixes:

| Finding | Fix |
|---|---|
| Fencing protected nothing in v1, and declaring a run `lost` refused the worker's true record forever. A 3-minute database outage would have marked every connected execution lost | Leases decide display only; "last heard" lives in memory; `lost` only after deadline + grace; late reports accepted and marked (§3) |
| If `ro-worker` died, its agents kept running with no deadline; user scopes also die without lingering, which is off on this VPS | `RuntimeMaxSec` on every scope, enforced by systemd; lingering or a delegated system service required, and checked at start (§5) |
| Approval guarantees overstated: ACP permission is cooperative; repo settings and session modes can bypass the policy; `trusted` is arbitrary shell | Advisory on the host, said first; mode pinned and checked; project settings neutralised or refused; `trusted` labelled (§6) |
| Seq/ack gaps stalled replay; the documents disagreed; seq could be reused after power loss | Contiguous-only acceptance; gap events cover a range; fsync before send; non-identical duplicates are integrity errors (§3) |
| Quiet runs' leases would expire | Every heartbeat renews every execution the worker holds (§3) |
| Contradictory approval expiry; a race between a human click and expiry; deadline vs duration | One expiry rule; the worker's answer is the record; durations timed on the worker's monotonic clock (§4, §6) |
| Tamper-evidence overstated | A stated non-goal for v1 (§10) |
| Reconnect under-specified | Explicit reconnect sequence; dispatch and cancel re-sent; record written before any process starts (§3, §4) |
| `--shared` clones expose objects and break on GC; egress can exfiltrate tokens; OAuth refresh unclear | `--no-local --single-branch`; egress risk stated; OAuth tested, with API keys only as the fallback (§7, §8) |
| `task dev` isn't an install; macOS has no cgroups | Developer path named as such; platforms stated (§1, §11) |
| (CodeRabbit) The state-directory lock is host-local: a copied state directory runs the same identity on two machines, each replacing the other's connection while executions on the replaced side run on | A per-process `instance_id` in the hello; a different instance is refused while the current connection is live; executions record their instance (§4, failure model F12) |
| (CodeRabbit) Instance fencing refused the restart-recovery report that F4 and F6 promise, since a restarted worker is a new instance | One recovery end report per execution from a restarted instance on the same machine (`machine_id`), for an end it verified (scope stopped, `Result=timeout`, or a new `boot_id`); recorded as the recovering instance (§4, failure model F4, F12) |
| (CodeRabbit) Nothing recorded `limit_reached` when the backstop, not the worker, ended an execution | A restarted worker reads the scope's `Result=timeout` (or `timeout`'s exit status) and reports `limit_reached`; with no worker, the run is `lost` (failure model F4, F6) |
