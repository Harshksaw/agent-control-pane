# Run Control

A self-hosted control plane for running coding agents across your own machines.
A worker daemon (`ro-worker`) on each machine dials home over an outbound WebSocket,
so nothing needs an inbound port or public SSH. The control plane owns all durable
state and is the only component that talks to PostgreSQL.

The repository is `agent-control-pane`; internal binaries, environment variables,
and packages use `remote-orchestrator` / `ro`.

## Architecture

```text
              Next.js Web Dashboard (apps/web, :3000)
                              |
                              v
                Go Control Plane (cmd/control-plane, :8080)
                 authoritative state, session hub, runs
                              |
                +-------------+-------------+
                |                           |
                v                           v
      PostgreSQL (store)          Python Context Engine (:8090)
      terminal_sessions, runs,    advisory, optional
      approvals, workers, ledger
                ^
                | outbound TLS WebSocket + protobuf
                | (zero inbound ports on worker)
                |
          Go Worker (ro-worker) on your compute machines
          ├── tmux sessions (interactive workspaces)
          └── ro-run scopes (supervised autonomous runs)
```

The direction of every arrow is enforced by linters:
- `go/.golangci.yml` prevents workers, the CLI, and domain packages from importing the database or transports directly.
- The control plane is the sole component permitted to touch PostgreSQL.

## What Runs Today

Run Control provides two complementary execution modes for coding agents (Claude Code, OpenAI Codex, OpenCode, and a plain shell):

### 1. Interactive Workspaces
- **Raw PTY terminal stream:** Attach to the agent's real terminal in any browser. What you see is exactly what the agent draws—bytes pass through unchanged and are never parsed or stored.
- **tmux persistence:** Sessions live inside tmux on the worker. Close your browser tab or switch devices, and reattach anytime with full scrollback intact.
- **Multi-agent tabs:** Run several agents simultaneously across different folders in named tabs. Tab titles and your last selected tab are remembered across all your devices.
- **File Explorer & Markdown preview:** Browse repository files read-only and preview documentation side-by-side with your active terminal.
- **Context slot (`.ro-context/`):** Drag and drop files or paste clipboard content directly into the agent's active workspace folder without shell gymnastics.
- **Native usage reader:** Inspect token consumption and estimated costs for Claude Code, Codex, and OpenCode, extracted directly from local agent logs without third-party plugins.

### 2. Supervised Autonomous Runs
- **Isolated execution:** Runs execute in clean Git worktrees under a dedicated unprivileged system user (`ro-run`) with systemd scope lifecycle management.
- **Five-second review:** When a run finishes, the review page answers the five critical questions immediately: what it was asked, outcome & stop reason, what it changed, what it cost, and what it asked permission for.
- **Zero-storage Git diffs:** Inspect live, unified Git diffs streamed on demand from the worker. Diffs are never permanently stored in the control plane database.
- **Human-in-the-loop approvals:** Sensitive tool calls trigger real-time approval prompts with countdown timers. Review and allow or deny operations per run or across all runs in the navbar's Approvals Inbox.
- **Worker-level control:** Supervised runs are disabled by default and enabled per worker with `ro-worker runs on`.

### 3. Fleet Operations & Security
- **Outbound dials only:** Workers connect out over TLS. No firewall openings, no port forwarding, no public SSH.
- **Signed releases & self-update:** Workers check cryptographic Ed25519 signatures before self-updating or installing binaries.
- **Hardened production builds:** Production services run as unprivileged system users; builds are isolated under `ro-build` with root-owned deployment directories.
- **Worker controls:** Check for updates, update now, restart, drain, or remove workers directly from the dashboard. Tag workers and filter your fleet with `?tag=`.

## Add a Machine as a Worker

On your machine (Linux or macOS), run the single-line installer:

```sh
curl -fsSL https://cockpit.harshsaw.ca/downloads/install.sh | sh
```

The installer:
1. Verifies release cryptographic signatures using OpenSSL.
2. Checks for `tmux` (installs if missing) and your chosen coding agent.
3. Prints an approval link (e.g. `https://cockpit.harshsaw.ca/connect?code=XXXX-XXXX`).
4. Approving in your browser mints a machine credential and starts `ro-worker` as a systemd user service.

For headless scripts, generate a code via **Add worker** on the dashboard:

```sh
curl -fsSL https://cockpit.harshsaw.ca/downloads/install.sh | sh -s -- --code XXXX-XXXX
```

### Enabling Supervised Runs

To allow a worker to execute autonomous runs:

```sh
# 1. Set up the isolated execution user (Linux)
sudo ro-worker setup-run-user

# 2. Sign in your provider token (e.g. for Claude Code)
claude setup-token
ro-worker sign-in claude-code

# 3. Enable supervised runs on the worker
ro-worker runs on
ro-worker runs status
```

Step-by-step setup guide and troubleshooting: **[docs/install.md](docs/install.md)**.

## Local Development

### Requirements
- Go 1.23+
- Node 22+ with pnpm 10+ (`corepack enable`)
- Python 3.12+ with [uv](https://docs.astral.sh/uv/)
- Docker with Docker Compose
- [Task](https://taskfile.dev) runner

### Quickstart

```bash
task setup      # configure environment and install dependencies
task infra:up   # start development PostgreSQL container on :5440
task dev        # run control plane, web dashboard, and context engine
```

Open <http://127.0.0.1:3000> to access the dashboard.

To start a local worker for development:

```bash
task dev:worker
```

### Everyday Commands

```bash
task test          # run all test suites (Go race detector, vitest, pytest)
task lint          # run linters (golangci-lint, eslint/tsc, ruff/mypy)
task fmt           # format code in place
task build         # build production binaries and web bundle
task generate      # regenerate protobuf bindings and OpenAPI client
task db:migrate    # run database migrations
task infra:down    # stop development PostgreSQL container
```

## Security & Failure Boundaries

Run Control is designed around explicit failure models rather than unrealistic sandbox claims:
- A supervised agent cannot access `ro-agent`'s home directory, the worker's private key, host SSH keys, or control plane credentials.
- Terminal output is never stored on the control plane; keystrokes are counted, never recorded.
- In-memory WebSocket hub relays frames directly between browser viewers and the worker runtime.
- For complete boundary details, see [What this does not protect you from](docs/architecture/failure-model.md#what-this-does-not-protect-you-from).

## License

All rights reserved. Proprietary early software.
