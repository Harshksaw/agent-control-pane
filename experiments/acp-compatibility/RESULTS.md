# ACP compatibility spike: results

Run on 2026-10-15, linux/arm64, Go 1.26.0. This spike answers the checklist item
"ACP compatibility spike before extending `worker.proto`" in
`docs/research/2026-10-13-open-source-fit.md`. It is evidence for a decision,
not production code. Every claim below links to a file under `results/` that
the runs produced. Claims based only on reading source are marked **(source)**.

## What was tested

| Area | How |
|---|---|
| Two Go client SDKs | `github.com/coder/acp-go-sdk v0.13.5` and `github.com/caelis-labs/acp-go-sdk v1.5.0` (stable schema 1.25.0). Each has a thin driver in `client/coder` and `client/caelis`. Both drivers run the same scenario code in `internal/harness`. |
| Mock agent | `mockagent/`, built with the Caelis SDK. It is deterministic, has no model, and the prompt text picks the scenario. |
| Mock matrix | 11 scenarios × 2 SDKs. Each cell starts a fresh agent process and ends with a `/proc` check that no process survived. → `results/mock-matrix.md`, with wire transcripts in `results/transcripts/mock/` |
| Real adapters | `@agentclientprotocol/claude-agent-acp@0.90.0` and `@agentclientprotocol/codex-acp@2.2.2`, each started with `npx -y`. The probe sent `initialize` and `session/new` and nothing else. It did not send `session/prompt`; the wire transcript confirms that. It ran twice with the same result. → `results/real-adapters.md` |
| Hygiene | `go vet ./...` is clean. `go test -race -count=3 ./...` passes. Leak checks use `/proc`. The goroutine count returned to its baseline: 2 before, 2 after. |

The client advertised no filesystem or terminal capability. On the wire, both
SDKs sent `"clientCapabilities":{"auth":{},"fs":{}}`.

## Pass/fail matrix (mock agent)

| Scenario | coder | caelis |
|---|---|---|
| handshake (protocolVersion 1, agentInfo, authMethods, session/new) | PASS | PASS |
| stream-reply (50 chunks in order, 2 ms per handler) | PASS | PASS |
| tool-call (tool_call → update in_progress → update completed) | PASS | PASS |
| permission-allow | PASS | PASS |
| permission-deny | PASS | PASS |
| permission-repeated (allow, deny, allow in one turn) | PASS | PASS |
| cancel while a permission request is pending; client answers `cancelled` | PASS | PASS |
| same, with the agent's SDK withdrawing the request by `$/cancel_request` | PASS | PASS |
| cancel during a long child (`sleep 300` ×2); both child PIDs verified gone | PASS | PASS |
| Prompt stopped by cancelling the Go context (not `session/cancel`) | PASS | PASS |
| escalation against an agent that ignores cancel, SIGTERM and stdin EOF; agent and both children verified gone | PASS* | PASS* |

\* The escalation scenario passes only because the harness snapshots the
process tree before the stop and then kills the leftovers itself. Neither SDK's
own stop removed the whole tree:

| After the SDK's own stop (1 s graceful, then force) | coder | caelis |
|---|---|---|
| agent process | killed | killed |
| child in the agent's process group | **survived** | killed |
| child in its own process group (`Setpgid`) | **survived** | **survived** |

## Differences between the SDKs

**API.**
- Coder's `acp.Agent` interface requires 11 methods. Its `acp.Client`
  interface requires 9, including the filesystem and terminal methods, so a
  client that advertises neither still has to stub them (`client/coder/driver.go`).
- Caelis requires 4 agent methods and 2 client methods. Everything else is an
  optional interface.
- Coder is generated from a schema that includes unstable fields, such as
  `PromptResponse.usage`, `providers`, `sessionCapabilities.fork`, elicitation
  and NES.
- Caelis carries only the stable schema 1.25.0. Draft v2 lives in a separate
  `experimental/v2` package.
- On the real adapters, Caelis's decoder dropped
  `agentCapabilities.providers`, `sessionCapabilities.fork` and Codex's
  `sessionCapabilities.subagents`. Coder dropped only `subagents`. Both dropped
  Codex's unstable `session/new.models`. All of these are in `real-adapters.md`,
  detected by comparing the wire JSON with each SDK's decoded struct. Both
  adapters also expose model, mode and effort through the stable
  `configOptions` field, so the dropped `models` field is not needed.

