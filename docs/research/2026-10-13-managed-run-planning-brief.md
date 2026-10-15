# Planning brief: supervised (managed) runs

Written 2026-10-13 for the agent that will plan the product phase. This is a
handoff, not a plan. It gathers what is decided, what was researched, what an
outside proposal got wrong, and the questions the plan has to answer. The
detailed source-checked assessment is
[2026-10-13-open-source-fit.md](2026-10-13-open-source-fit.md); the staged
order and gates are `docs/roadmap.md` §8; the decision is D-016.

**When to use it:** the product phase follows the Phase 1 hand test, accounts
and worker joining (D-009), and deployment on the owner's domain (D-014).
Planning can start earlier; implementation does not.

## Read first, in order

1. `docs/product.md`: the four fears, the four-fears rule, "build order is
   not demo order", the spec in one paragraph. Every task in the plan names
   the fear it kills.
2. `docs/context/DECISIONS.md`: D-002 (no terminal parsing), D-003
   (agent-neutral names; `AgentRun` reserved), D-013 (no terminal output
   stored), D-016 (open-source staging).
3. `docs/research/2026-10-13-open-source-fit.md`: candidates, gates,
   verified upstream status, SDK comparison.
4. `docs/execution-model.md`: an older proposal (not implemented): brain on
   the worker, code runs vs ops runs, run lifecycle, reconcile loop,
   intervention, three channels. Argue with it; don't copy it.
5. `docs/architecture/state-model.md`: the gate. Nothing under "Not designed
   yet" gets a table until this file approves it.
6. `protocol/proto/orchestrator/execution/v1/README.md`: reserved package and
   the planned message names, none designed.
7. `go/internal/worker/agents/agents.go`: the adapter interface today
   (`Name()`, `AgentCommand()`), only `claude-code` registered.

## The core question: if ACP talks to the agent, what does the control plane do?

The owner asked this directly. The answer frames the plan.

ACP (Agent Client Protocol) is a stdio JSON-RPC protocol between **one
client process and one agent process on one machine**, like LSP for coding
agents. It gives us structured events (tool calls, permission requests,
diffs, sometimes usage) without parsing terminal bytes or writing one adapter
per vendor. It does **not** supervise anything.

| Fear | ACP provides | Ours to build |
|---|---|---|
| Runaway spending | Usage reports, if the adapter sends them | The ceiling, enforcement, and stopping the whole execution |
| Irreversible damage | A permission *request* | The policy that answers it, holding for a human, approval expiry; worktree and container isolation |
| Can't tell what happened | Event stream, lost when the process exits | Durable audit, the review page, the diff |
| Wedged, can't stop it | Prompt-turn cancel only | Leases, fencing, liveness, process-tree termination, cancel from another machine |

Also ours: machines behind NAT, accounts and ownership, several workers,
choosing which worker runs what, recovery when the control plane is down.

In short, ACP *raises* questions and the control plane *answers* them. In
the stack, ACP sits only between `ro-worker` and the agent adapter:

```
browser ─► control plane (policy, budgets, audit, leases, review, auth)
              │ worker protocol (outbound, through NAT)
              ▼
          ro-worker ─► worktree / container
              │ ACP over stdio   ◄── the only part ACP covers
              ▼
          claude-agent-acp / codex-acp
```

Kubernetes using CRI is the right comparison: a standard runtime interface
keeps the orchestrator neutral; it doesn't replace it.

Honest limit: one person watching one agent on one laptop doesn't need us.
The users are the ones who run agents unattended on machines they own.
Today the repo has the transport and terminal, but none of the four
fear-killers. The plan's job is to build them.

## Settled: don't reopen without a new reason

- Order: Phase 1 hand test → D-009 → domain → product work (D-014, D-016).
- `TerminalSession` and managed runs are separate backends. ACP does not
  attach to a running tmux CLI. Terminal bytes stay unparsed and unstored.
- The agent runs on the worker, near the repo (execution-model.md, and ACP
  is stdio-local anyway).
- Only the control plane talks to Postgres. A queue (River), if any, runs
  inside it; workers never consume a queue directly.
- Protobuf additions only, under `orchestrator.execution.v1`; no renumbering;
  don't modify `orchestrator.worker.v1` terminal frames for this.
- No migration for AgentRun/Execution/Lease/Artifact/etc. until
  `state-model.md` approves it.
- Leases, fencing, stop semantics and budget enforcement are ours, whatever
  library is adopted.
- No dependency on archived AgentAPI, original Daytona or original Zed
  `codex-acp`.

## Code that exists vs. what's empty

