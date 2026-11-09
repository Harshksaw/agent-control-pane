# State model

This document records the entities the control plane persists, and which it
does not yet. The bootstrap migration gates new tables on this file, so an
entity appears here before it appears in SQL.

## Implemented and persisted

Worker, WorkerSession and Event have tables in
`00001_workers_sessions_events.sql`; TerminalSession has its table in
`00002_terminal_sessions.sql`. Account, LoginSession, JoinCode and
WorkerCredential, and `workers.account_id`, arrived in `00003_accounts.sql`
for D-009 (approved in D-015; design:
`docs/superpowers/specs/2026-10-12-accounts-and-worker-joining-design.md`).

### Worker

A machine that can run agents. Identity is a stable opaque `worker_...` id,
generated once and persisted by the worker itself. Hostnames are descriptive
and never identifying.

`account_id` names the owning account. Null for a worker that has never
joined; such a worker cannot connect once Task 8 lands. The ownership chain
is account → worker → terminal session: a TerminalSession needs no owner
column of its own.

`display_name` is what the machine reports on every connect and is
overwritten each time. Two nullable columns belong to the owner and are
never written by the worker (approved 18 Oct, D-032): `name`, set from the
dashboard, which wins over `display_name` when shown; and `icon`, a
`glyph:colour` pair from the dashboard's fixed lists. A worker gets a
random `name` and `icon` when it joins; null means "not set".

Two more owner columns, also never written by the worker (approved 18 Oct,
D-034): `tags`, a `text[]` of short normalised labels (at most 12, empty
by default), and `notes`, nullable plain text up to 4000 characters. There
is no tag table: the tags in use are the union of an account's workers'
tags.

Two more owner columns, never written by the worker (approved 9 Nov,
D-078; migration 00011): `view_tab`, the tmux name of the tab the owner
last selected on the worker's page, and `view_panel`, the panel
(`terminal`, `activity`, `sessions` or `details`). Null means "not set".
They are a preference, written often, so the ledger does not record them.

`removed_at`, nullable, is set when the owner removes an offline worker and
cleared when it joins again (approved 2 Nov, D-060; migration 00009). A
removed worker is hidden from every owner-scoped read and cannot connect,
since removing it also revokes its credentials. Its rows and events are
kept: no worker row is ever deleted.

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

### Context files

Context files live in the worker's project folder under `.ro-context/`; they
are not a control-plane entity and have no database table (D-069). The event
ledger records `context.file_added` and `context.file_removed` without file
names, paths, or contents. File bytes pass through the control plane to the
worker and are not persisted there.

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
`codex`, `shell`; `shell` unless the worker sets `RO_SHELL=off`, D-075), fixed when the row is created. Finding a live session
whose `agent_type` differs from the worker's configured agent is an error,
never a silent reuse. Since D-035 a worker
may hold several live sessions, one per tmux name: `ro-main`, and extra
ones started from the browser, each in a folder chosen there (one live
agent per folder). Each tmux session records its agent and folder in the
user options `@ro_agent` and `@ro_dir`, and the worker announces those, so
the configured agent applies only to the next main session. Changing an
agent or folder ends the row and creates a new one; the new announce names
the row it replaces, and both happen in one transaction. The worker's
project list is held in memory, never stored.

Since D-051 the row also records `start_request_id`: the start or restart
request (`treq_...`) whose announce created it, or `''` for a main session,
a session found on reconnect, or a row older than D-051. It is fixed when
the row is created, like `agent_type`, and lets the browser find the session
its request started without matching by agent and folder.

Since D-059 the row also records `role`: `'home'` for the Home slot
(D-046), the one agent per worker that runs in the projects root with Run
Control's tools, or `''` for a main or extra slot, which the tmux name tells
apart. It is fixed when the row is created, from the worker's announce, and
is set only on the tmux name `ro-home`. The Home agent's requests to open
or end agents, and the owner's confirmations, are not stored: they are held
in memory, and the ledger records them.

