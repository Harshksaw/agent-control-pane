# ACP compatibility spike

This is a disposable, standalone Go module. It compares the two Go ACP SDKs
against a deterministic mock agent and against the real Claude and Codex ACP
adapters, using a handshake only. Production code must not import it. The
findings are in [RESULTS.md](RESULTS.md).

Linux only: the harness reads `/proc`. It needs Go 1.26:

```sh
export GOTOOLCHAIN=go1.26.0   # the system go is 1.22
```

## Run

```sh
# Mock matrix: 2 SDKs x 11 scenarios. No network, no model.
# Writes results/mock-matrix.{md,json} and results/transcripts/mock/.
go run ./cmd/spike

# Also probe the real adapters: initialize + session/new only, never a prompt.
# Needs npx, network, and signed-in Claude Code / Codex CLIs.
# Writes results/real-adapters.{md,json} and results/transcripts/real/ (emails and org redacted).
go run ./cmd/spike -real

# Real adapters only, at chosen versions.
go run ./cmd/spike -mock=false -real \
  -claude @agentclientprotocol/claude-agent-acp@0.90.0 \
  -codex  @agentclientprotocol/codex-acp@2.2.2
```

Set `ACP_SPIKE_VERBOSE=1` to see the mock agent's stderr.

## Test

```sh
go vet ./...
go test -race ./...                          # mock matrix + unit tests
ACP_SPIKE_RESULTS=$PWD/results go test -race ./internal/matrix   # also rewrite results/mock-*
ACP_SPIKE_REAL=1 go test ./internal/matrix -run TestRealHandshake -v
```

`TestMockMatrix` fails on any failed check. It also fails if a mock agent
(matched by exact executable path) or any child the mock started (matched by
the `ACP_SPIKE_MOCK_CHILD=1` environment entry) is still alive afterwards, or
if, after waiting, more than two goroutines above the starting count remain.

## Layout

| Path | What |
|---|---|
| `mockagent/` | Deterministic ACP v1 stdio agent, built with the Caelis SDK. The prompt `scenario:<name> k=v` chooses: `reply chunks=N`, `tool`, `permission count=N [ctx=turn]`, `long-child pidfile=P [ignore-cancel=1]`. |
| `client/coder/` | Driver for `github.com/coder/acp-go-sdk v0.13.5`. The SDK has no process management, so launch and stop are harness code in the style of the SDK's example. |
| `client/caelis/` | Driver for `github.com/caelis-labs/acp-go-sdk v1.5.0`. Uses the SDK's `transport/stdio` launch and shutdown. |
| `internal/harness/` | SDK-neutral scenarios, the event recorder, and the permission broker (allow, deny or hold). |
| `internal/proctree/` | `/proc` tree snapshots, liveness checks by PID plus start time, and tree kill. It never signals its own process group. |
| `internal/wire/` | NDJSON tap between each SDK and the pipes. Transcripts come from here, as does the detection of fields an SDK drops. |
| `internal/matrix/` | Runs the mock matrix and the real probe, and writes the reports. |
| `cmd/spike/` | CLI runner. |
| `results/` | Evidence from the 2026-10-15 run. |

## Safety notes

- The real probe never sends `session/prompt`. Each run asserts this from the
  wire transcript (`promptSent: false` in `results/real-adapters.json`).
- Every run snapshots the agent's process tree before shutdown. Anything the
  SDK leaves behind is killed and reported.
