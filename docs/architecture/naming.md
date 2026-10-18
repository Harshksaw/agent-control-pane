# Naming

Every name has exactly one owner, which is the file where it's defined. Other
code gets the name by generation or by import, never by retyping it. Where a
hand-written copy can't be avoided, a test checks it against the owner.

Read this before you name anything that will be stored, sent over the wire,
or shown to a user.

## Where names live

| Kind of name | Owner | Other languages get it by | Guarded by |
|---|---|---|---|
| Worker protocol messages, fields, enums | `protocol/proto/orchestrator/worker/v1/*.proto`, and the supervised-runs messages it carries in `protocol/proto/orchestrator/execution/v1/*.proto` | `task generate`: Go, TypeScript, Python | `buf breaking`, generated-code drift check, contract fixtures in `tests/contract/` |
| REST paths, request and response shapes, API enums | `protocol/openapi/` | `task generate`: TypeScript client (`schema.gen.ts`) | Generated-code drift check |
| ID prefixes (`worker_`, `wsess_`, `tsess_`, ...) | `go/internal/platform/ids/ids.go` | Copied into SQL `CHECK` constraints | `TestMigrationIDPrefixesAreKnown` |
| Event types and subject kinds | `go/internal/controlplane/events/events.go` | Go only, for now | — |
| Agent adapter names (`agent_type`, `RO_AGENT`) | The worker adapter registry, `go/internal/worker/agents` (Task 5) | Stored as text in `terminal_sessions.agent_type` | `agents.Get` errors on an unknown name (Task 5); the worker refuses an unknown `RO_AGENT` when it starts the session (Task 7) |
| Worker and session states | Go domain types, and proto enums when they cross the wire | Generated from proto | Generated-code drift check |

**Rule for a new shared name:** if the browser or Python needs it, define it in
proto or OpenAPI so the other languages get it generated. If only Go needs it,
define it as a Go constant in the owning package.

## Current names

| Concept | Go | ID prefix | Table | Event types |
|---|---|---|---|---|
| Machine | `worker.Worker` | `worker_` | `workers` | `worker.registered`, `.renamed`, `.icon_changed` |
| One worker connection | `WorkerSession` | `wsess_` | `worker_sessions` | `worker.session_opened`, `worker.session_ended` |
| Ledger entry | `events.Event` | `evt_` | `events` | — |
| Interactive terminal on a worker | `TerminalSession` | `tsess_` | `terminal_sessions` | `terminal_session.started`, `.exited`, `.input_sent` |
| Person who signs in | `Account` | `acct_` | `accounts` | `account.created`, `.login_succeeded`, `.login_failed`, `.password_reset` |
| One signed-in browser or CLI | `LoginSession` | `login_` | `login_sessions` | `login_session.revoked` |
| One-time code that joins a worker | `JoinCode` | `join_` | `join_codes` | `worker.joined` (when used) |
| A worker's long-term secret | `WorkerCredential` | `wcred_` | `worker_credentials` | `worker.credential_revoked` |
| A new machine waiting for browser approval (D-029) | `workers.ConnectRequest` | — (user code `XXXX-XXXX`, poll token `rocp_`) | none, in memory | `worker.connect_approved` (subject: the account) |
| What the owner asked an agent to do | `execution.AgentRun` | `arun_` | `agent_runs` | — |
| One attempt at a run on its worker | `execution.Execution` | `exec_` | `executions` | `execution.started`, `.tool_call_started`, `.tool_call_finished`, `.approval_asked`, `.approval_answered`, `.usage_reported`, `.limit_reached`, `.cancel_requested`, `.events_dropped` (the gap event), `.ended` |
| One time the agent asked before acting | `approval.Request` | `appr_` | `approval_requests` | (on the execution) |

`Account`, `LoginSession`, `JoinCode` and `WorkerCredential` are approved
(D-015); their tables arrived in Task 2 of
`docs/superpowers/plans/2026-10-12-accounts-and-worker-joining.md`.
`AgentRun`, `Execution` and `ApprovalRequest` are approved (D-021); their
tables are migration `00004_runs.sql`.
A login session is `login_`, not `lsess_`, which would sit one letter away
from `wsess_` and `tsess_`. Secrets have their own token prefixes, which are
not ids: `rols_` for a login token and `rowk_` for a worker key.

Agent types: `claude-code`, `codex`, `opencode`, `shell`.

Terminal session states (proto `SessionStatus.State`): `STARTING`, `RUNNING`,
`EXITED`.

## Conventions

- **Tables** are plural snake_case: `terminal_sessions`.
- **Event types** are `<subject>.<past_tense_verb>`: `terminal_session.started`.
- **ID prefixes** are short and lowercase, and different enough to tell apart
  in a log. Avoid one-letter differences such as `asess_` next to `wsess_`.
- **Agent types** are lowercase kebab-case, and identical to the `RO_AGENT` value.
- **Name for what the thing is, not what runs in it.** No agent or vendor name
  goes into an entity, table, prefix or event (D-003).

## Retired names

These must not come back in code. `task lint:names`, part of `task lint`,
fails if they appear outside `docs/`. It skips generated `*_pb2.py` files,
whose escaped descriptor bytes give false matches (`\x0csessionInput`); the
`.proto` source and the `.pyi` stubs are still checked. CI does not run it yet: that needs a
`- run: task lint:names` step in `.github/workflows/ci.yml`.

| Retired | Use instead |
|---|---|
| `csess_`, `ClaudeSession`, `claude_sessions`, `claude_session.*` | `tsess_`, `TerminalSession`, `terminal_sessions`, `terminal_session.*` |

When you retire a name, add it here and to the pattern in the `lint:names`
task in `Taskfile.yml`.
