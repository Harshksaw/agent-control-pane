# Supervised runs: task plan

**Status: proposal, waiting on the owner's approval of the design**
(`docs/superpowers/specs/2026-10-15-supervised-runs-design.md`) and of the
state-model section. No task starts before then, except M0, which is done.

Every task names the fear it kills (**$** spending, **⚠** damage, **?**
can't tell what happened, **■** can't stop it) and how it is verified. UI
tasks are for Gemini or Codex (D-017), built against the contract in the
backend tasks.

Milestones, in order of payoff:
- **A:** one supervised run works end to end on the host, from the API.
- **B:** reach it from the dashboard on localhost, in ten minutes.
- **C:** container isolation.
- **D:** token budgets, if the spike allows them.

## M0: evidence

- [x] **ACP compatibility spike** (#40). Both Go SDKs pass the 22-cell mock
  matrix, and both real adapters pass the handshake. Recommendation:
  Caelis. Neither SDK guarantees the process tree is gone. Fear: all.
- [ ] **A0. Real-prompt run (needs the owner's go-ahead: it spends model
  quota).** One small prompt per adapter in a scratch repository. Record:
  the tool-call `kind` and path fields (for policy classification),
  `usage_update` and `PromptResponse.usage`, how the turn ends on
  `session/cancel`, and whether an isolated `CLAUDE_CONFIG_DIR` /
  `CODEX_HOME` holding only credentials keeps the user's plugins and MCP
  servers out. Fear: ⚠ $ ■. Verify: transcripts redacted as in #40, and
  the spike's RESULTS updated.

## Milestone A: one run, end to end, host isolation

- [ ] **A1. Approve the model.** The owner approves the state-model
  section and the decisions in design §13. Record them as D-0xx entries.
  Fear: all. Verify: DECISIONS.md entries, and the state-model status line
  changed from "proposal".
- [ ] **A2. Domain types.** `domain/execution`: AgentRun, Execution,
  outcomes and stop reasons, with state transitions as pure functions.
  `domain/approval`: ApprovalRequest and the typed policy, with
  `Classify(toolCall) → allow | deny | ask`. Fear: ■ ⚠. Verify: table tests
  for every legal and illegal transition, and policy tests per tool kind,
  including an unknown kind going to a human.
- [ ] **A3. Migration and store.** `00004_runs.sql` (agent_runs,
  executions, approval_requests). Store methods, with the memory and
  Postgres contract suite. `(execution_id, seq)` unique in the ledger;
  hash-chain columns. Fear: ?. Verify: contract tests on both stores. An
  update to an ended execution is refused (fencing). Duplicate seqs are
  ignored.
- [ ] **A4. Protocol.** `orchestrator.execution.v1` messages (design §4),
  oneof fields in worker.v1, and the `managed_runs` feature. Fear: all.
  Verify: `buf breaking` clean; contract fixtures decoded in Go, TS and
  Python; old workers without the feature are never sent runs.
- [ ] **A5. Worker executor: workspace and ACP.** Worktree and branch per
  execution; an isolated agent config directory per execution (design
  §8); the ACP client on `caelis-labs/acp-go-sdk`, with the agent started
  by our launcher so we own its PID; and translating ACP updates (raw
  JSON for usage) into seq-numbered events with an on-disk bounded buffer. Fear:
  ?. Verify: against the spike's mock agent, the event order is preserved,
  the buffer bound degrades with a `gap` event, and the buffer survives a
  worker restart.
- [ ] **A6. Worker executor: stopping.** Every execution in its own systemd
  user scope (process-group fallback, labelled). Cancel, deadline and
  shutdown share one escalation path (explicit `session/cancel` → stop the
  scope → kill → verify the cgroup is empty). Unfinished executions are
  stopped on start (failure model F4). Fear: ■. Verify: the spike's
  non-cooperative mock agent with a `setsid` child: the scope stop leaves
  nothing, and `termination = verified`. In the fallback, the same child is
  reported as `unverified` with its PID.
- [ ] **A7. Worker executor: approvals.** Policy evaluated locally; "ask"
  goes to the control plane; expiry or an unreachable control plane →
  deny. Fear: ⚠. Verify: the mock agent's permission scenarios: allow,
  deny, repeated, cancelled while pending, expiry with the control plane
  gone.
- [ ] **A8. Control plane: runs service.** Create run → choose the worker
  (v1: the owner names it) → dispatch. Ingest events (dedup, ack, chain).
  Lease renewal and expiry (judged only after one full lease since start,
  F1). Cancel intent. Approval routing. Fencing on reconnect
  (`ExecutionStatus`). Fear: ■ ? ⚠. Verify: unit tests with a fake worker,
  and an end-to-end test in `go/internal/e2e` (as in #34) with the mock
  ACP agent: create, run, approve, finish; cancel mid-tool; deadline;
  control plane restarts mid-run and the events are replayed exactly once;
  worker lost → `lost`, then it returns and its late reports are refused.
- [ ] **A9. API.** `POST /api/v1/runs`, `GET /api/v1/runs`,
  `GET /api/v1/runs/{id}`, `GET /api/v1/runs/{id}/events`,
  `POST /api/v1/runs/{id}/cancel`, `POST /api/v1/approvals/{id}` (allow /
  deny). OpenAPI and the TS client regenerated. Ownership: another
  account gets 404 everywhere. Fear: ■ ⚠ ?. Verify: API tests, including
  ownership and idempotent cancel.
- [ ] **A10. Diff pull-through.** The worker computes the diff (untracked,
  renames, binary, capped) and uploads it on a bulk HTTPS connection
  authenticated by its credential, on request. The control plane relays
  it without storing it and checks it against the recorded sha256. Fear:
  ?. Verify: a test with each file kind; truncation at the cap; a worker
  offline → a clear error; a changed diff detected.

## Milestone B: the first ten minutes, on localhost

- [ ] **B1. `task dev` joins a local worker automatically** and prints the
  setup token. Fear: (adoption). Verify: a fresh clone through `task dev`
  reaches a joined worker without manual steps.
- [ ] **B2 (UI, Gemini/Codex). Runs list and New run form.** Contract: A9.
- [ ] **B3 (UI, Gemini/Codex). The review page:** task, outcome, stop
  reason, termination, wall clock, usage, approvals, timeline, diff
  (react-diff-view, with a React 19 smoke test first). Contract: A9, A10.
  "Five seconds to understand" is the bar.
- [ ] **B4 (UI, Gemini/Codex). Approvals inbox** with allow and deny. Contract: A9.
- [ ] **B5. Quickstart docs:** README opens with the pain, then the
  ten-minute path to a supervised run. Includes "What this does not protect
  you from" (failure model).

## Milestone C: container isolation

- [ ] **C1. Spike: Moby client on this VPS (arm64).** Mounts, limits,
  cleanup, image availability. Fear: ⚠ ■. Verify: notes with versions.
- [ ] **C2. Container runtime behind the executor's isolation boundary.**
  Per-execution clone with `--shared`, the container with only the clone
  mounted, provider credentials as in design §8, and nothing of the
  worker's inside. Fear: ⚠ ■. Verify: two executions cannot see each
  other's files; `docker kill` leaves nothing; the credential copy is
  deleted at the end.

## Milestone D: token budgets (only if the spike shows usage arrives)

- [ ] **D1. Token limit, best effort.** Checked on usage events and
  enforced with cancel. The UI labels it "may overshoot by one turn".
  Fear: $. Verify: the mock agent reporting usage crosses the limit, and
  the run ends `limit_reached` within one turn.

## Later, not planned here

Retries (new attempts), projects and desired state, reconcile loops, ops
runs, pause/resume/steer, River (only when dispatch must survive a restart
without the worker's dedup), OPA, gVisor or VMs, more providers.
