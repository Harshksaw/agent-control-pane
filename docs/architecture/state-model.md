# State model

This document records the entities the control plane persists, and which it
does not yet. The bootstrap migration gates new tables on this file, so an
entity appears here before it appears in SQL.

## Implemented and persisted

Worker, WorkerSession and Event have tables in
`00001_workers_sessions_events.sql`; TerminalSession has its table in
`00002_terminal_sessions.sql`.

### Worker

A machine that can run agents. Identity is a stable opaque `worker_...` id,
generated once and persisted by the worker itself. Hostnames are descriptive
and never identifying.

### WorkerSession

One connection from a worker, `wsess_...`. A worker has at most one open
session, enforced by a partial unique index. Sessions carry heartbeats and end
with a reason. Their history is kept because it answers "where was this
worker, and when".

### Event

One entry in the append-oriented ledger, `evt_...`. Each records a typed,
versioned fact about a subject (`subject_kind`, `subject_id`) with a JSON
payload. Events sit alongside the normal tables as history and audit; they are
not the source of truth for current state.

### TerminalSession

One long-lived interactive agent session on a worker, `tsess_...`. It is named
by a tmux session name and runs in a workspace directory. A TerminalSession
outlives both the WorkerSession and the control plane: tmux owns the process,
and the row records that the session exists, not that anyone is watching it.

At most one live TerminalSession may exist per `(worker_id, tmux_name)`,
enforced by a partial unique index, mirroring WorkerSession.

The name is deliberately not agent-shaped: a TerminalSession may run Claude
Code, Codex or a plain shell. Which one is recorded in `agent_type`, the
adapter name the worker runs (the same value as `RO_AGENT`: `claude-code`,
`codex`, `shell`), fixed when the row is created. Finding a live session
whose `agent_type` differs from the worker's configured agent is an error,
never a silent reuse.

Terminal output is **not** state. It is never stored; tmux's scrollback is the
only history, read on demand with `capture-pane`. Terminal input is not stored
either — only the number of bytes sent, in the event ledger.

## Approved, not yet built

For D-009 (accounts and worker joining), approved by the owner on 12 Oct
2026 (D-015). Design:
`docs/superpowers/specs/2026-10-12-accounts-and-worker-joining-design.md`.
The id prefixes are reserved in `go/internal/platform/ids`. The tables arrive
with Task 2 of `docs/superpowers/plans/2026-10-12-accounts-and-worker-joining.md`,
and each entity moves to "Implemented and persisted" when that merges.

### Account

A person who signs in, `acct_...`. Holds an email, unique regardless of case,
and an argon2id password hash. The hash is nullable, so GitHub or Google
sign-in can be added later (design §9) for accounts with no password. Accounts own workers. There is no open
sign-up: the first account comes from first-run setup, and later ones from an
admin command.

### LoginSession

One signed-in browser or CLI, `login_...`. The client holds a random token;
the row holds only its SHA-256, the account, and when it was created, last
seen, expires (30 days) and was revoked. Logout revokes the row, so it takes
effect at once. Rows are kept after expiry for audit; a cleanup job may delete
old ones later.

### JoinCode

A one-time code that lets a machine join an account as a worker, `join_...`.
Stored as SHA-256 with the account, an expiry of 15 minutes, and, once used,
when and by which worker. A code works once.

### WorkerCredential

The long-term secret a worker presents on every connection, `wcred_...`.
Stored as SHA-256 with the worker, and when it was created, last used and
revoked. At most one live credential per worker, enforced by a partial unique
index, mirroring WorkerSession. Re-joining revokes the old one and issues a
new one, so the history of a worker's keys is kept.

### Worker (changed)

Gains `account_id`, the owning account. Null for a worker that has never
joined; such a worker cannot connect once Task 8 lands. The ownership chain
is account → worker → terminal session: a TerminalSession needs no owner
column of its own.

## Not designed yet

Objective, WorkUnit, AgentRun, Execution, Lease, Checkpoint, Artifact and
Knowledge are named in `go/internal/domain` as empty packages. They remain
undesigned, and no table may be added for them on the strength of this
document. They need their own state model, covering at minimum: how an
Objective relates to the machine that runs it, and how lease generations fence
a stale worker.
