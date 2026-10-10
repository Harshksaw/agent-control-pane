# Decisions

The newest entry goes at the bottom. Each entry gives the decision, the reason,
and what it rules out. To change a decision, add a new entry that supersedes
the old one; don't edit the old one.

## D-001 · 2026-09-30 · tmux runs inside a PTY

The worker `forkpty`s and execs `tmux new-session -A -s <name> <agent>`.
**Why:** tmux provides scrollback, survives worker restarts, and makes dropped
bytes recoverable; the PTY gives correct resize. **Rules out:** pipes only,
`send-keys` without a PTY, and Windows support. Source: the Phase 1 spec, §4.

## D-002 · 2026-09-30 · Nothing parses terminal output

The working/idle/stopped indicator comes from the time since the last output
byte, not from reading the output. **Why:** parsing TUI escape sequences is
fragile and agent-specific. **Rules out:** `DetectState(output)`. Structured
agent events must come from a side channel, such as the agent's own
machine-readable mode or hooks.

## D-003 · 2026-10-10 · Agent-neutral session entity

`ClaudeSession` / `csess_` / `claude_sessions` / `claude_session.*` are
renamed to `TerminalSession` / `tsess_` / `terminal_sessions` /
`terminal_session.*` (PR #5). **Why:** the same terminal runs Claude Code,
Codex or a shell, and ids are durable; renaming after Task 2 would need a
data migration. "Terminal" rather than "agent" keeps `AgentRun` free for
orchestration, and `asess_` would look too much like `wsess_`.

## D-004 · 2026-10-10 · `agent_type` uses the adapter name

Each session row stores `agent_type`, set when the row is created. Its value
is the same string as `RO_AGENT`: `claude-code`, `codex`, `shell`.
**Why:** one vocabulary, with no mapping table. **Rule:** if a live session
is found whose `agent_type` differs from the worker's configured agent, that
is an error, not a reuse. The check lands with Task 8.

## D-005 · 2026-10-10 · Session handshake and routing (to design)

The Phase 1 plan has gaps that must be closed before Task 2:

- The worker never learns its session id (Task 7 uses `r.sessionID`, which
  is never set).
- Nothing in production calls `sessions.Service.Ensure`.
- There is no registry from worker id to its live connection, which Task 9
  needs in order to send messages to the worker.
- Incoming `SessionOutput`, `SessionSnapshot` and `SessionStatus` aren't
  routed to the browser hub or to the session service.
- The browser has no way to find the session id it should open.

**Agreed direction:**

- The worker sends `SessionAnnounce{tmux_name, workspace_dir, agent_type}`.
  The control plane finds or creates the row and replies
  `SessionAssigned{session_id}`.
- Add a connection registry for connected workers, with one writer per
  connection.
- Route incoming worker messages by type. A process exit is reported as
  `SessionStatus` with `STATE_EXITED`; there is no separate `SessionExited`
  message.
- Discovery uses `GET /api/v1/workers/{worker_id}/sessions`.

That gives 8 protocol messages, all added as new fields.
**Status:** the direction is agreed; the spec and plan aren't updated yet.

## D-006 · 2026-10-10 · Shared context lives in the repo

Plans, decisions and progress are written to `AGENTS.md` and `docs/context/`
so that Claude Code, Codex and other agents work from the same facts.
`CLAUDE.md` imports `AGENTS.md`. **Why:** chat history isn't visible to other
agents or to later sessions.

## D-007 · 2026-10-10 · One owner per name, using the existing contracts

Every name (ID prefix, event type, agent type, state, message) is defined in
one file. Other languages get it from the existing proto and OpenAPI codegen,
not from a new `names.yaml` generator. Go-only names stay as Go constants in
their package. Where a hand-written copy can't be avoided, a test guards it,
such as `TestMigrationIDPrefixesAreKnown` for SQL `CHECK` prefixes. Retired
names are banned by `task lint:names`. The map of what is defined where is
`docs/architecture/naming.md` (PR #5). **Why:** proto and OpenAPI already
generate Go, TypeScript and Python code, with drift checks in CI; a second
generator would overlap with them. **Rules out:** retyping a shared name in
another language.
