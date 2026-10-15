# Supervised runs: design

**Status: proposal for the owner's review (15 Oct).** Nothing here is
approved or built. It answers the questions in
`docs/research/2026-10-13-managed-run-planning-brief.md`, under D-016's
staging. It proposes the entities in `docs/architecture/state-model.md`
("Proposed: supervised runs") and relies on
`docs/architecture/failure-model.md`. Facts marked **(spike)** come from
the ACP compatibility spike (#40, `experiments/acp-compatibility/RESULTS.md`).
Facts it could not test without spending model quota are marked **(untested)**.

## 1. Goal

The product paragraph, made concrete: **give an agent a task in a
repository on a machine you own, set a wall-clock ceiling, walk away, come
back to one page that says what it did, what it changed, what it asked
permission for, what it cost and where it stopped.** It is also stoppable
from anywhere, at any moment.

Every part names the fear it kills (`docs/product.md`): **$** runaway
spending, **⚠** irreversible damage, **?** can't tell what happened,
**■** wedged and can't stop it.

### Out of scope for v1

- Several attempts per run, or moving a run to another worker.
- Projects and desired state, drift detection and reconcile loops (the
  older `docs/execution-model.md` proposal). They repeat this loop and come
  after it works once.
- Ops runs (declared verbs, no model). They come later on the same
  machinery.
- Pause, resume and steer. Cancel is the only intervention in v1.
- Hard money ceilings (§9).

## 2. The answer to "if ACP talks to the agent, what do we do?"

ACP raises questions; we answer them. It sits only between `ro-worker` and
the agent adapter, on one machine:

```text
browser ──▶ control plane: runs, policy, approvals, leases, audit, review, auth
               │ worker protocol (outbound from the worker, through NAT)
               │   orchestrator.worker.v1 + orchestrator.execution.v1 (new, additive)
               ▼
           ro-worker: executor
               ├─ workspace: git worktree (host) or clone (container) per execution
               ├─ limits: wall-clock timer, token check, approval policy, all local
               ├─ event buffer: seq-numbered, bounded, replayed on reconnect
               └─ ACP client ──stdio──▶ claude-agent-acp / codex-acp ──▶ the model
```

A supervised run is a **separate backend** from `TerminalSession`. It never
attaches to a tmux CLI, and terminal bytes stay unparsed and unstored
(D-002, D-013). The same worker can do both.

## 3. Model (Q1–Q4)

Proposed in `state-model.md`: **AgentRun** (what was asked), **Execution**
(one physical attempt, the thing with a worktree and processes), and
**ApprovalRequest**. The run's timeline goes in the existing Event ledger.
Project, Objective, WorkUnit, Lease as a table, Checkpoint and Artifact as a
table are cut, each with a reason.

**Q2: Lease and fencing.** An Execution is never handed to a second owner;
a retry is a new Execution. So the execution id *is* the fencing token, and
the lease is just `lease_expires_at` on the Execution, renewed by the
owning worker's reports. A late report on an ended execution is refused.
This meets Invariant 8 without a separate generation counter. If v2 needs
to move an Execution between workers, it adds one then.

**Q3: Idempotent dispatch.** The execution id is the dispatch id. The worker
keeps a small record per execution in its state directory. A repeated
dispatch, for example after the control plane restarts mid-send, is
answered "accepted" again and starts nothing new.

**Q4: Events.** The worker numbers every event per execution (`seq` from
1), writes it to its on-disk buffer, then sends it. The control plane
stores `(execution_id, seq)` uniquely and acknowledges the highest
contiguous `seq`. After a reconnect, the worker resends everything after
that. The buffer is bounded and degrades visibly (failure model F9).

## 4. The worker protocol (additive)

New package `orchestrator.execution.v1`. Its messages ride in new fields of
the existing `ControlPlaneMessage` / `WorkerMessage` oneofs, gated by a
`managed_runs` feature in the welcome, the same way `terminal_sessions` is
negotiated. Nothing is renumbered, and no terminal frame changes.

| Direction | Message | Carries |
|---|---|---|
| CP → worker | `ExecutionDispatch` | execution id, run id, attempt, agent_type, workspace (repo path, base ref), task, limits (deadline, token limit), policy, isolation |
| worker → CP | `ExecutionAccepted` / `ExecutionRefused` | why refused: unknown agent, no such repo, isolation unavailable |
| worker → CP | `ExecutionEvent` | seq, time, one of: started, tool call (title, kind, status, paths), message summary, usage, approval asked, approval answered, limit reached, gap |
| CP → worker | `ExecutionEventsAck` | highest contiguous seq stored |
| worker → CP | `ApprovalAsked` | approval id, execution, tool call summary, options, expiry |
| CP → worker | `ApprovalDecided` | approval id, allow once / deny, decided by |
| CP → worker | `ExecutionCancel` | execution id (idempotent) |
| worker → CP | `ExecutionEnded` | outcome, stop reason, termination (verified / unverified + leftover pids), usage, diff summary |
| CP → worker | `ExecutionStatus` | on reconnect: per held execution, "continue" or "ended, stop" (fencing) |

Bulk bytes (the diff) never ride this socket. See §10.

## 5. Stopping (Q5, Q6) ■

- **Cancel intent** is recorded on the AgentRun at once (idempotent), and
  the API returns. The run shows "stopping" until the worker reports the
  end.
- **Every execution runs in its own cgroup.** On the host that is a
  systemd user scope (`systemd-run --user --scope`), and in Milestone C it
  is the container. **(spike)** Neither ACP SDK's own stop guarantees the
  tree is gone: Coder kills only the agent, and Caelis kills its process
  group. A child that left the group survived both. The real Claude
  adapter's MCP grandchildren survived Coder's stop. Stopping a scope
  killed a `setsid` child that both SDKs would miss (checked on this VPS,
  15 Oct). Where no user systemd is available, the process group is the
  fallback, and the run is labelled accordingly.
- **The worker's escalation** is the same on every path (cancel, deadline,
  revoke, worker shutdown):
  1. send ACP `session/cancel` explicitly, and answer pending permission
     requests as cancelled. **(spike)** Cancelling the Go context instead
     loses the turn's `stopReason`.
  2. 10 s, then stop the scope (SIGTERM to the cgroup) or `docker stop`.
  3. 5 s, then SIGKILL the cgroup or `docker kill`.
  4. **Verify** that the cgroup is empty or the container gone, then report.

  `termination = verified` only after verification. Whether the real
  adapters end the turn promptly on `session/cancel` is **(untested)**;
  the escalation doesn't depend on it.