Since D-078 the row also has `title`, the owner's name for its tab
(nullable, at most 60 characters, no control characters; null shows the
folder's name). Only the owner writes it, on a live or ended row. A row
that replaces another in the same slot is created with the old row's
title; a new start in a slot is not. The ledger records a rename's length,
never its text.

Terminal output is **not** state. It is never stored; tmux's scrollback is the
only history, read on demand with `capture-pane`. Terminal input is not stored
either — only the number of bytes sent, in the event ledger.

### Account

A person who signs in, `acct_...`. Holds an email, unique regardless of case,
and an argon2id password hash. The hash is nullable, so GitHub or Google
sign-in can be added later (design §9) for accounts with no password. Accounts own workers. With `RO_SIGNUP=open`
(the hosted service, D-029) anyone signs up on the website; otherwise the
first account comes from first-run setup, and later ones from an admin
command.

### LoginSession

One signed-in browser or CLI, `login_...`. The client holds a random token;
the row holds only its SHA-256, the account, and when it was created, last
seen, expires (30 days) and was revoked. Logout revokes the row, so it takes
effect at once. Rows are kept after expiry for audit; a cleanup job may delete
old ones later.

### JoinCode

A one-time code that lets a machine join an account as a worker, `join_...`.
Stored as SHA-256 with the account, an expiry of 15 minutes, and, once used,
when and by which worker. A code works once. A code is created by Add worker, or when a
signed-in person approves a connect request from a new machine (D-029). The
connect request itself is not persisted: it lives 15 minutes in the control
plane's memory, and its outcome is the join code.

### WorkerCredential

The long-term secret a worker presents on every connection, `wcred_...`.
Stored as SHA-256 with the worker, and when it was created, last used and
revoked. At most one live credential per worker, enforced by a partial unique
index, mirroring WorkerSession. Re-joining revokes the old one and issues a
new one, so the history of a worker's keys is kept.

## Supervised runs (approved 17 Oct, D-021)

> **Status: approved by the owner on 17 Oct** (D-021 to D-028; proposed
> 15 Oct). These tables may now be added. Design: `docs/superpowers/specs/2026-10-15-supervised-runs-design.md`;
> failure handling: `docs/architecture/failure-model.md`.

The minimum that lets one agent do one task on one worker, under limits that
hold while the control plane is away, and leaves a record a person can read
in five seconds (`docs/product.md`). Three tables; everything else is cut
until something needs it.

```text
Account ─owns─▶ Worker ─runs─▶ Execution ◀─attempt of─ AgentRun ◀─created by─ Account
                                  │
                                  ├─ ApprovalRequest (0..n)
                                  └─ Event (ledger, subject_kind = execution)
```

### AgentRun (`arun_`)

What the owner asked for: run this agent, on this worker, in this
repository, with this task, under these limits. It is the logical run and
the row the review page is about. Holds the account, the worker it is placed
on, `agent_type`, the workspace (a path on the worker plus a base ref), the
task text, the limits (wall clock, an optional token limit, the approval
policy name), the cancel intent (`cancel_requested_at`, set at once and
idempotently), and the result: `state` (queued, running, stopping, ended)
and, once ended, `outcome` (succeeded, failed, cancelled, limit_reached,
lost) with a `stop_reason`.

The task text is stored: it is the owner's own instruction and the first
line of the review page. It is not agent output.

### Execution (`exec_`)

One physical attempt at an AgentRun on one worker: the thing that holds a
worktree and processes. v1 makes exactly one Execution per AgentRun and
never retries on its own. A retry, when it comes, is a **new** Execution
with the next `attempt` number, a new worktree and a new branch.

**Ownership without a Lease table.** An Execution has exactly one possible
writer: the worker process that accepted it, on the worker it was
dispatched to, presenting that worker's live credential. The process is
named by the `instance_id` it sends in its hello; a second process with the
same identity, such as a copied state directory on another machine, is
refused while the first is connected (failure model F12). After a restart
on the same machine, the new process may send one recovery end report: an
end it verified itself, or the end an earlier process had recorded,
relayed unchanged (failure model F4, F12; D-064). It is recorded as the
recovering instance, and nothing else from it is accepted. An identical
repeat of the stored end, from it or a later process on the same worker,
is acknowledged (`end_recorded`) and changes nothing. There is
nothing to fence between writers, so v1 has no lease generation. A retry's new id is what keeps an old attempt's reports apart.

Liveness is not stored. The control plane keeps "last heard" per execution
in memory: every heartbeat of its worker renews it. It decides only what
the page shows ("unreachable"). The execution is recorded as `lost` only
after its own deadline plus a grace period. Late reports from its worker
are still accepted and marked `received_late` (design §3).

Holds:
- the run, `attempt`, the worker, the worker instance that accepted it,
  and the recovering instance if a recovery end report arrived;
- `isolation`: how its agent is kept from the worker (`run_user`, or
  `host` for the mock agent in tests; D-049), chosen once when the control
  plane dispatches it (`execution.ChooseIsolation` with what the worker's
  connection offers) and never changed, since the dispatch is re-sent on
  every hello and must say the same each time (credential boundary spec,
  CB4, #148, which named this column for A8; migration 00010);
- `state`: dispatched, accepted, running, stopping, ended;
- `last_contiguous_seq` of its events;
- the worktree path and branch;
- once ended: its own `outcome` and `stop_reason` (the run's are taken
  from them), `termination` (`verified` when the worker
  confirmed its cgroup or container is empty, `unverified` otherwise),
  `received_late`, usage as reported, and a diff summary (base and head
  commits, files changed, lines, bytes, the diff's SHA-256);
- integrity errors, if any (a seq reused with different content).

### ApprovalRequest (`appr_`, new prefix)

One time the agent asked before acting. Holds the execution, what was
asked (the tool call's title and kind, and the paths it names), when, its
expiry, and the outcome: allowed, denied, expired or cancelled, with who
decided (`policy` or an account). v1 answers "this once" only; there is no
"always" grant. These rows are the "what it asked permission for" part of
the review page, and they outlive the run.

### What the Event ledger holds for a run

The structured timeline, with `subject_kind = execution`:
- execution started;
- tool call started and finished (title, kind, status, paths; not tool
  output bodies);
- approval asked and answered;
- usage reported;
- limit reached;
- cancel requested;
- gap (with the seq range it covers);
- ended.

The agent's final summary message is kept. Intermediate message text and
tool output are not stored in v1. Text passes the log redactor before it
is stored. Retention: kept with the run until the owner deletes the run.

**Change to the Event table.** `events.seq` today is the ledger's global
identity. Runs need a **per-subject sequence** as well, the worker's seq:
- a new nullable `subject_seq` column;
- a partial unique index on `(subject_kind, subject_id, subject_seq)`
  where it is set.

Existing events leave it null.

**Not tamper-evident in v1** (design §10): the ledger is append-only in
code. Someone with database access can still edit it, and the
documentation says so.

### Cut for v1, and why

- **Project**: an AgentRun names its worker and workspace directly. A
  Project earns a table when several runs need to share configuration
  (how to test, how to deploy) or desired state.
- **Objective, WorkUnit**: nothing yet pursues a goal across several runs.
- **Lease** as a table, and a lease generation: v1 has one possible writer
  per Execution (see Execution). A generation comes with moving an
  Execution between workers, if that is ever needed.
- **Checkpoint**: nothing resumes a half-finished execution in v1.
- **Artifact** as a table: the only artifact is the diff, summarised on the
  Execution. Its bytes stay on the worker and are streamed through the
  control plane only when someone opens the review page; they are never
  stored here (this keeps "no source at rest in the control plane").
- **Knowledge**: unrelated to supervision.

## Not designed yet

Objective, WorkUnit, Lease, Checkpoint, Artifact and Knowledge are named in
`go/internal/domain` as empty packages. AgentRun, Execution and
ApprovalRequest are approved above (D-021). Nothing may get a table on the strength of this document
until its section is approved.
