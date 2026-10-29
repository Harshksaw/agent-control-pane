# Remote Orchestrator

A self-hosted control plane for running coding agents across your own machines.
A worker daemon on each machine dials home over an outbound WebSocket, so
nothing needs an inbound port. The control plane owns all durable state and is
the only component that talks to the database.

Working name, early, not yet open sourced. The repository is
`agent-control-pane`; everything inside it is named `remote-orchestrator` /
`ro`.

## Shape

```
              Next.js web (3000)
                     |
                     v
          Go control plane (8080)  ---->  Python context engine (8090)
           authoritative state             advisory, no database access
                     |
                     v
               PostgreSQL (5440 in development)
                     ^
                     | outbound WebSocket + protobuf
                     |
              Go worker (ro-worker)
```

The direction of every arrow is enforced by linters, not just convention:
`go/.golangci.yml` denies the imports that would let a worker, the CLI or the
domain model reach the database or a transport, and `python/pyproject.toml`
bans `psycopg`, `asyncpg` and `sqlalchemy` outright.

## What works today

One vertical slice: a machine can become a worker and the system can tell you
whether it is alive.

- Stable worker identity, generated on first run and persisted in the worker
  state directory.
- Registration and session lifecycle over the worker protocol (protobuf over
  WebSocket at `/worker/v1/connect`), with version and capability negotiation.
- Heartbeats, session timeout, and superseded sessions when a worker
  reconnects. A worker is a durable machine; a session is one disposable
  connection.
- Reconnection with capped exponential backoff and full jitter, surviving
  control-plane restarts.
- PostgreSQL persistence for `workers`, `worker_sessions` and `events`, with a
  shared contract suite that runs against both the Postgres and in-memory
  stores.
- An append-oriented event ledger alongside normal tables — history and audit
  without full event sourcing.
- Read-only REST API, a `ro` CLI, and a web page that polls system status.

## What does not exist yet

Projects, objectives, work units, agent runs, executions, leases, checkpoints,
approvals, scheduling, artifacts and knowledge are **design placeholders**.
Most are a `doc.go` stating the intended invariants with no implementation
behind them, and their API routes return `501`. The conceptual hierarchy they
will model is Project > Objective > WorkUnit > AgentRun > Execution.

On the Python side, `context_core` and the `context_engine` service are real
but thin; `retrieval`, `belief_engine` and `evals` are placeholders.

So today the system can answer *which machines are connected*, but not yet
*run this objective on that machine*.

## Roadmap

In progress: **Phase 1**, a browser tab showing a Claude Code session that runs
in tmux on your own VPS. The full map, with architecture, build order, the
path of one keystroke, every task's state and the risks ahead, is in
[`docs/roadmap.md`](docs/roadmap.md).

```mermaid
flowchart LR
    F["Foundation<br/>protocol, workers,<br/>heartbeats, CI"] --> G["Groundwork<br/>TerminalSession,<br/>shared context"]
    G --> P1a["Phase 1 · Tasks 1–5<br/>schema, messages,<br/>pty + tmux, adapter"]
    P1a --> P1b["Phase 1 · Tasks 6–11<br/>wiring, runtime,<br/>browser terminal"]
    P1b --> V(["First test<br/>on the VPS"])
    V --> D["Deploy v0<br/>Tailscale only"]
    D --> A["Accounts +<br/>worker joining"]
    A --> P["Public hosting,<br/>worker package"]

    classDef done fill:#e2f2e8,stroke:#2c7a4b,color:#17212b
    classDef now fill:#fbf0d6,stroke:#9a6a07,color:#17212b
    classDef next fill:#e3eef6,stroke:#1d5b86,color:#17212b
    classDef later fill:#eceff2,stroke:#6b7782,stroke-dasharray:4 3,color:#3d4852
    class F,G done
    class P1a now
    class P1b,V next
    class D,A,P later
```

Green is merged, amber is partly merged with the rest in review, blue is next,
grey is later.

## Add a machine

On the dashboard, click **Add worker** and run the command it shows on the new
machine:

```sh
curl -fsSL https://cockpit.harshsaw.ca/downloads/install.sh | sh -s -- --code XXXX-XXXX
```

The command does the following:
- Installs `ro-worker`, and `tmux` if it is missing.
- Checks the agent (Claude Code or Codex) and helps you sign it in.
- Joins the machine and, on Linux with systemd, starts it as a service. On
  macOS it prints the command that starts the worker.