- **Partial work is kept:** the worktree and branch survive any stop. The
  ended report includes the diff summary of what exists.
- **Local deadline:** the dispatch carries the wall-clock limit, and the
  worker's own timer enforces it with or without the control plane.
- **"Stopped" while the control plane is down** means the worker stopped it
  and will report on reconnect. A lost worker's run is shown as `lost`,
  termination unverified (failure model F3).

## 6. Approvals (Q7) ⚠

- **Policy is a small typed Go value**, carried in the dispatch and
  evaluated on the worker, so a decision never waits on the network unless
  a human is needed. v1 policies:
  - **`read-only`:** allow reads and searches; deny edits, execution and
    deletes.
  - **`ask`** (default): allow reads and searches; edits inside the
    worktree allowed; executing commands, deleting, and anything that
    touches a path outside the worktree go to a human.
  - **`trusted`:** allow everything inside the worktree; still ask for paths
    outside it.
  - OPA only if owners need policies they write themselves.
- **Routing:** "ask a human" sends `ApprovalAsked` to the control plane,
  which stores an ApprovalRequest and shows it to the owner.
- **Timeouts fail closed:** no answer by expiry (default 30 min), or the
  control plane is unreachable → deny, recorded.
- **Scope:** this once only. ACP's "allow always" options are never chosen
  in v1.
- **Classifying a request** from the ACP tool call's `kind` and its paths
  is adapter-dependent. The permission round-trip (allow, deny, repeated,
  cancelled while pending) works with both SDKs **(spike, mock agent)**.
  What each real adapter puts in `kind` and the paths is **(untested)**
  until a quota-approved real-prompt run (plan task A0). Unknown kinds go
  to a human.

## 7. Isolation (Q8) ⚠

The worker advertises what it can do (`host`, `container`), and a run asks
for one. It is negotiated, never assumed.

| | `host` (Milestone A) | `container` (Milestone C) |
|---|---|---|
| Workspace | `git worktree add` on a new branch `ro/<run id>` | a per-execution clone that shares objects through `git clone --shared` (alternates), so sibling worktrees' refs are not mounted |
| Processes | own systemd user scope (a cgroup), with the process group as fallback | a container (Moby client) with only the clone mounted read-write |
| Stop | stopping the scope, complete for every process started inside it (fallback: process-group kill, which can be escaped, F5) | `docker kill`, complete |
| Network | the host's | default bridge (egress allowed, for the model provider), no host network |
| Never inside | — | the Docker socket, the worker's `rowk_` credential, the worker's state directory |
| Label in the UI | "**not a sandbox**" | "container" |

arm64 support for the runner image on this VPS is checked in Milestone C
before anything depends on it.

## 8. Provider credentials (Q9) ⚠