| Thing | State |
|---|---|
| Worker transport, heartbeats, reconnect, supersession | Built |
| Terminal: tmux in PTY, browser xterm.js, session discovery | Built (Tasks 1–11) |
| Accounts, login, join codes, ownership | In review (PRs #23–#27) |
| `worker/agents` adapters | `claude-code` only; `codex` is named in docs/tests but not implemented |
| `domain/{objective,execution,artifact,approval,knowledge,project}` | Empty `doc.go` packages |
| `orchestrator.execution.v1` | README only, no messages |
| `controlplane/checkpoints` | Empty `doc.go` |
| `docs/architecture/failure-model.md` | **Missing**, though the execution.v1 README cites it. The plan should write it or drop the reference |

## Corrections to the outside proposal

On 13 Oct the owner pasted a proposal from another tool (it graded ACP "A+"
and laid out a Phase 2 bootstrap). Its direction matches D-016, but several
details are wrong or overstated. Use the research file instead:

- **react-diff-view and React 19:** the proposal says the peer range is
  pinned to React 16–18. The upstream manifest says `>=16.14.0`. A runtime
  smoke test is still needed; no fork or override is needed up front.
- **Go SDK:** the proposal names only `coder/acp-go-sdk`. Compare it with
  `caelis-labs/acp-go-sdk` in the spike, judged on behaviour (process
  cleanup, cancellation, notification ordering), not on version numbers.
- **"Token metrics" from ACP:** usage is adapter-specific and may be
  missing or arrive late. Asynchronous counters are monitoring, not a hard
  cap. Label budget limits honestly.
- **River in the Phase 2 bootstrap:** River is conditional. Add it only when
  dispatch must survive a control-plane restart, and test the crash after a
  worker accepts but before the job completes.
- **Persisting transcripts and diffs "as structured audit events":** this
  needs a retention and redaction policy. It also conflicts with
  execution-model.md's "no source transits the control plane", since a
  browser diff *is* source. Resolve that before building the review view.
- **Codex as "Phase 1 complete":** the Codex terminal adapter is small and
  worth doing, but it comes after the current sequence (D-016). Use a
  separate tmux name per agent.
- **The good idea to keep:** isolation as a worker capability
  (`host` / `container` / `gvisor`), negotiated rather than assumed.

## Questions the plan must answer

Grouped by the fear they serve. Mark each answer as a decision (D-0xx) when
settled.

**Model (blocks everything):**
1. Which of Project / Objective / WorkUnit / AgentRun / Execution earn a v1
   table? The likely minimum is AgentRun (logical) + Execution (physical
   attempt on one worker). Say why each one exists or is cut.
2. Lease and fencing: generation numbers, who renews, what a stale worker's
   late result does.
3. Idempotent dispatch: a dispatch id the worker deduplicates on reconnect.
4. Event ordering, replay and deduplication across reconnects; what the
   worker buffers while the control plane is away, and how much.

**Can't stop it:**
5. Stop semantics: cancel intent vs observed termination; process-group or
   container kill; bounded escalation; what "stopped" means while the
   control plane is down.
6. Local wall-clock deadline enforced by the worker without the control
   plane.

**Damage:**
7. Approval routing: policy auto-answer vs hold for a human; what happens
   when nobody answers (timeout → deny?); approval scope and expiry; small
   typed Go policy first, OPA later only if needed.
8. Isolation: worktree per execution, shared `.git` access without exposing
   sibling worktrees, Moby container with no Docker socket, no worker
   credentials, resource limits; arm64 support on this VPS.
9. **Agent credentials inside the sandbox** (not covered in the research):
   the Claude and Codex adapters need provider auth (API key or OAuth
   files). How do they reach the container without exposing the worker's
   own credential? Network egress must still allow the model provider.

**Spending:**
10. Which budget limits can be enforced, per adapter, after the spike shows
    what usage data arrives: wall clock (yes), tokens (maybe), dollars
    (only with a provider hard cap or request-path enforcement).

**Can't tell what happened:**
11. The review page in five seconds: task, outcome and stop reason,
    approvals, usage, diff (including untracked, binary, renames, large).
12. Where diff and transcript bytes travel and live: a bulk artifact path
    outside the heartbeat/control channel, ownership checks, retention.
13. Tamper-evidence of the record ("cannot be quietly edited, even by you",
    product.md): append-only ledger, hash chain, or a stated non-goal for v1.

**Adoption:**
14. Quickstart: the product rule says the first payoff is a supervised run
    on **localhost**, one machine. Does the plan reach that before any
    remote-worker polish?
15. Go ACP client in `ro-worker` vs a TS sidecar using the official SDK:
    decide from the spike.

## What the planning session should produce

In this order, each committed as docs straight to `main` (D-012 and the
owner's rule):

1. **Spike plan** for `experiments/acp-compatibility/` (separate Go module,
   no production deps): both adapters × both Go SDKs, mock first, then real.
   The checklist is in the research file. This is the only thing that can
   start before the model is settled.
2. **State model proposal** in `docs/architecture/state-model.md` for the
   minimum entities, plus `docs/architecture/failure-model.md`.
3. **Design spec** `docs/superpowers/specs/YYYY-MM-DD-supervised-runs-design.md`,
   with the answers to the questions above.
4. **Task plan** `docs/superpowers/plans/YYYY-MM-DD-supervised-runs.md` with
   checkboxes, each task naming its fear and its verification.
5. DECISIONS entries for each settled question; STATUS and roadmap §8
   updated.

Keep the Codex terminal adapter as its own small plan or task; it doesn't
depend on any of the above.

## Traps

- Polishing `execution.v1` before a second implementation exists (product.md
  "second-system protocol").
- Building for fifty machines when users have three.
- Treating ACP conformance as proof of recovery, termination or strict
  limits.
- Letting `agent_type` vendor names leak into entity names (D-003).
- Adding River and a hand-rolled dispatcher, or River plus Hatchet.
