# State model

This document records the entities the control plane persists, and which it
does not yet. The bootstrap migration gates new tables on this file, so an
entity appears here before it appears in SQL.

## Implemented and persisted

These have tables in `00001_workers_sessions_events.sql` and run today.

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

## Approved, not yet implemented

The design below is settled, so it meets the migration gate, but no table
exists yet. Task 2 of the Phase 1 plan adds it.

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

## Not designed yet

Objective, WorkUnit, AgentRun, Execution, Lease, Checkpoint, Artifact and
Knowledge are named in `go/internal/domain` as empty packages. They remain
undesigned, and no table may be added for them on the strength of this
document. They need their own state model, covering at minimum: how an
Objective relates to the machine that runs it, and how lease generations fence
a stale worker.