Credentials stay on the worker, configured by its owner per agent: an
environment variable name (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`) or a file
(`~/.claude/.credentials.json`, `~/.codex/auth.json`).

- **Host isolation:** the adapter runs as the worker's user and finds them
  where it always does.
- **Container isolation:** environment variables are passed through by
  name. Files are copied into a per-execution temporary directory, mounted
  read-only, and deleted at the end.
- **What never happens:** they never reach the control plane, the log or
  the event ledger. The worker's own `rowk_` secret is never in the
  agent's environment.
- **Config isolation (spike):** the Claude adapter loads the user's whole
  `~/.claude`, plugins and MCP servers included. On this VPS that started 4
  extra processes, among them a GitKraken MCP server with its own access.
  A supervised run must not inherit the worker user's agent setup. The
  executor gives each execution its own agent config directory, holding
  only the credentials (Claude Code honours `CLAUDE_CONFIG_DIR`; Codex
  `CODEX_HOME`). Whether either adapter still reads anything outside it
  is checked in A0.
- **Auth facts (spike):** Claude's adapter advertises no `authMethods` and
  relies on the CLI's login. Codex's offers `api-key` and `chat-gpt`. Both
  report the signed-in account through an `_auth/status_update`
  extension, which the executor records (email redacted) so the review
  page can say whose quota a run spent.

## 9. Budgets (Q10) $

| Limit | v1 | How |
|---|---|---|
| Wall clock | **Hard** | Worker timer (§5). Default 30 min, max set by the owner. |
| Tokens | Best effort, **(untested)** | From the adapters' source, both emit ACP `usage_update`, and Claude also puts totals in `PromptResponse.usage`, which Caelis's typed API drops, so the executor reads it from the raw JSON **(spike)**. Not seen live yet (A0). Checked as reports arrive, so it can overshoot by one turn. Labelled as such. |
| Money | **Display only** | Shown if reported. No ceiling until a provider hard cap or request-path enforcement exists. |

## 10. The review page (Q11–Q13) ?

The UI is Gemini's or Codex's (D-017). This spec owns the contract:

- `GET /api/v1/runs/{id}`: task, agent, worker, isolation, outcome, stop
  reason, termination, wall clock, usage, approvals (asked, answered, by
  whom), diff summary (files, lines, sha256).
- `GET /api/v1/runs/{id}/events`: the timeline (tool calls, approvals,
  limits, gaps), from the ledger.
- `GET /api/v1/runs/{id}/diff`: **pull-through.** The control plane asks
  the worker for the diff of the execution's branch against its base. The
  worker streams it on a separate bulk connection (an authenticated HTTPS
  upload, not the control socket), and the control plane relays it to the
  browser without storing it. It includes untracked files, renames and
  binary markers, and is capped (default 20 MiB), with a "truncated" mark
  past the cap. The stored sha256 is checked against the bytes, so a diff
  that changed since the run is shown as changed. If the worker is
  offline, the page says so; the summary still shows.
- **Source never rests on the control plane.** This resolves the conflict
  in `execution-model.md`: a diff is in transit only while its owner looks
  at it.
- **Tamper-evidence (Q13):** per-execution hash chain over the stored
  events, with the chain head kept by the worker too (state model). v1 is
  tamper-evident, not tamper-proof, and says so.

## 11. The first ten minutes (Q14)

The product's measure is the share of installs that reach a first
completed supervised run, **on localhost**. Milestone B ends with:

```sh
task dev           # control plane + web + a local worker, already joined
# browser: Runs → New run → repo path, task, 15 min, policy "ask" → Start
```

`task dev` creates a local account (printing its setup token) and joins a
local worker automatically. Remote workers stay "the second page".

## 12. Go client in `ro-worker`, or a TypeScript sidecar (Q15)

**Go, in-process, on `github.com/caelis-labs/acp-go-sdk` (spike).** Both Go
SDKs passed all 22 mock cells and both real handshakes, with no
notification-ordering problems. That leaves no reason for a TypeScript
sidecar and its extra runtime on every worker. Caelis rather than Coder
because:
- it owns the subprocess lifecycle (graceful, then a process-group kill,
  then wait);
- it has smaller required interfaces (2 client methods against 9);
- it joins its goroutines on close;
- it cleaned up the real adapter's processes where Coder left three.

On these conditions:
- containment and verification are ours (§5);
- always send `session/cancel` explicitly;
- the agent's PID comes from our launcher;
- usage and other unstable fields are read from the raw JSON;
- the spike's matrix is re-run before upgrading the SDK or an adapter.

**Recovery:** both adapters advertise `loadSession` and resume, but
neither was exercised. v1 still does not re-adopt an execution after a
worker restart (failure model F4).

## 13. Decisions to record if approved

| Proposed | Decision |
|---|---|
| D-0xx-a | Three tables (AgentRun, Execution, ApprovalRequest), with the cut list and reasons in `state-model.md` |
| D-0xx-b | The execution id is the fencing token; no Lease table in v1; one attempt per run |
| D-0xx-c | Approvals fail closed; "this once" only; typed Go policy on the worker |
| D-0xx-d | Diffs are pull-through, never stored; sha256 recorded |
| D-0xx-e | Wall clock is the only hard limit in v1; tokens best effort; money display only |
| D-0xx-f | Host isolation ships first, labelled "not a sandbox"; container follows |
| D-0xx-g | ACP client in Go, in `ro-worker`, on `caelis-labs/acp-go-sdk` with the spike's conditions; every execution in its own cgroup (user scope, or container) |