**Process lifecycle and cleanup.**
- Coder has no subprocess support. Its connection takes an `io.Writer` and an
  `io.Reader`, and has no `Close` or `Wait`; it stops only when the stream
  ends. The harness launch code (`client/coder/driver.go`) follows the SDK's
  example: no process group, and `Process.Kill` to stop.
- Caelis has `transport/stdio`: it launches with `Setpgid`, and
  `Shutdown(ctx)` closes stdin, waits, and then SIGKILLs the process group,
  waiting until the group is empty. It also has `Close`, `Wait` and `Err`, and
  bounded queues.
- Caelis kills the process group even after the agent exits on its own
  **(source: `transport/stdio/process.go`, `release()` → `terminate()`)**. The
  real Claude adapter showed why this matters. Shutdown returned after 25 ms under Coder
  and 44 ms under Caelis. Under Coder, 3 grandchildren were still
  running 3 s later (the GitKraken MCP server from the user's Claude config:
  `node`, `gk`, `gk`), and the harness had to kill them. Under Caelis, 0 were
  left. This happened on both runs.
- Gap in Caelis: `stdio.Process` does not expose the child's PID. The harness
  finds it by tagging the environment and scanning `/proc`
  (`proctree.ChildWithEnv`).
- Neither SDK sets a parent-death signal. During development, one test run's
  harness process was killed by a bug in my own leak-check code. A mock agent
  that Caelis had launched in its own process group survived, re-parented to
  PID 1, and I removed it by hand. The run was not instrumented, so this is an
  observation, not a measured result.

**Notification ordering.** No problems found in either SDK:
- Both deliver `session/update` in wire order.
- In both, `Prompt` returns only after every notification received before the
  response has been handled. The test used 50 chunks with a 2 ms handler each.
- The mock and the real adapters never wrote a `session/update` after a
  `session/prompt` response.
- Both real adapters write `available_commands_update` after the
  `session/new` response. This is allowed, but the client learns the session
  ID only from that response.
- Caelis has `NewSessionWithResponseHook` so routing can be installed before
  later notifications are dispatched. Coder has no equivalent. I did not
  construct the possible routing race under Coder.

**Cancellation.**
- Cancelling through `Cancel` (`session/cancel`) works the same way in both
  SDKs. Answering pending permission requests with `cancelled` is the client
  application's job in both, and both worked.
- When the agent's SDK withdraws a pending request with `$/cancel_request`,
  both client SDKs cancel the handler's context.
- Cancelling the Go context of `Prompt` behaves differently:
  - Coder sends `session/cancel` and `$/cancel_request`.
  - Caelis sends only `$/cancel_request`.
  - Both return `-32800` straight away, so the turn's `stopReason` and its
    final updates are lost. The agent's `{"stopReason":"cancelled"}` reached
    the wire and was dropped.
- The mock stopped under Caelis only because its own (Caelis) agent side maps
  `$/cancel_request` to cancelling the prompt. An agent that ignores
  `$/cancel_request` would not be stopped by a Caelis context cancel.
- When the agent dies, a blocked `Prompt` returns:
  - Coder: `-32603 "peer disconnected before response"`
  - Caelis: `acp: connection closed`

## Real adapters (handshake only)

| | claude-agent-acp 0.90.0 | codex-acp 2.2.2 |
|---|---|---|
| protocolVersion | 1 | 1 |
| loadSession | true | true |
| sessionCapabilities | additionalDirectories, close, delete, fork, list, resume | the same, plus subagents |
| promptCapabilities | image, embeddedContext | image, embeddedContext |
| mcpCapabilities | http, sse | http (acp false, sse false) |
| authMethods | `[]` (relies on the CLI login) | `api-key`, `chat-gpt` |
| auth reporting | `_auth/status_update` extension notification, carrying plan, email and org | same extension |
| session modes | default, acceptEdits, plan, auto, bypassPermissions | read-only, workspace-write, agent, agent-full-access |
| configOptions | mode, model, effort, fast | mode, collaboration_mode, model, reasoning_effort, fast-mode |
| process tree after session/new | 9: npx, sh, node, claude CLI, and the user's MCP server (4) | 5: npx, sh, node, node, codex app-server |
| SDK shutdown time (stdin EOF, then exit) | 25 ms (Coder) / 44 ms (Caelis); Coder leaves the MCP grandchildren running | about 2 s with either SDK; nothing left behind |

