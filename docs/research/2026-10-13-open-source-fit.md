# Open-source fit and integration backlog

Reviewed: 2026-10-13 against local `main` at `6d60b65` and upstream primary
sources. This is a research result and staged backlog, not an approved
managed-run design or a dependency installation plan. No compatibility
prototype has run yet.

Planning handoff (what is settled, the ACP-versus-control-plane split, open
questions, expected outputs): [managed-run planning brief](2026-10-13-managed-run-planning-brief.md).

## Recommendation

Keep the Go control plane, outbound worker connection, Postgres, tmux and
xterm.js. Add native Codex terminal support as a small extension; evaluate
ACP for structured managed runs; prefer the Moby client and
react-diff-view when building the first supervised run. Keep River as the
preferred candidate when durable dispatch becomes necessary.

The existing order stays: Phase 1 hand test and remaining tasks → accounts
and worker joining → deployment on the owner's domain. These additions
belong to the product work after that sequence. They address the four fears
in [product.md](../product.md): uncontrolled spending, irreversible changes,
an unreadable outcome, and work that cannot be stopped.

| Candidate | Fit and value | Place in our plan |
|---|---|---|
| [ACP](https://github.com/agentclientprotocol/agent-client-protocol) | Shared structured interface for prompts, tool activity and permissions; Apache 2.0 | First managed-run compatibility spike; adoption depends on results |
| [Claude Agent ACP](https://github.com/agentclientprotocol/claude-agent-acp) / [Codex ACP](https://github.com/agentclientprotocol/codex-acp) | Existing bridges to the Claude Agent SDK and Codex App Server | Test both, pinned to exact releases, through the same probe |
| [Moby client](https://github.com/moby/moby/tree/master/client) | Container lifecycle controlled from Go | Preferred candidate for the first supervised execution runtime |
| [react-diff-view](https://github.com/otakustay/react-diff-view) | Unified and split Git diff rendering; MIT | Preferred review component, subject to a Next.js/React smoke test |
| [River](https://github.com/riverqueue/river) | Transactional jobs, retries and scheduling; MPL 2.0 | Conditional follow-up when dispatch must survive restarts |
| [gVisor](https://github.com/google/gvisor) | Reduces the kernel surface exposed to container processes; Apache 2.0 | Runtime evaluation before offering execution of untrusted workloads |
| [OpenHands SDK](https://github.com/OpenHands/software-agent-sdk) | Conversation, event and workspace design reference; MIT | Study during managed-run design; optional provider later |
| [OpenCode](https://opencode.ai/docs/server/) | Another agent with a documented HTTP server interface | Third provider only after Claude and Codex validate the abstraction |
| [OPA](https://github.com/open-policy-agent/opa) | General policy engine; Apache 2.0 | Revisit when user-configurable policies outgrow a small Go policy layer |
| [Hatchet](https://github.com/hatchet-dev/hatchet) | Separate durable workflow platform; MIT | Alternative to River if real multi-step workflow requirements emerge |

The choices and timing above are our assessment of fit, not guarantees made
by the upstream projects.

## What the repository already supports

- [agents.go](../../go/internal/worker/agents/agents.go) exposes only
  `Name()` and `AgentCommand()`. The registry currently contains only
  `claude-code`; `codex` in documentation and test data does not mean a
  working Codex adapter exists.
- The terminal runtime already carries `agent_type`, announces sessions,
  detects mismatches and survives connection changes. A Codex adapter can
  reuse it without changing the terminal protocol or schema.
- D-002 and D-013 forbid interpreting terminal output and persisting it in
  v1. Structured events must come from an explicit agent interface. An ACP
  client belongs on the worker, near the repository and agent process.
- D-003 leaves `AgentRun` available for orchestration. The
  [state model](../architecture/state-model.md) still marks AgentRun,
  Execution, Lease and Artifact as undesigned. Naming them here approves no
  tables, lifecycle states or new protobuf messages.
- The web app uses Next.js 16, React 19 and xterm.js. Keep the existing
  terminal renderer. The diff library's declared React peer range is
  `>=16.14.0`; this permits our version but does not prove runtime
  compatibility. [Upstream package manifest](https://github.com/otakustay/react-diff-view/blob/master/package.json).

## ACP: strongest opportunity, with a compatibility gate

ACP's current stable wire protocol is v1. Protocol negotiation and
capabilities determine interoperability, rather than SDK version numbers.
The official TypeScript SDK keeps v2 behind an experimental entry point.
[Protocol versioning](https://github.com/agentclientprotocol/agent-client-protocol),
[initialization](https://agentclientprotocol.com/protocol/v1/initialization),
[TypeScript SDK](https://github.com/agentclientprotocol/typescript-sdk).

The Claude bridge uses the Claude Agent SDK; the Codex bridge launches the
Codex App Server. Their current READMEs describe tool events and permission
requests, with additional features behind capability negotiation or
extensions. Treat file reports, usage, subagents and sandbox controls as
adapter-specific capabilities until tested.
[Claude adapter](https://github.com/agentclientprotocol/claude-agent-acp),
[Codex adapter](https://github.com/agentclientprotocol/codex-acp).

Compare both Go SDKs instead of selecting from their release numbers:

| Go SDK | Verified upstream description | Evaluation role |
|---|---|---|
| [Coder](https://github.com/coder/acp-go-sdk) | Typed client/agent APIs; README install example uses `v0.13.5` | Baseline candidate; AgentAPI's archive does not imply this separate SDK is archived |
| [Caelis Labs](https://github.com/caelis-labs/acp-go-sdk) | README uses `v1.5.0`, pins ACP v1 schema `v1.25.0`, and documents stdio process management and Go/TS/Rust interoperability tests | Compare process cleanup, cancellation, notification ordering and adapter compatibility |

Those are documented examples at review time, not our chosen dependency
versions. Record the actual release, commit and negotiated capabilities in
the spike results. Use the official TS SDK as a reference probe if the Go
results differ; a production TS sidecar would need a separate decision.

OpenAI's native App Server is a useful comparison baseline: it exposes
threads, turns, streamed events, approvals and usage updates. If ACP hides a
capability needed for supervision, compare against this native interface
before inventing a replacement protocol.
[Official App Server documentation](https://learn.chatgpt.com/docs/app-server).

ACP is not a way to attach automatically to today's tmux CLI process.
Interactive `TerminalSession` and a managed agent conversation are separate
backends. Keep provider session identifiers distinct from our logical run
and physical execution identifiers. Loading a previous ACP conversation is
optional and requires `loadSession`; it does not prove that a running tool
survived a process restart.
[Session setup](https://agentclientprotocol.com/protocol/v1/session-setup).

ACP cancellation targets a prompt turn. The client must also resolve pending
permission requests as cancelled. Our stop and budget guarantees additionally
require verified termination of the execution's child processes, with a
bounded escalation path; an acknowledgement alone is insufficient.
[Prompt-turn cancellation](https://agentclientprotocol.com/protocol/v1/prompt-turn).

## Staged work and evidence required

These are future work items. Write each implementation spec and task plan
when its prerequisite is satisfied; keep Phase 1 and auth checkboxes intact.

- [x] **Native Codex terminal adapter, after the current delivery sequence.**
  Add `go/internal/worker/agents/codex.go`, register `codex`, and extend
  `agents_test.go` and worker configuration documentation. Reuse
  `AgentCommand()` and the existing tmux runtime. Verify lookup and sorted
  capabilities under `-race`, then exercise input, resize, reconnect and
  agent mismatch in the browser with a real Codex CLI. Use a different tmux
  name for a different agent; do not repurpose a live Claude session.
  *Done 15 Oct (`agents/codex`): checked with Codex CLI 0.162.1 through the
  real control plane, worker and tmux: input, resize, reconnect without
  restarting the agent, and the mismatch refusal.*

- [ ] **ACP compatibility spike before extending `worker.proto`.**
  Use a disposable standalone Go module under
  `experiments/acp-compatibility/`, separate from production dependencies.
  Exercise both adapters with both Go SDKs. First use a deterministic mock,
  then real authenticated adapters in a scratch repository. Verify
  initialization, session creation, a prompt, tool events, completion and
  file changes. Exercise allow, deny, repeated requests, cancellation while
  awaiting approval and cancellation during a long-running child command.
  Disable unimplemented filesystem and terminal client capabilities; test
  path confinement for every callback later enabled. Record unsupported
  features explicitly, including extension requirements and usage gaps.
  Test control-plane disconnection separately from adapter/worker restart:
  the former must leave local work running within its limits; the latter
  needs evidence of session reload, reconciliation and child cleanup. No
  terminal/ACP session synchronization is an acceptance criterion.
  *Partly done 15 Oct (`experiments/acp-compatibility/`, see its
  RESULTS.md): both SDKs pass the 22-cell mock matrix, and both real
  adapters pass the handshake. Real prompts, usage, file changes, recovery
  and loadSession are not yet tested: they spend model quota and need the
  owner's go-ahead.*

- [ ] **Managed-run state and recovery design, informed by the spike.**
  Settle the minimum useful AgentRun/Execution/Lease model in
  `docs/architecture/state-model.md` before any migrations. Include account
  ownership, dispatch identity, idempotency, fencing, reconnect reporting,
  stale results, approval scope/expiry and cancellation intent versus
  observed termination. Specify event ordering, replay/deduplication and
  recovery when the control plane is absent. Durable structured events need
  their own retention/redaction policy; they are not permission to persist
  terminal input or output. Negotiate managed-run worker features and make
  protobuf additions only after the model and capabilities are settled.

- [ ] **First supervised run: workspace, runtime, limits and review together.**
  Use a Git worktree/branch per execution and evaluate
  `github.com/moby/moby/client` behind a worker runtime boundary. The current
  [Moby example](https://github.com/moby/moby/blob/master/client/README.md)
  uses this import. Verify the worker host's Linux/arm64 support, daemon API
  compatibility, mounts, resource limits and execution cleanup. Define access
  to shared Git metadata without exposing sibling worktrees. Keep the
  runtime socket, worker credentials and unrelated host directories outside
  the agent container. A worktree prevents branch collisions; container
  restrictions provide the execution boundary. Enforce wall-clock deadlines
  locally during control-plane outages and stop the complete execution.
  Test usage reporting before offering token limits; asynchronous counters
  are monitoring, and a strict cost ceiling requires enforcement on the
  model-request path or a provider-supported hard cap. Label unsupported
  limits honestly. Show outcome, stop reason, approvals, usage and a
  worker-generated Git diff with react-diff-view. Include untracked files,
  binary files, renames and bounded rendering of large diffs. Verify two
  executions cannot write each other's worktrees and that cancel preserves
  partial work. This milestone delivers the product's first payoff.

- [ ] **River only when restart-safe asynchronous dispatch is required.**
  Keep the queue client and processors entirely inside the control plane;
  remote workers and the Python service never connect to Postgres. Design
  queue migrations and the store transaction boundary before transactional
  enqueue. Test the crash after a remote worker accepts a command but before
  the queue job completes: retry must reconcile the existing execution,
  rather than start it again. Execution leases and fencing remain ours.
  River documents transactional enqueue, retries and uniqueness, not our
  remote-execution semantics. [River](https://github.com/riverqueue/river).

- [ ] **Hardening and additional providers when the need is concrete.**
  Evaluate gVisor/VM isolation before untrusted execution, with the actual
  agents, Git, test runners, network policy and host architecture. Start
  approvals with a small typed Go policy layer; revisit OPA for configurable
  policy requirements. Add OpenCode or OpenHands as providers only when the
  first two expose a stable shared boundary. Compare Hatchet only if the
  workflow requirements justify a separate service; do not add two queue
  systems by default.

The review design must also resolve an existing proposal conflict:
`docs/execution-model.md` says source never transits the control plane, while
a browser diff necessarily contains source. Decide the authorized bulk
artifact path, ownership checks and retention before implementing that
view. Keep large diffs/transcripts out of the heartbeat/control channel.

## References to study and dependencies to avoid

Study OpenHands' conversation/events/workspace boundaries while designing
managed runs. Its SDK supports local and remote ephemeral workspaces, while
its separate Automation Service owns scheduling and dispatch and is marked
beta. Adopting that backend would overlap our control plane and introduce a
second scheduling system.
[SDK](https://github.com/OpenHands/software-agent-sdk),
[Automation Service](https://github.com/OpenHands/automation).

| Project | Verified status on review date | Treatment |
|---|---|---|
| [Coder AgentAPI](https://github.com/coder/agentapi) | Archived 2026-09-13; README says deprecated and unmaintained | No dependency; terminal interpretation also conflicts with D-002 |
| [Original Daytona](https://github.com/daytonaio/daytona) | README says development moved private in June 2026; archived 2026-10-03 | No foundational dependency |
| [Original Zed Codex ACP](https://github.com/zed-industries/codex-acp) | Archived 2026-07-22; points to the ACP organization successor | Evaluate the successor listed above |
| [Vibe Kanban](https://github.com/BloopAI/vibe-kanban) | README announces sunsetting | Workspace/diff/review UX reference only |
| [Vibe Kanban Indie](https://github.com/dexloom/vibe-kanban-indie) | Independent fork explicitly targets a single developer, without auth | UX reference; not a substitute for D-009 ownership and enrollment |

No extra dashboard, editor, workflow engine or agent harness is needed for
the current milestones. Recheck maintenance and exact-release compatibility
when a candidate reaches its adoption gate.