Step by step, with sign-in help and troubleshooting:
**[docs/install.md](docs/install.md)**.

Accounts (D-009) protect the dashboard and API. Workers authenticate with
their own key, which they get from a one-time join code. A deployment still
binds everything but nginx to `127.0.0.1` (`infra/deploy/`).

## Requirements

- Go 1.26+
- Node 22+ with pnpm 12 (`corepack enable`)
- Python 3.13+ with [uv](https://docs.astral.sh/uv/)
- Docker with the Compose plugin
- [Task](https://taskfile.dev) to drive the above
- golangci-lint v2 for `task lint`, and [buf](https://buf.build) only if you
  regenerate protocol bindings

## Quick start

```bash
task setup      # .env from .env.example, then pnpm/uv/go dependencies
task infra:up   # PostgreSQL via docker compose, waits for healthy
task dev        # control plane + context engine + web, Ctrl-C stops all
```

Then open <http://127.0.0.1:3000>, or:

```bash
go -C go run ./cmd/ro status
```

Migrations are applied automatically on control-plane start when
`RO_ENV=development`; otherwise run `task db:migrate`.

To attach a worker, in a second terminal. The worker runs the agent inside
tmux, so it needs tmux 3.x installed and `RO_WORKSPACE_DIR` set in `.env` to
the directory the agent should work in:

```bash
task dev:worker
go -C go run ./cmd/ro worker status
```

### Attaching to the session by hand

The agent runs in an ordinary tmux session, so you can watch it over SSH:

    tmux attach -d -t ro-main

Use `-d`. tmux sizes a window to its smallest attached client, so attaching an
80-column SSH window without it will shrink what the browser shows.

## Everyday commands

```bash
task test          # go test -race, vitest, pytest
task lint          # golangci-lint, eslint/tsc/prettier, ruff/mypy, buf
task fmt           # format everything in place
task build         # binaries into ./bin, web build, python dists
task generate      # regenerate protobuf bindings and OpenAPI types
task db:status     # migration status
task infra:down    # stop PostgreSQL (add -- -v to delete the volume)
```

`task test:go` only runs the PostgreSQL contract tests when
`RO_TEST_DATABASE_URL` is set; the local Postgres init script creates that
database for you.

## HTTP surface

Control plane, `127.0.0.1:8080`:

```
GET /health                     liveness, does not touch the database
GET /ready                      readiness
GET /api/v1/system/status       control plane, database, context engine, worker counts
GET /api/v1/workers             registered workers with derived online state
GET /api/v1/workers/{id}        one worker and its current session
GET /worker/v1/connect          worker WebSocket (protobuf frames)
```

`/api/v1/{projects,objectives,executions,approvals}` are routed but return
`501 Not Implemented`. The spec lives in `protocol/openapi/public/v1/openapi.yaml`
and generates `@ro/api-client`.

Context engine, `127.0.0.1:8090`: `GET /health`, `GET /ready`.

## Layout

```
go/           control plane, ro-worker daemon, ro CLI
  cmd/        entry points
  internal/   controlplane/, domain/ (pure), worker/, platform/, transport/
  gen/        generated protobuf bindings — do not edit
python/       uv workspace: context_engine service, shared packages
apps/web/     Next.js dashboard
packages/ts/  @ro/api-client, @ro/protocol, @ro/ui, @ro/config
protocol/     buf-managed .proto and the public OpenAPI spec
infra/        local environment assets (PostgreSQL init)
tests/        cross-language contract fixtures
```

Configuration is environment variables only, all prefixed `RO_`. See
`.env.example`, which documents every variable each component reads.

## Design

- [`docs/product.md`](docs/product.md) — what this is for, who it is for, and
  the rule that decides what gets built: a feature that kills none of the four
  fears is a plugin.
- [`docs/execution-model.md`](docs/execution-model.md) — how work is proposed to
  reach a machine the control plane does not own. A proposal, not a description;
  nothing in it is implemented.

Both predate the current architecture and were recovered from an unmerged
branch. They carry a note saying so.

## Caveats

- Restarting the control plane ends every open worker session and relies on
  workers reconnecting. That is correct for exactly one control-plane instance,
  which is the only supported topology right now.
- The worker daemon is structured to run unattended under systemd, launchd or a
  Windows service, but the packaging to install it that way does not exist yet.
- Several code comments cite ADR numbers and paths under `docs/architecture/`.
  Those documents have not been written; the rules they name are the ones
  encoded in `go/.golangci.yml` and `python/pyproject.toml`.