- Neither adapter required `authenticate` before `session/new` on this machine.
- Claude's `session/new` starts the full Claude Code CLI with the user's own
  plugins and MCP servers. I read the adapter source before running it to
  confirm `session/new` starts the CLI without a model call **(source)**.
- Codex's `session/new` starts an app-server thread **(source)**.
- Neither SDK delivers `_auth/status_update` to the client unless the client
  registers an extension handler.

Versions: newest non-preview release published at least 24 h before the run.
- `0.91.0` (published 2026-10-15) and the preview builds were excluded.
- codex-acp `2.2.2` declares caret ranges for its dependencies
  (`@openai/codex ^0.160.1`, `@agentclientprotocol/sdk ^1.5.0`), so the exact
  package version does not pin the whole tree.
- claude-agent-acp pins its dependencies exactly
  (`@anthropic-ai/claude-agent-sdk 0.3.296`, `@agentclientprotocol/sdk 1.8.0`).

## Gaps that block the roadmap's managed-run needs

1. **Stop guarantees.**
   - ACP cancellation depends on the agent cooperating. Process groups are not
     a containment boundary: a child that calls `setpgid`/`setsid` survives
     Caelis's group kill, and with Coder every descendant survives.
   - Real adapters build deep trees: 9 processes for Claude before any prompt.
   - A guaranteed stop needs OS-level containment per execution: a cgroup v2
     with `cgroup.kill` (a systemd scope), or, at minimum, a subreaper plus a
     tree snapshot as this harness does. It also needs a policy for when the
     supervisor itself dies.
   - Not tested: whether the adapters' own tool processes (Claude's Bash tool,
     Codex exec) leave their parent's process group. Testing that requires a
     prompt.
2. **Budget and usage.**
   - Not testable without a prompt.
   - **(source)** Both adapters emit `usage_update`, with context `used`/`size`;
     Claude adds `cost` in USD. Claude also puts token totals in the unstable
     `PromptResponse.usage`, which Caelis's typed API drops; Coder decodes it.
   - Nothing in ACP lets the client set a budget. Enforcement means our side
     stops the run, which in turn depends on gap 1.
3. **Recovery.**
   - Both adapters advertise `loadSession` and resume, list, close, delete
     and fork. None of these was exercised.
   - As the research note says, `loadSession` restores a conversation, not a
     running tool. Reconciling after an adapter or worker restart, and keeping
     the run alive when the control plane disconnects, remain untested.
4. **Configuration isolation.** The Claude adapter inherits the user's
   `~/.claude` plugins and MCP servers. A managed run needs explicit control
   of which settings sources it loads.

## Not tested

- Any real-adapter prompt: tool events, permissions, file changes, usage and
  cancellation against Claude or Codex. Each would spend model quota.
- `session/load`, resume, list and fork.
- Control-plane disconnect compared with adapter or worker restart.
- Filesystem and terminal client callbacks, and path confinement.
- Several concurrent sessions in one adapter process.
- The `NewSessionWithResponseHook` routing race under Coder.
- Windows or macOS.
- The official TypeScript SDK as a reference probe. It was not needed: the
  two Go SDKs agreed on everything tested.

## Recommendation: Caelis (`github.com/caelis-labs/acp-go-sdk`), with conditions

Reasons:
- It owns the subprocess lifecycle with a documented shutdown contract:
  graceful, then group SIGKILL, then join. That contract cleaned up the real
  Claude adapter's orphaned MCP grandchildren, which Coder's model left
  running.
- Connections have `Close`, `Wait` and `Err`, and bounded queues.
- Its required interfaces are small; there are no filesystem or terminal stubs
  to write.
- It provides `NewSessionWithResponseHook` for routing session updates.
- It pins its stable schema explicitly.
- Coder has no advantage in behaviour: ordering and cancellation behaved the
  same in every scenario. Coder's one plus is its wider unstable type surface
  (`PromptResponse.usage`, `providers`, `fork`).

Conditions:
- Do not rely on the SDK for stop guarantees. Wrap every execution in a cgroup
  (or an equivalent tree supervisor) and verify termination as this harness
  does.
- Always send `session/cancel` explicitly, never by cancelling the context.
- Get the PID through our own launcher or the environment-tag approach.
- Read the unstable fields we need (usage, models) from raw JSON, using
  `InboundParamsFromContext` or `PrepareClientRequest(...).ObserveResponse`.
- Re-run this matrix before upgrading either the SDK or an adapter.
