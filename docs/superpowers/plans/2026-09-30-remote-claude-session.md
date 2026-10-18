# Remote Claude Session (Phase 1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let one person, from a browser, watch and type into a single Claude Code session running inside tmux on their own VPS.

**Architecture:** The browser holds a WebSocket to the Go control plane. The control plane holds the existing worker WebSocket to `ro-worker` on the same VPS. `ro-worker` owns a PTY whose child process is `tmux new-session -A`, with Claude Code inside it. Raw bytes flow end to end; nothing in the middle parses agent output. Scrollback comes from `tmux capture-pane`, so no terminal output is stored anywhere.

**Tech Stack:** Go 1.26, `github.com/creack/pty`, `github.com/coder/websocket`, protobuf via `buf`, PostgreSQL via `pgx` + goose, Next.js / React / TypeScript, `@xterm/xterm` + `@xterm/addon-fit`, tmux 3.x.

**Source spec:** `docs/superpowers/specs/2026-09-30-remote-claude-session-design.md` (commit `50792f1`, revised 2026-10-10).

**Revision 2026-10-10 (D-008).** Following one keystroke and one line of output across the original tasks showed they never connected: the worker never learned its session id, nothing created the row outside tests, the control plane could not reach a connected worker, worker output had no route to the browser, the browser had no way to find a session id, the control plane had two writers on one worker connection, both sides disconnected on unknown messages, and the worker runtime would have restarted the PTY on every reconnect. This revision closes all of them:

- Task 2 stores `agent_type` and adds `ListTerminalSessions`.
- Task 3 adds `SessionAnnounce`, `SessionAssigned` and `WorkerWelcome.features`.
- Task 6 adds a router and session hooks to the worker connection.
- Task 7 makes the runtime outlive connections and announce on each one.
- Task 8 moves to `controlplane/terminals` and handles announces.
- **Task 9 is new:** the gateway's connection registry, outbound queue and router.
- Task 10 (formerly 9) moves the browser endpoint to `terminals`, adds the discovery endpoint and the "worker offline" frame.
- Tasks 11 and 12 are the former 10 and 11.
- **Task 13 is new:** an end-to-end test of the whole path, including a reconnect.

## Global Constraints

- Go module path is `github.com/Harshksaw/agent-control-pane/go`. Go commands run from the repo root as `go -C go ...`, or via `task test:go`.
- Tests run with the race detector: `go -C go test -race ./...`. New code must be race-clean.
- `workerws.MaxFrameBytes` is `64 << 10` (64 KiB). Output and snapshot payloads are capped at **32 KiB** per frame.
- Protobuf changes are **additive only**: never renumber or reuse a field number. `buf breaking` runs in CI against `main`.
- Generated code must not drift: CI runs `task generate` then `git diff --exit-code`.
- Entity IDs follow `<prefix>_<26 lowercase base32 chars>`, minted by `platform/ids`. New prefix for this work: `tsess`.
- Event types are past tense, `<subject>.<verb-ed>`, written in the same transaction as the state change they describe.
- Only the control plane writes to PostgreSQL. The worker never does.
- Terminal input bytes are never persisted. Only byte counts are recorded.
- New environment variables use the `RO_` prefix and are documented in `.env.example`.
- Every task ends with a commit, in the repo's existing imperative style.

---

## File Structure

**Create:**

| Path | Responsibility |
| --- | --- |
| `docs/architecture/state-model.md` | Defines Worker, WorkerSession, TerminalSession; unblocks the migration gate |
| `go/internal/controlplane/store/postgres/migrations/00002_terminal_sessions.sql` | `terminal_sessions` table |
| `go/internal/worker/pty/pty.go` | PTY lifecycle, resize, read/write |
| `go/internal/worker/pty/tmux.go` | tmux command construction, `capture-pane`, `status off` |
| `go/internal/worker/agents/agents.go` | Adapter interface + registry |
| `go/internal/worker/agents/claudecode.go` | Claude Code adapter |
| `go/internal/worker/session/session.go` | Worker-side runtime: chunking, seq, backpressure, status |
| `go/internal/controlplane/terminals/service.go` | Announce handling, `terminal_sessions` lifecycle + events |
| `go/internal/controlplane/terminals/hub.go` | Viewer registry and fan-out |
| `go/internal/controlplane/terminals/wire.go` | Browser frame encoding/decoding |
| `go/internal/controlplane/terminals/stream.go` | Browser WebSocket endpoint |
| `go/internal/controlplane/terminals/routes.go` | `GET /api/v1/workers/{id}/sessions` |
| `go/internal/controlplane/workers/gateway/registry.go` | `worker_id` → live connection's outbound queue |
| `go/internal/e2e/terminal_test.go` | Whole-path test: worker, gateway, terminals, browser stream |
| `apps/web/lib/terminal-wire.ts` | Browser-side frame encode/decode (mirrors `wire.go`) |
| `apps/web/app/session-terminal.tsx` | xterm.js component |

**Modify:** `go/internal/platform/ids/ids.go`, `go/internal/controlplane/store/store.go`, `store/memory/memory.go`, `store/postgres/postgres.go`, `store/storetest/storetest.go`, `go/internal/controlplane/events/events.go`, `go/internal/controlplane/api/api.go`, `go/internal/controlplane/app/app.go`, `go/internal/controlplane/workers/gateway/gateway.go`, `protocol/openapi/` (discovery route), `go/internal/worker/connection/connection.go`, `go/internal/worker/daemon/daemon.go`, `protocol/proto/orchestrator/worker/v1/worker.proto`, `apps/web/app/page.tsx`, `.env.example`, `.github/workflows/ci.yml`.

---

## Task 1: Unlock the schema gate

The `00001` migration states that further tables wait until the state model is approved in `docs/architecture/state-model.md`. That file does not exist. Write it, and add the ID prefix the new table needs.

**Files:**
- Create: `docs/architecture/state-model.md`
- Modify: `go/internal/platform/ids/ids.go`
- Test: `go/internal/platform/ids/ids_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces: `ids.TerminalSession Prefix = "tsess"`, usable as `ids.New(ids.TerminalSession)` and `ids.Valid(ids.TerminalSession, s)`.

- [x] **Step 1: Write the failing test**

Append to `go/internal/platform/ids/ids_test.go`:

```go
func TestTerminalSessionPrefix(t *testing.T) {
	id := ids.New(ids.TerminalSession)
	if !strings.HasPrefix(id, "tsess_") {
		t.Fatalf("got %q, want tsess_ prefix", id)
	}
	if !ids.Valid(ids.TerminalSession, id) {
		t.Fatalf("%q should be valid", id)
	}
	if ids.Valid(ids.Worker, id) {
		t.Fatalf("%q must not validate as a worker id", id)
	}
}
```

- [x] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/platform/ids/ -run TestTerminalSessionPrefix -v`
Expected: compile error, `undefined: ids.TerminalSession`.

- [x] **Step 3: Add the prefix**

In `go/internal/platform/ids/ids.go`, add to the `Prefix` const block, keeping the existing grouping:

```go
	TerminalSession Prefix = "tsess"
```

- [x] **Step 4: Run it and confirm it passes**

Run: `go -C go test ./internal/platform/ids/ -v`
Expected: PASS.

- [x] **Step 5: Write the state model document**

Create `docs/architecture/state-model.md`:

```markdown
# State model

This document records the entities the control plane persists, and which it
does not yet. The bootstrap migration gates new tables on this file, so an
entity appears here before it appears in SQL.

## Persisted today

### Worker

A machine that can run agents. Identity is a stable opaque `worker_...` id,
generated once and persisted by the worker itself. Hostnames are descriptive
and never identifying.

### WorkerSession

One connection from a worker, `wsess_...`. A worker has at most one open
session, enforced by a partial unique index. Sessions carry heartbeats and end
with a reason. Their history is kept because it answers "where was this
worker, and when".

### TerminalSession

One long-lived interactive agent session on a worker, `tsess_...`. It is named
by a tmux session name and runs in a workspace directory. A TerminalSession
outlives both the WorkerSession and the control plane: tmux owns the process,
and the row records that the session exists, not that anyone is watching it.

At most one live TerminalSession may exist per `(worker_id, tmux_name)`,
enforced by a partial unique index, mirroring WorkerSession.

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
```

- [x] **Step 6: Commit**

```bash
git add docs/architecture/state-model.md go/internal/platform/ids/ids.go go/internal/platform/ids/ids_test.go
git commit -m "Add the state model and a claude session id prefix"
```

---

## Task 2: Persist terminal_sessions

**Files:**
- Create: `go/internal/controlplane/store/postgres/migrations/00002_terminal_sessions.sql`
- Modify: `go/internal/controlplane/store/store.go`, `store/memory/memory.go`, `store/postgres/postgres.go`, `store/storetest/storetest.go`, `go/internal/controlplane/events/events.go`
- Test: the shared contract suite in `storetest`, exercised by `store/memory/memory_test.go` and `store/postgres/postgres_test.go`

**Interfaces:**
- Consumes: `ids.TerminalSession` (Task 1).
- Produces:
  - `store.TerminalSessionRecord{ID, WorkerID, TmuxName, AgentType, WorkspaceDir, Status string; StartedAt time.Time; EndedAt *time.Time}`
  - `Tx.EnsureTerminalSession(ctx context.Context, cs store.TerminalSessionRecord) (store.TerminalSessionRecord, bool, error)` — returns the existing live row for `(WorkerID, TmuxName)` with `created=false`, or inserts `cs` and returns `created=true`.
  - `Tx.EndTerminalSession(ctx context.Context, id string, at time.Time) error`
  - `Store.GetTerminalSession(ctx context.Context, id string) (store.TerminalSessionRecord, error)`
  - `Store.ListTerminalSessions(ctx context.Context, workerID string) ([]store.TerminalSessionRecord, error)`, newest first, live and ended
  - `events.SubjectTerminalSession SubjectKind = "terminal_session"`, `events.TerminalSessionStarted`, `events.TerminalSessionExited`, `events.TerminalSessionInputSent`

- [x] **Step 1: Write the failing contract test**

Append to `go/internal/controlplane/store/storetest/storetest.go`, and call it from the suite's top-level runner alongside the existing worker cases:

```go
func testTerminalSessions(t *testing.T, newStore func(*testing.T) store.Store) {
	t.Helper()
	ctx := context.Background()
	s := newStore(t)
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)

	w := worker.Worker{
		ID: ids.New(ids.Worker), OS: "linux", Architecture: "arm64",
		WorkerVersion: "0.1.0", FirstSeenAt: at, LastConnectedAt: at,
	}
	if err := s.InTx(ctx, func(tx store.Tx) error {
		_, err := tx.UpsertWorker(ctx, w)
		return err
	}); err != nil {
		t.Fatalf("seed worker: %v", err)
	}

	want := store.TerminalSessionRecord{
		ID: ids.New(ids.TerminalSession), WorkerID: w.ID, TmuxName: "ro-main",
		AgentType: "claude-code", WorkspaceDir: "/srv/project", Status: "running", StartedAt: at,
	}

	var first store.TerminalSessionRecord
	if err := s.InTx(ctx, func(tx store.Tx) error {
		got, created, err := tx.EnsureTerminalSession(ctx, want)
		if err != nil {
			return err
		}
		if !created {
			t.Fatalf("first EnsureTerminalSession: created=false, want true")
		}
		first = got
		return nil
	}); err != nil {
		t.Fatalf("ensure: %v", err)
	}

	// Ensuring again with a different candidate id returns the live row.
	second := want
	second.ID = ids.New(ids.TerminalSession)
	if err := s.InTx(ctx, func(tx store.Tx) error {
		got, created, err := tx.EnsureTerminalSession(ctx, second)
		if err != nil {
			return err
		}
		if created {
			t.Fatalf("second EnsureTerminalSession: created=true, want false")
		}
		if got.ID != first.ID {
			t.Fatalf("got id %q, want the live row %q", got.ID, first.ID)
		}
		if got.AgentType != "claude-code" {
			t.Fatalf("AgentType = %q, want it stored and read back", got.AgentType)
		}
		return nil
	}); err != nil {
		t.Fatalf("ensure again: %v", err)
	}

	list, err := s.ListTerminalSessions(ctx, w.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].ID != first.ID {
		t.Fatalf("list = %v, want exactly the live row", list)
	}

	endedAt := at.Add(time.Hour)
	if err := s.InTx(ctx, func(tx store.Tx) error {
		return tx.EndTerminalSession(ctx, first.ID, endedAt)
	}); err != nil {
		t.Fatalf("end: %v", err)
	}

	got, err := s.GetTerminalSession(ctx, first.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.EndedAt == nil || !got.EndedAt.Equal(endedAt) {
		t.Fatalf("EndedAt = %v, want %v", got.EndedAt, endedAt)
	}

	// With the first ended, a new ensure creates a fresh row.
	if err := s.InTx(ctx, func(tx store.Tx) error {
		_, created, err := tx.EnsureTerminalSession(ctx, second)
		if err != nil {
			return err
		}
		if !created {
			t.Fatalf("after end: created=false, want true")
		}
		return nil
	}); err != nil {
		t.Fatalf("ensure after end: %v", err)
	}
}
```

- [x] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/controlplane/store/... -run TestContract -v`
Expected: compile error, `EnsureTerminalSession` undefined on `store.Tx`.

- [x] **Step 3: Extend the store interface**

In `go/internal/controlplane/store/store.go` add the record type, matching the file's existing comment style:

```go
// TerminalSessionRecord is one interactive agent session on a worker.
type TerminalSessionRecord struct {
	ID           string
	WorkerID     string
	TmuxName     string
	AgentType    string // adapter name, same value as RO_AGENT, e.g. "claude-code"
	WorkspaceDir string
	Status       string
	StartedAt    time.Time
	EndedAt      *time.Time
}
```

On `Store`:

```go
	// GetTerminalSession returns one session by id.
	GetTerminalSession(ctx context.Context, id string) (TerminalSessionRecord, error)
	// ListTerminalSessions returns a worker's sessions, newest first, live and
	// ended.
	ListTerminalSessions(ctx context.Context, workerID string) ([]TerminalSessionRecord, error)
```

On `Tx`:

```go
	// EnsureTerminalSession returns the live session for cs.WorkerID and
	// cs.TmuxName if one exists, otherwise inserts cs. It reports whether a
	// row was created. Implementations must serialise concurrent calls for the
	// same (worker, tmux name) until the transaction ends.
	EnsureTerminalSession(ctx context.Context, cs TerminalSessionRecord) (TerminalSessionRecord, bool, error)
	// EndTerminalSession marks a live session ended. Ending an ended session is
	// an error.
	EndTerminalSession(ctx context.Context, id string, at time.Time) error
```

- [x] **Step 4: Write the migration**

Create `go/internal/controlplane/store/postgres/migrations/00002_terminal_sessions.sql`:

```sql
-- One long-lived interactive agent session per worker and tmux name. Approved
-- in docs/architecture/state-model.md. Terminal output is not stored here or
-- anywhere: tmux owns the scrollback.

-- +goose Up

CREATE TABLE terminal_sessions (
    id            text PRIMARY KEY CHECK (id ~ '^tsess_[0-9a-z]{26}$'),
    worker_id     text        NOT NULL REFERENCES workers (id),
    tmux_name     text        NOT NULL,
    agent_type    text        NOT NULL,
    workspace_dir text        NOT NULL,
    status        text        NOT NULL,
    started_at    timestamptz NOT NULL,
    ended_at      timestamptz
);

-- Mirrors worker_sessions_one_open_per_worker: one live session per name.
CREATE UNIQUE INDEX terminal_sessions_one_live_per_name
    ON terminal_sessions (worker_id, tmux_name) WHERE ended_at IS NULL;

CREATE INDEX terminal_sessions_by_worker
    ON terminal_sessions (worker_id, started_at DESC);

-- +goose Down

DROP TABLE terminal_sessions;
```

- [x] **Step 5: Implement in the PostgreSQL store**

In `store/postgres/postgres.go`, following the file's existing query style. `EnsureTerminalSession` takes a transaction-scoped advisory lock keyed on the pair so concurrent ensures serialise, then selects the live row, then inserts if absent:

```go
func (t *tx) EnsureTerminalSession(ctx context.Context, cs store.TerminalSessionRecord) (store.TerminalSessionRecord, bool, error) {
	if _, err := t.c.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended($1, 0), hashtextextended($2, 0))`,
		cs.WorkerID, cs.TmuxName); err != nil {
		return store.TerminalSessionRecord{}, false, err
	}

	got, err := scanTerminalSession(t.c.QueryRow(ctx,
		`SELECT id, worker_id, tmux_name, agent_type, workspace_dir, status, started_at, ended_at
		   FROM terminal_sessions
		  WHERE worker_id = $1 AND tmux_name = $2 AND ended_at IS NULL`,
		cs.WorkerID, cs.TmuxName))
	switch {
	case err == nil:
		return got, false, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return store.TerminalSessionRecord{}, false, err
	}

	if _, err := t.c.Exec(ctx,
		`INSERT INTO terminal_sessions
		   (id, worker_id, tmux_name, agent_type, workspace_dir, status, started_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		cs.ID, cs.WorkerID, cs.TmuxName, cs.AgentType, cs.WorkspaceDir, cs.Status, cs.StartedAt,
	); err != nil {
		return store.TerminalSessionRecord{}, false, err
	}
	return cs, true, nil
}

func (t *tx) EndTerminalSession(ctx context.Context, id string, at time.Time) error {
	tag, err := t.c.Exec(ctx,
		`UPDATE terminal_sessions SET ended_at = $2 WHERE id = $1 AND ended_at IS NULL`,
		id, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("terminal session %s: %w or already ended", id, store.ErrNotFound)
	}
	return nil
}
```

Add `GetTerminalSession` and `ListTerminalSessions` (ordered by `started_at DESC`, using the `terminal_sessions_by_worker` index) on the store type, and a `scanTerminalSession` helper that maps a nullable `ended_at` to `*time.Time`. Every query selects the same column list, `agent_type` included.

- [x] **Step 6: Implement in the memory store**

In `store/memory/memory.go`, mirror the semantics exactly: a map keyed by id, a lookup over values for a live `(workerID, tmuxName)`, the same `ErrNotFound` behaviour on ending an already-ended session, and `ListTerminalSessions` sorted newest first. The existing mutex covers serialisation.

- [x] **Step 7: Add the event types**

In `go/internal/controlplane/events/events.go`, extend the `Type` const block:

```go
	TerminalSessionStarted   Type = "terminal_session.started"
	TerminalSessionExited    Type = "terminal_session.exited"
	TerminalSessionInputSent Type = "terminal_session.input_sent"
```

and the subject kinds:

```go
	SubjectTerminalSession SubjectKind = "terminal_session"
```

- [x] **Step 8: Run both store suites**

Run: `go -C go test -race ./internal/controlplane/store/...`
Expected: memory PASS. PostgreSQL PASS when `RO_TEST_DATABASE_URL` is set, SKIP otherwise. To run it locally, start Docker and `docker compose up -d postgres`, then re-run.

- [x] **Step 9: Commit**

```bash
git add go/internal/controlplane/store go/internal/controlplane/events
git commit -m "Persist terminal sessions"
```

---

## Task 3: Add the session messages to the protocol

**Files:**
- Modify: `protocol/proto/orchestrator/worker/v1/worker.proto`, `tests/contract/fixtures/`
- Generated (do not hand-edit): `go/gen/...`, `packages/ts/protocol/src/gen/...`, `python/packages/ro_protocol/...`

**Interfaces:**
- Consumes: nothing.
- Produces Go types in `workerv1`: `SessionAnnounce`, `SessionAssigned`, `SessionAssigned_Refusal` (`REFUSAL_UNSPECIFIED|AGENT_MISMATCH|INVALID`), `SessionOutput`, `SessionSnapshot`, `SessionStatus`, `SessionStatus_State` (`STATE_UNSPECIFIED|STARTING|RUNNING|EXITED`), `SessionAttach`, `SessionInput`, `SessionResize`, the new field `WorkerWelcome.Features []string`, plus oneof wrappers `WorkerMessage_SessionOutput`, `WorkerMessage_SessionSnapshot`, `WorkerMessage_SessionStatus`, `WorkerMessage_SessionAnnounce`, `ControlPlaneMessage_SessionAttach`, `ControlPlaneMessage_SessionInput`, `ControlPlaneMessage_SessionResize`, `ControlPlaneMessage_SessionAssigned`.
- Produces the feature name constant `"terminal_sessions"`, declared once in Go as `workerws.FeatureTerminalSessions` (D-007: one owner per name).

- [x] **Step 1: Extend the proto**

In `protocol/proto/orchestrator/worker/v1/worker.proto`, add to the existing oneofs **without touching existing field numbers**:

```proto
message WorkerMessage {
  oneof body {
    WorkerHello hello = 1;
    WorkerHeartbeat heartbeat = 2;
    SessionOutput session_output = 3;
    SessionSnapshot session_snapshot = 4;
    SessionStatus session_status = 5;
    SessionAnnounce session_announce = 6;
  }
}

message ControlPlaneMessage {
  oneof body {
    WorkerWelcome welcome = 1;
    WorkerRejected rejected = 2;
    WorkerHeartbeatAck heartbeat_ack = 3;
    SessionAttach session_attach = 4;
    SessionInput session_input = 5;
    SessionResize session_resize = 6;
    SessionAssigned session_assigned = 7;
  }
}
```

Add one field to the existing `WorkerWelcome`, after `heartbeat_interval_seconds = 4`:

```proto
  // Optional features this control plane supports, e.g. "terminal_sessions".
  // A worker uses a feature only if it is listed here, so a new worker never
  // sends a message an older control plane would reject.
  repeated string features = 5;
```

Then append the message definitions:

```proto
// Sent by the worker after a welcome that lists "terminal_sessions", and again
// after every reconnect. The worker does not know the session id until
// SessionAssigned arrives.
message SessionAnnounce {
  string tmux_name = 1;
  string workspace_dir = 2;
  // Adapter name, the same value as RO_AGENT, e.g. "claude-code".
  string agent_type = 3;
}

// Reply to SessionAnnounce. Either session_id is set, or refusal says why the
// announce was refused.
message SessionAssigned {
  string session_id = 1;
  Refusal refusal = 2;
  string detail = 3;

  enum Refusal {
    REFUSAL_UNSPECIFIED = 0;
    // The live session for this tmux name runs a different agent_type.
    REFUSAL_AGENT_MISMATCH = 1;
    // A required field was empty or malformed.
    REFUSAL_INVALID = 2;
  }
}

// One chunk of terminal output. seq increments for every chunk the worker
// PRODUCES, so a gap tells a viewer that chunks were dropped under
// backpressure and it should re-attach.
message SessionOutput {
  string session_id = 1;
  uint64 seq = 2;
  bytes data = 3;
}

// Scrollback replayed to one viewer on attach. Larger than one frame, so it
// arrives in order across several messages; final marks the last.
message SessionSnapshot {
  string session_id = 1;
  string viewer_id = 2;
  uint64 seq = 3;
  bytes data = 4;
  bool final = 5;
}

// Liveness of the agent process. last_output_unix_ms drives a working/idle
// indicator without parsing output.
message SessionStatus {
  string session_id = 1;
  State state = 2;
  int64 last_output_unix_ms = 3;

  enum State {
    STATE_UNSPECIFIED = 0;
    STATE_STARTING = 1;
    STATE_RUNNING = 2;
    STATE_EXITED = 3;
  }
}

// A viewer attached. The worker replies with SessionSnapshot frames addressed
// to viewer_id, then resumes streaming.
message SessionAttach {
  string session_id = 1;
  string viewer_id = 2;
  uint32 cols = 3;
  uint32 rows = 4;
}

// Raw bytes to deliver to the session, control characters included.
message SessionInput {
  string session_id = 1;
  bytes data = 2;
}

message SessionResize {
  string session_id = 1;
  uint32 cols = 2;
  uint32 rows = 3;
}
```

- [x] **Step 2: Lint and check for breaking changes**

Run: `task proto:lint` then `task proto:breaking`
Expected: both pass. A breaking-change failure means a field number was reused — fix the proto, do not override the check.

- [x] **Step 3: Regenerate**

Run: `task generate`
Expected: new types appear under `go/gen/`, `packages/ts/protocol/src/gen/`, and the Python package. Commit generated output; CI fails if it drifts.

- [x] **Step 4: Add a cross-language fixture**

Follow the existing pattern in `tests/contract/fixtures`: add a fixture holding a serialised `WorkerMessage` carrying a `SessionOutput` with `session_id` `tsess_00000000000000000000000000`, `seq` 1, and `data` of the bytes `hi`, and a second holding a `WorkerMessage` carrying a `SessionAnnounce` with `tmux_name` `ro-main`, `workspace_dir` `/srv/project` and `agent_type` `claude-code`. Extend the Go, TypeScript and Python contract tests that already read the fixtures directory so each decodes both and asserts every field.

In `go/internal/transport/workerws/workerws.go`, beside `Path`, add:

```go
// FeatureTerminalSessions is listed in WorkerWelcome.features by a control
// plane that handles SessionAnnounce and the other session messages.
const FeatureTerminalSessions = "terminal_sessions"
```

- [x] **Step 5: Run every contract test**

Run: `task test:go && task test:web && task test:python`
Expected: all PASS.

- [x] **Step 6: Commit**

```bash
git add protocol go/gen go/internal/transport/workerws packages/ts/protocol python/packages/ro_protocol tests/contract
git commit -m "Add terminal session messages and feature negotiation to worker protocol v1"
```

---

## Task 4: The PTY and tmux layer

**Files:**
- Create: `go/internal/worker/pty/pty.go`, `go/internal/worker/pty/tmux.go`
- Delete: `go/internal/worker/pty/doc.go` (its package comment moves into `pty.go`)
- Test: `go/internal/worker/pty/pty_test.go`, `go/internal/worker/pty/tmux_test.go`
- Modify: `go/go.mod`, `.github/workflows/ci.yml`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `pty.Spec{Prog string; Args []string; Dir string; Env []string; Cols, Rows uint16}`
  - `pty.Start(ctx context.Context, s Spec) (*pty.Session, error)`
  - `(*pty.Session).Read(p []byte) (int, error)`, `.Write(p []byte) (int, error)`, `.Resize(cols, rows uint16) error`, `.Wait() error`, `.Close() error`
  - `pty.Tmux{Socket, Session string}` with `.NewSessionArgs(dir, prog string, args []string) (string, []string)`, `.Capture(ctx context.Context, lines int) ([]byte, error)`, `.StatusOff(ctx context.Context) error`, `.Available() error`

- [x] **Step 1: Write the failing PTY tests**

Create `go/internal/worker/pty/pty_test.go`:

```go
func TestStartReadsOutput(t *testing.T) {
	ctx := context.Background()
	s, err := pty.Start(ctx, pty.Spec{
		Prog: "sh", Args: []string{"-c", "printf 'hello\\r\\n'"},
		Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer s.Close()

	if got := readUntil(t, s, "hello"); !strings.Contains(got, "hello") {
		t.Fatalf("got %q, want it to contain hello", got)
	}
}

func TestWriteReachesTheChild(t *testing.T) {
	ctx := context.Background()
	s, err := pty.Start(ctx, pty.Spec{Prog: "cat", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer s.Close()

	if _, err := s.Write([]byte("ping\r")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := readUntil(t, s, "ping"); !strings.Contains(got, "ping") {
		t.Fatalf("got %q, want it to contain ping", got)
	}
}

// readUntil reads until want appears or the deadline passes, so the test does
// not depend on how the kernel chunks pty reads.
func readUntil(t *testing.T, r io.Reader, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var b strings.Builder
	buf := make([]byte, 4096)
	for time.Now().Before(deadline) {
		n, err := r.Read(buf)
		b.Write(buf[:n])
		if strings.Contains(b.String(), want) {
			return b.String()
		}
		if err != nil {
			return b.String()
		}
	}
	t.Fatalf("timed out waiting for %q, got %q", want, b.String())
	return ""
}
```

- [x] **Step 2: Run them and confirm they fail**

Run: `go -C go test ./internal/worker/pty/ -v`
Expected: compile error, package `pty` has no `Start`.

- [x] **Step 3: Add the dependency and implement the PTY**

Run: `go -C go get github.com/creack/pty@latest`

Delete `go/internal/worker/pty/doc.go` and create `go/internal/worker/pty/pty.go`:

```go
// Package pty owns pseudo-terminal sessions for interactive agent CLIs.
//
// A Session is a child process attached to a pty. The worker holds the master
// end, which makes it a terminal as far as the child is concerned: the child's
// isatty check succeeds, so it keeps colour, progress rendering and
// interactive prompts rather than degrading to pipe behaviour.
package pty

import (
	"context"
	"os"
	"os/exec"

	creack "github.com/creack/pty"
)

// Spec describes the process to run and the terminal size to give it.
type Spec struct {
	Prog string
	Args []string
	Dir  string
	Env  []string
	Cols uint16
	Rows uint16
}

// Session is a running child process and the master end of its pty.
type Session struct {
	cmd *exec.Cmd
	f   *os.File
}

// Start launches the process attached to a new pty.
func Start(ctx context.Context, s Spec) (*Session, error) {
	cmd := exec.CommandContext(ctx, s.Prog, s.Args...)
	cmd.Dir = s.Dir
	if len(s.Env) > 0 {
		cmd.Env = s.Env
	}
	f, err := creack.StartWithSize(cmd, &creack.Winsize{Cols: s.Cols, Rows: s.Rows})
	if err != nil {
		return nil, err
	}
	return &Session{cmd: cmd, f: f}, nil
}

func (s *Session) Read(p []byte) (int, error)  { return s.f.Read(p) }
func (s *Session) Write(p []byte) (int, error) { return s.f.Write(p) }

// Resize tells the child its terminal changed size. The child receives
// SIGWINCH; a tmux client responds by resizing its window.
func (s *Session) Resize(cols, rows uint16) error {
	return creack.Setsize(s.f, &creack.Winsize{Cols: cols, Rows: rows})
}

// Wait blocks until the child exits.
func (s *Session) Wait() error { return s.cmd.Wait() }

// Close releases the master end. The tmux server, and therefore the session,
// survives.
func (s *Session) Close() error { return s.f.Close() }
```

- [x] **Step 4: Run the PTY tests and confirm they pass**

Run: `go -C go test -race ./internal/worker/pty/ -v`
Expected: PASS.

- [x] **Step 5: Write the failing tmux tests**

Create `go/internal/worker/pty/tmux_test.go`. Every test uses a private socket so it cannot touch a developer's own tmux server:

```go
func testTmux(t *testing.T) pty.Tmux {
	t.Helper()
	if err := (pty.Tmux{}).Available(); err != nil {
		t.Skipf("tmux not installed: %v", err)
	}
	tm := pty.Tmux{Socket: "ro_test_" + ids.New(ids.TerminalSession), Session: "probe"}
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", tm.Socket, "kill-server").Run()
	})
	return tm
}

func TestCaptureReturnsPaneContents(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)

	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "printf 'marker-one\\n'; sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer s.Close()
	readUntil(t, s, "marker-one")

	got, err := tm.Capture(ctx, 100)
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if !strings.Contains(string(got), "marker-one") {
		t.Fatalf("capture = %q, want it to contain marker-one", got)
	}
}

func TestResizePropagatesToTheWindow(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)

	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer s.Close()

	if err := s.Resize(132, 43); err != nil {
		t.Fatalf("resize: %v", err)
	}

	// tmux applies the new client size asynchronously.
	deadline := time.Now().Add(5 * time.Second)
	var size string
	for time.Now().Before(deadline) {
		out, err := exec.CommandContext(ctx, "tmux", "-L", tm.Socket,
			"display-message", "-p", "-t", tm.Session, "#{window_width}x#{window_height}").Output()
		if err == nil {
			size = strings.TrimSpace(string(out))
			if size == "132x43" {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("window size = %q, want 132x43", size)
}

func TestSessionSurvivesClosingTheClient(t *testing.T) {
	ctx := context.Background()
	tm := testTmux(t)

	prog, args := tm.NewSessionArgs(t.TempDir(), "sh", []string{"-c", "printf 'still-here\\n'; sleep 30"})
	s, err := pty.Start(ctx, pty.Spec{Prog: prog, Args: args, Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	readUntil(t, s, "still-here")
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	got, err := tm.Capture(ctx, 100)
	if err != nil {
		t.Fatalf("capture after close: %v", err)
	}
	if !strings.Contains(string(got), "still-here") {
		t.Fatalf("session did not survive the client closing: %q", got)
	}
}
```

- [x] **Step 6: Run them and confirm they fail**

Run: `go -C go test ./internal/worker/pty/ -run Tmux -v`
Expected: compile error, `pty.Tmux` undefined.

- [x] **Step 7: Implement the tmux helper**

Create `go/internal/worker/pty/tmux.go`:

```go
package pty

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
)

// Tmux builds tmux commands for one session. Socket is optional and exists so
// tests can run against a private server; empty means tmux's default.
type Tmux struct {
	Socket  string
	Session string
}

// Available reports whether tmux is installed, so the worker can fail at
// startup with a clear message rather than obscurely at first attach.
func (t Tmux) Available() error {
	if _, err := exec.LookPath("tmux"); err != nil {
		return fmt.Errorf("tmux is required but was not found on PATH: %w", err)
	}
	return nil
}

func (t Tmux) base() []string {
	if t.Socket == "" {
		return nil
	}
	return []string{"-L", t.Socket}
}

// NewSessionArgs returns the command that attaches to the session, creating it
// first if it does not exist. -A is what makes the session self-healing across
// worker restarts and reboots.
func (t Tmux) NewSessionArgs(dir, prog string, args []string) (string, []string) {
	out := append(t.base(), "new-session", "-A", "-s", t.Session, "-c", dir, prog)
	return "tmux", append(out, args...)
}

// StatusOff hides tmux's status bar, so it neither consumes a row of the
// viewer's terminal nor appears in captured output.
func (t Tmux) StatusOff(ctx context.Context) error {
	args := append(t.base(), "set-option", "-t", t.Session, "status", "off")
	return exec.CommandContext(ctx, "tmux", args...).Run()
}

// Capture returns the pane's current contents including escape sequences, up
// to lines of scrollback. This is the only source of terminal history.
func (t Tmux) Capture(ctx context.Context, lines int) ([]byte, error) {
	args := append(t.base(),
		"capture-pane", "-e", "-p", "-t", t.Session, "-S", "-"+strconv.Itoa(lines))
	return exec.CommandContext(ctx, "tmux", args...).Output()
}
```

- [x] **Step 8: Run the tmux tests and confirm they pass**

Run: `go -C go test -race ./internal/worker/pty/ -v`
Expected: PASS. If tmux is absent they skip with a clear reason rather than failing.

As built (2026-10-11), two changes from the code above. `TestResizePropagatesToTheWindow`
failed as written: with the status bar on, tmux keeps one row, so the window
was `132x42`. The test now calls `tm.StatusOff` before resizing, as the worker
does. `StatusOff` now retries `set-option` for up to 5 seconds (or until `ctx`
ends), because straight after `pty.Start` the tmux client may not have created
the session yet; Task 7 calls it at exactly that point.
`TestStatusOffGivesUpWhenThereIsNoSession` covers the give-up path. Tests close
sessions with `defer func() { _ = s.Close() }()` so errcheck passes.

- [ ] **Step 9: Install tmux in CI** — not pushed: the agent's GitHub token has
  no `workflow` scope. The YAML below is in the Task 4 PR description for the
  owner to add.

In `.github/workflows/ci.yml`, in the `go` job, before `task test:go`:

```yaml
      - name: Install tmux
        # The pty package tests tmux behaviour against a private socket, so a
        # real tmux must be present or those tests silently skip.
        run: sudo apt-get update && sudo apt-get install -y tmux
```

- [x] **Step 10: Commit**

```bash
git add go/internal/worker/pty go/go.mod go/go.sum .github/workflows/ci.yml
git commit -m "Add pty sessions and tmux control for interactive agents"
```

---

## Task 5: The agent adapter

**Files:**
- Create: `go/internal/worker/agents/agents.go`, `go/internal/worker/agents/claudecode.go`
- Delete: `go/internal/worker/agents/doc.go`
- Test: `go/internal/worker/agents/agents_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces: `agents.Adapter` with `Name() string` and `AgentCommand() (prog string, args []string)`; `agents.Get(name string) (Adapter, error)`; `agents.Names() []string`; registered name `"claude-code"`.

The adapter deliberately knows nothing about tmux or the control plane. It only says which program is the agent, so nothing above it names Claude.

- [x] **Step 1: Write the failing test**

Create `go/internal/worker/agents/agents_test.go`:

```go
func TestGetClaudeCode(t *testing.T) {
	a, err := agents.Get("claude-code")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if a.Name() != "claude-code" {
		t.Fatalf("Name = %q, want claude-code", a.Name())
	}
	prog, _ := a.AgentCommand()
	if prog != "claude" {
		t.Fatalf("prog = %q, want claude", prog)
	}
}

func TestGetUnknownAdapter(t *testing.T) {
	if _, err := agents.Get("nope"); err == nil {
		t.Fatal("want an error for an unknown adapter")
	}
}

func TestNamesIncludesClaudeCode(t *testing.T) {
	if !slices.Contains(agents.Names(), "claude-code") {
		t.Fatalf("Names() = %v, want it to contain claude-code", agents.Names())
	}
}
```

- [x] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/worker/agents/ -v`
Expected: compile error, `agents.Get` undefined.

- [x] **Step 3: Implement**

Delete `doc.go`. Create `go/internal/worker/agents/agents.go`:

```go
// Package agents defines the agent adapter interface. Vendor-specific
// adapters live behind it, so nothing above this package knows which agent is
// running. Adapters name a program; they know nothing about pty, tmux or the
// control plane.
package agents

import "fmt"

// Adapter describes one agent CLI.
type Adapter interface {
	// Name is the stable identifier reported in worker capabilities.
	Name() string
	// AgentCommand is the program to run and its arguments.
	AgentCommand() (prog string, args []string)
}

var registry = map[string]Adapter{
	claudeCode{}.Name(): claudeCode{},
}

// Get returns the adapter registered under name.
func Get(name string) (Adapter, error) {
	a, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown agent adapter %q", name)
	}
	return a, nil
}

// Names lists every registered adapter, for worker capabilities.
func Names() []string {
	out := make([]string, 0, len(registry))
	for n := range registry {
		out = append(out, n)
	}
	return out
}
```

Create `go/internal/worker/agents/claudecode.go`:

```go
package agents

type claudeCode struct{}

func (claudeCode) Name() string { return "claude-code" }

func (claudeCode) AgentCommand() (string, []string) { return "claude", nil }
```

- [x] **Step 4: Run it and confirm it passes**

Run: `go -C go test -race ./internal/worker/agents/ -v`
Expected: PASS.

- [x] **Step 5: Commit**

```bash
git add go/internal/worker/agents
git commit -m "Add the agent adapter interface and a Claude Code adapter"
```

---

## Task 6: One writer and a router on the worker connection

`connection.go` runs an errgroup with a heartbeat writer and a reader, and the reader returns an error on any frame that is not a heartbeat ack. Three changes: route every outbound message through one channel drained by one goroutine (`coder/websocket` permits one concurrent writer); make the reader dispatch by type and ignore bodies it does not know; and let a session runtime hook into each connection. With no hooks set, behaviour is unchanged and the existing tests must still pass.

**Files:**
- Modify: `go/internal/worker/connection/connection.go`
- Test: `go/internal/worker/connection/connection_test.go` (new)

**Interfaces:**
- Consumes: nothing.
- Produces:
  - inside `connection`, an outbound `chan *workerv1.WorkerMessage` of capacity 256 and a `send(msg *workerv1.WorkerMessage) bool` closure. `false` means the queue was full and the message was dropped.
  - `connection.Hooks` interface, set as `Config.Session` (nil means no terminal support):

    ```go
    // Hooks lets a long-lived session runtime follow each connection. All
    // methods are called from the connection's goroutines and must not block.
    type Hooks interface {
    	// Connected runs after each welcome, with the features the control
    	// plane listed and the queue to send through.
    	Connected(features []string, send func(*workerv1.WorkerMessage) bool)
    	// Disconnected runs when the connection ends, before any reconnect.
    	Disconnected()
    	// Handle receives every session message from the control plane.
    	Handle(msg *workerv1.ControlPlaneMessage)
    }
    ```

- [x] **Step 1: Write the failing test**

Create `go/internal/worker/connection/connection_test.go`. It drives the package against a test server that speaks the real handshake, writes many messages concurrently, and asserts framing stays intact:

```go
func TestConcurrentSendsAreSerialised(t *testing.T) {
	// A control plane that completes the handshake then records every frame.
	got := make(chan *workerv1.WorkerMessage, 1024)
	srv := newTestControlPlane(t, got)
	defer srv.Close()

	send, stop := startWorker(t, srv.URL)
	defer stop()

	// Twenty goroutines each enqueue ten outputs while heartbeats also run.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{
					SessionOutput: &workerv1.SessionOutput{
						SessionId: "tsess_00000000000000000000000000",
						Seq:       uint64(i*10 + j),
						Data:      []byte("x"),
					}}})
			}
		}(i)
	}
	wg.Wait()

	// Every frame must decode; a concurrent-writer bug corrupts framing.
	deadline := time.After(10 * time.Second)
	seen := 0
	for seen < 200 {
		select {
		case m := <-got:
			if m.GetSessionOutput() != nil {
				seen++
			}
		case <-deadline:
			t.Fatalf("got %d outputs, want 200", seen)
		}
	}
}
```

Implement `newTestControlPlane` and `startWorker` as helpers in the same file, using `workerws.Read` and `workerws.Write` so the test speaks the real binding. `startWorker` runs `connection.Run` with a test `Hooks` that captures the `send` closure from `Connected`, and returns that closure and a stop function.

Add two more tests in the same file:

- `TestUnknownBodyIsIgnored`: the test control plane, after the welcome, writes a `ControlPlaneMessage` with an empty body (which is how a field from a newer control plane decodes), then a heartbeat ack. Assert the connection stays up and the worker keeps sending heartbeats.
- `TestHooksFollowEachConnection`: the test control plane closes the connection after the first welcome and accepts the second. Assert `Connected` ran twice with the welcome's `features`, and `Disconnected` ran once between them.

- [x] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/worker/connection/ -v`
Expected: fails to compile — there is no way to enqueue an outbound message today.

- [x] **Step 3: Refactor to a single writer**

In `session()` in `connection.go`, replace the direct heartbeat write with a queue and one draining goroutine:

```go
	out := make(chan *workerv1.WorkerMessage, 256)

	// send enqueues msg, reporting whether it was accepted. A full queue means
	// the connection cannot keep up; the caller decides what to drop. Never
	// block here: blocking would stall whatever produced the message, and for
	// terminal output that means stalling the agent itself.
	send := func(msg *workerv1.WorkerMessage) bool {
		select {
		case out <- msg:
			return true
		default:
			return false
		}
	}

	g.Go(func() error {
		for {
			select {
			case <-gctx.Done():
				return gctx.Err()
			case msg := <-out:
				if err := workerws.Write(gctx, conn, msg); err != nil {
					return err
				}
			}
		}
	})
```

The heartbeat goroutine now calls `send(...)` instead of `workerws.Write`. After the welcome, call `cfg.Session.Connected(welcome.GetFeatures(), send)` when `cfg.Session` is set, and `defer cfg.Session.Disconnected()`.

Replace the reader's "ack or error" check with a router:

```go
			switch msg.GetBody().(type) {
			case *workerv1.ControlPlaneMessage_HeartbeatAck:
				wd.Kick()
			case *workerv1.ControlPlaneMessage_SessionAssigned,
				*workerv1.ControlPlaneMessage_SessionAttach,
				*workerv1.ControlPlaneMessage_SessionInput,
				*workerv1.ControlPlaneMessage_SessionResize:
				wd.Kick()
				if cfg.Session != nil {
					cfg.Session.Handle(&msg)
				}
			default:
				// A body this worker does not know: a newer control plane, or a
				// nil body from an unknown oneof field. Never a reason to drop
				// the connection.
				log.Debug("ignoring unknown frame from control plane", slog.String("body", fmt.Sprintf("%T", msg.GetBody())))
			}
```

- [x] **Step 4: Run every worker and transport test**

Run: `go -C go test -race ./internal/worker/... ./internal/transport/...`
Expected: PASS, including the pre-existing heartbeat and workerws tests, which must be unchanged.

- [x] **Step 5: Commit**

```bash
git add go/internal/worker/connection
git commit -m "Serialise worker frames and route control-plane messages by type"
```

---

## Task 7: The worker session runtime

The glue: start the PTY, chunk output, number it, drop under backpressure, announce on each connection, answer attach with a snapshot, apply input and resize, and report status.

**Lifetime.** The runtime is created once by the daemon and outlives every connection. It implements `connection.Hooks` (Task 6). A reconnect never restarts the PTY; only the runtime's `send` and session id change. While offline, or before `SessionAssigned` arrives, the pump keeps reading the PTY and drops what it reads. No viewer can be attached then, and tmux keeps the scrollback.

**Files:**
- Create: `go/internal/worker/session/session.go`
- Test: `go/internal/worker/session/session_test.go`
- Modify: `go/internal/worker/daemon/daemon.go`, `go/internal/worker/connection/connection.go`, `go/internal/platform/config/config.go`, `.env.example`

**Interfaces:**
- Consumes: `pty.Start`, `pty.Tmux`, `agents.Get`, `connection.Hooks` and `send func(*workerv1.WorkerMessage) bool` from Task 6, `workerws.FeatureTerminalSessions` from Task 3.
- Produces:
  - `session.Config{Agent, TmuxSession, WorkspaceDir string; HistoryLimit, SnapshotLines int; Cols, Rows uint16}`
  - `session.New(cfg Config, log *slog.Logger) (*session.Runtime, error)`. No `send` at construction: it arrives with each connection.
  - `(*Runtime).Start(ctx context.Context) error`, `.Close() error`
  - `connection.Hooks` methods: `.Connected(features []string, send func(*workerv1.WorkerMessage) bool)`, `.Disconnected()`, `.Handle(msg *workerv1.ControlPlaneMessage)`. `Handle` dispatches to `.OnAssigned(m *workerv1.SessionAssigned)`, `.OnAttach(ctx context.Context, a *workerv1.SessionAttach)`, `.OnInput(m *workerv1.SessionInput)` and `.OnResize(m *workerv1.SessionResize)`.
  - `session.ErrAgentMismatch`, logged with the control plane's `detail` when an announce is refused.
  - Test seams in the same package: `NewForTest(t *testing.T, send func(*workerv1.WorkerMessage) bool) *Runtime`, `(*Runtime).PumpOnce(b []byte)`, `(*Runtime).EmitSnapshot(viewerID string, data []byte)`

- [x] **Step 1: Write the failing tests**

Create `go/internal/worker/session/session_test.go`:

```go
// A viewer that cannot keep up must never stall the agent. Chunks are dropped
// and seq keeps advancing, so a viewer can detect the gap and re-attach.
func TestSlowConsumerDropsRatherThanBlocks(t *testing.T) {
	accepted := make(chan *workerv1.WorkerMessage, 4) // deliberately tiny
	send := func(m *workerv1.WorkerMessage) bool {
		select {
		case accepted <- m:
			return true
		default:
			return false // full: the runtime must cope, not block
		}
	}

	rt := session.NewForTest(t, send)
	done := make(chan struct{})
	go func() { rt.PumpOnce(bytes.Repeat([]byte("x"), 1<<20)); close(done) }()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("pump blocked on a slow consumer; it must drop instead")
	}

	first := (<-accepted).GetSessionOutput()
	var last *workerv1.SessionOutput
	for len(accepted) > 0 {
		last = (<-accepted).GetSessionOutput()
	}
	if last == nil || last.Seq <= first.Seq+1 {
		t.Fatalf("seq did not advance past dropped chunks: first=%d last=%v", first.Seq, last)
	}
}

func TestChunksNeverExceedTheFrameBudget(t *testing.T) {
	var sizes []int
	send := func(m *workerv1.WorkerMessage) bool {
		if o := m.GetSessionOutput(); o != nil {
			sizes = append(sizes, len(o.Data))
		}
		return true
	}
	rt := session.NewForTest(t, send)
	rt.PumpOnce(bytes.Repeat([]byte("y"), 200<<10))

	for _, n := range sizes {
		if n > 32<<10 {
			t.Fatalf("chunk of %d bytes exceeds the 32 KiB budget", n)
		}
	}
}

func TestSnapshotIsChunkedAndEndsWithFinal(t *testing.T) {
	var frames []*workerv1.SessionSnapshot
	send := func(m *workerv1.WorkerMessage) bool {
		if s := m.GetSessionSnapshot(); s != nil {
			frames = append(frames, s)
		}
		return true
	}
	rt := session.NewForTest(t, send)
	rt.EmitSnapshot("viewer-1", bytes.Repeat([]byte("z"), 150<<10))

	if len(frames) < 2 {
		t.Fatalf("got %d frames, want several for a 150 KiB snapshot", len(frames))
	}
	finals := 0
	for i, f := range frames {
		if f.ViewerId != "viewer-1" {
			t.Fatalf("frame %d addressed to %q", i, f.ViewerId)
		}
		if f.Final {
			finals++
		}
	}
	if finals != 1 || !frames[len(frames)-1].Final {
		t.Fatalf("want exactly one final frame and it must be last; finals=%d", finals)
	}
}

// The worker only speaks session messages to a control plane that said it
// understands them, and re-announces on every connection.
func TestAnnouncesOnlyWhenTheFeatureIsListed(t *testing.T) {
	var got []*workerv1.WorkerMessage
	send := func(m *workerv1.WorkerMessage) bool { got = append(got, m); return true }
	rt := session.NewForTest(t, nil)

	rt.Connected(nil, send)
	if len(got) != 0 {
		t.Fatalf("sent %d messages to a control plane without terminal support", len(got))
	}
	rt.Disconnected()

	rt.Connected([]string{workerws.FeatureTerminalSessions}, send)
	if len(got) == 0 {
		t.Fatal("sent nothing after a welcome listing terminal_sessions")
	}
	a := got[0].GetSessionAnnounce()
	if a == nil || a.TmuxName == "" || a.AgentType == "" {
		t.Fatalf("first message = %v, want a complete SessionAnnounce", got[0])
	}
}

// Output before an id is assigned is dropped, and output after carries it.
func TestOutputCarriesTheAssignedID(t *testing.T) {
	var outs []*workerv1.SessionOutput
	send := func(m *workerv1.WorkerMessage) bool {
		if o := m.GetSessionOutput(); o != nil {
			outs = append(outs, o)
		}
		return true
	}
	rt := session.NewForTest(t, nil)
	rt.Connected([]string{workerws.FeatureTerminalSessions}, send)

	rt.PumpOnce([]byte("before"))
	if len(outs) != 0 {
		t.Fatalf("sent output before SessionAssigned")
	}
	rt.OnAssigned(&workerv1.SessionAssigned{SessionId: "tsess_00000000000000000000000000"})
	rt.PumpOnce([]byte("after"))
	if len(outs) != 1 || outs[0].SessionId != "tsess_00000000000000000000000000" {
		t.Fatalf("outs = %v, want one chunk stamped with the assigned id", outs)
	}
}

func TestEmptySnapshotStillSendsOneFinalFrame(t *testing.T) {
	var frames []*workerv1.SessionSnapshot
	send := func(m *workerv1.WorkerMessage) bool {
		if s := m.GetSessionSnapshot(); s != nil {
			frames = append(frames, s)
		}
		return true
	}
	rt := session.NewForTest(t, send)
	rt.EmitSnapshot("viewer-1", nil)

	if len(frames) != 1 || !frames[0].Final {
		t.Fatalf("want one final frame for an empty snapshot, got %d", len(frames))
	}
}
```

`NewForTest(t, send)` sets `send` as if `Connected` had already run with terminal support and an id had already been assigned, so the backpressure and chunking tests above need no handshake. Passing `nil` gives a runtime that is offline and unassigned.

- [x] **Step 2: Run them and confirm they fail**

Run: `go -C go test ./internal/worker/session/ -v`
Expected: compile error, package `session` does not exist.

- [x] **Step 3: Implement the runtime**

Create `go/internal/worker/session/session.go`. The rules that matter:

```go
// maxChunk keeps one output or snapshot payload inside workerws.MaxFrameBytes
// (64 KiB) with room for protobuf overhead.
const maxChunk = 32 << 10

// pump reads the pty forever and publishes chunks. It must never block on the
// outbound queue: a slow viewer would otherwise fill the pty buffer and freeze
// the agent. Dropping is safe because tmux still holds the scrollback.
func (r *Runtime) pump(ctx context.Context) error {
	buf := make([]byte, maxChunk)
	for {
		n, err := r.pty.Read(buf)
		if n > 0 {
			r.mu.Lock()
			r.seq++
			seq := r.seq
			r.lastOutput = r.now()
			r.mu.Unlock()

			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			// send and sessionID change on every reconnect, so read both under
			// the lock. Offline or unassigned: drop, since tmux keeps the bytes.
			r.mu.Lock()
			send, id := r.send, r.sessionID
			r.mu.Unlock()
			if send != nil && id != "" {
				msg := &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{
					SessionOutput: &workerv1.SessionOutput{
						SessionId: id, Seq: seq, Data: chunk,
					}}}
				if !send(msg) {
					r.dropped.Add(1) // seq already advanced; the gap is the signal
				}
			}
		}
		if err != nil {
			return err // pty EOF: the agent exited
		}
	}
}
```

`OnAttach` orders the snapshot so no bytes are lost at the seam:

```go
// OnAttach replies to one viewer with scrollback, then resumes streaming.
// Live output is buffered BEFORE capture-pane runs, so no bytes fall into the
// gap between capturing and streaming. Overlap at the seam is harmless.
func (r *Runtime) OnAttach(ctx context.Context, a *workerv1.SessionAttach) {
	r.beginBuffering()
	if a.Cols > 0 && a.Rows > 0 {
		_ = r.pty.Resize(uint16(a.Cols), uint16(a.Rows))
	}
	data, err := r.tmux.Capture(ctx, r.cfg.SnapshotLines)
	if err != nil {
		r.log.Warn("capture-pane failed", slog.Any("error", err))
		data = nil
	}
	r.EmitSnapshot(a.ViewerId, data)
	r.flushBuffered()
}
```

`EmitSnapshot` splits `data` into `maxChunk` pieces numbered from 0, setting `Final` on the last — and emitting exactly one final frame when `data` is empty. `OnInput` writes `m.Data` straight to the PTY. `OnResize` calls `pty.Resize`. A ticker emits `SessionStatus` on state change and at most every 2 seconds while running, carrying `lastOutput.UnixMilli()`.

`Start` calls `tmux.Available()` first, resolves the adapter with `agents.Get(cfg.Agent)`, builds the command with `tmux.NewSessionArgs(cfg.WorkspaceDir, prog, args)`, starts the PTY, then calls `tmux.StatusOff`.

**History limit (D-013).** tmux scrollback is the only record of what happened while no tab was open, so the session keeps `cfg.HistoryLimit` lines (default 50,000). tmux applies `history-limit` only to windows created after it is set, so it must be set in the same tmux invocation, before `new-session`: add a `pty.Tmux.HistoryLimit int` field and, when it is above zero, have `NewSessionArgs` prefix `start-server ; set-option -g history-limit N ;` (as separate `;` arguments) to the `new-session -A` command. An existing session keeps the limit it was created with until it is recreated; log that at startup when the session already existed. Add a tmux test that creates a session with a limit of 12345 and reads it back with `display-message -p '#{history_limit}'`.

The connection hooks:

- `Connected(features, send)` stores `send` and clears the session id. If `features` contains `workerws.FeatureTerminalSessions`, it sends `SessionAnnounce{TmuxName: cfg.TmuxSession, WorkspaceDir: cfg.WorkspaceDir, AgentType: cfg.Agent}`. Otherwise it sends nothing and logs once that the control plane has no terminal support.
- `Disconnected()` clears `send` and the session id.
- `OnAssigned(m)`: if `m.Refusal` is set, it logs `ErrAgentMismatch` (or the refusal name) with `m.Detail` and keeps the id empty, so nothing is streamed. Otherwise it stores `m.SessionId` and sends a `SessionStatus` straight away, so the control plane learns the current state without waiting for the ticker.
- `Handle(msg)` switches on the body and calls `OnAssigned`, `OnAttach`, `OnInput` or `OnResize`. Each of the last three ignores a message whose `session_id` is not the assigned one.

- [x] **Step 4: Run them and confirm they pass**

Run: `go -C go test -race ./internal/worker/session/ -v`
Expected: PASS.

- [x] **Step 5: Add an Int config helper**

`platform/config` has `String`, `Required`, `Duration` and `Bool` but no `Int`. Add one beside `Duration`, in the same style:

```go
// Int parses key as a base-10 integer.
func (e *Env) Int(key string, def int) int {
	v, ok := e.lookup(key)
	if !ok || v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}
```

Add a test in `config_test.go` covering a valid value, an invalid value falling back to the default, and an unset key.

- [x] **Step 6: Wire it into the daemon and connection**

In `daemon.go`, report real capabilities instead of the empty slices currently sent:

```go
		Capabilities: &workerv1.WorkerCapabilities{
			Agents:   agents.Names(),
			Features: []string{"pty", "tmux"},
		},
```

and load the new settings:

```go
	cfg.Agent = e.String("RO_AGENT", "claude-code")
	cfg.TmuxSession = e.String("RO_TMUX_SESSION", "ro-main")
	cfg.WorkspaceDir = e.Required("RO_WORKSPACE_DIR")
	cfg.HistoryLimit = e.Int("RO_TMUX_HISTORY_LIMIT", 50000)
	cfg.SnapshotLines = e.Int("RO_SNAPSHOT_LINES", cfg.HistoryLimit)
```

In `daemon.go`, construct the runtime **once**, before `connection.Run`, call `Start`, and pass it as `connection.Config{Session: rt}`. Do not create it inside the connection: `session()` runs again on every reconnect, and a new runtime would restart the PTY. `Close` it when the daemon shuts down.

- [x] **Step 7: Document the settings**

Add to `.env.example`, in the worker section, matching its neighbours' comment style:

```bash
# Agent adapter the worker runs. Must be one the worker binary knows.
RO_AGENT=claude-code
# tmux session the agent runs inside. It survives worker restarts.
RO_TMUX_SESSION=ro-main
# Directory the agent runs in. Required: there is no safe default.
RO_WORKSPACE_DIR=
# Lines of scrollback tmux keeps. This is the only history of what the agent
# did while no tab was open (D-013). Applies when the tmux session is created.
RO_TMUX_HISTORY_LIMIT=50000
# Lines of tmux scrollback replayed to a viewer on attach. Defaults to the
# history limit, so a new tab gets the whole history.
# RO_SNAPSHOT_LINES=
```

- [x] **Step 8: Run the whole Go suite**

Run: `task test:go`
Expected: PASS.

- [x] **Step 9: Commit**

```bash
git add go/internal/worker go/internal/platform/config .env.example
git commit -m "Run an agent in tmux and stream its terminal from the worker"
```

---

## Task 8: Control-plane session records

The terminals service: the production caller that creates session rows, by answering `SessionAnnounce`. It lives in the new `controlplane/terminals` package (D-008), which Task 10 extends with the browser side.

**Files:**
- Create: `go/internal/controlplane/terminals/service.go`
- Test: `go/internal/controlplane/terminals/service_test.go`

**Interfaces:**
- Consumes: `store.Store`, `store.TerminalSessionRecord`, `events.*` (Task 2), `workerv1.SessionAnnounce` and `workerv1.SessionAssigned` (Task 3).
- Produces:
  - `terminals.New(st store.Store, clk clock.Clock, log *slog.Logger) *terminals.Service`
  - `(*Service).Ensure(ctx context.Context, workerID, tmuxName, agentType, workspaceDir string) (store.TerminalSessionRecord, error)`, returning `terminals.ErrAgentMismatch` when the live row's `agent_type` differs
  - `(*Service).Announce(ctx context.Context, workerID string, a *workerv1.SessionAnnounce) *workerv1.SessionAssigned`: validates the fields, calls `Ensure`, and turns the result or the error into the reply. It returns no Go error, because the reply is what goes back to the worker; internal errors are logged and returned as `REFUSAL_INVALID` with a generic detail.
  - `(*Service).RecordExit(ctx context.Context, sessionID string) error`
  - `(*Service).RecordInput(ctx context.Context, sessionID string, n int) error`
  - `(*Service).List(ctx context.Context, workerID string) ([]store.TerminalSessionRecord, error)`
  - `(*Service).WorkerOf(ctx context.Context, sessionID string) (workerID string, err error)`, used by Task 10 to route a browser to the right worker

- [x] **Step 1: Write the failing test**

Create `go/internal/controlplane/terminals/service_test.go`, against the memory store:

```go
func TestEnsureIsIdempotentAndWritesOneEvent(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := terminals.New(st, fixedClock, slog.New(slog.DiscardHandler))

	a, err := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	b, err := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")
	if err != nil {
		t.Fatalf("ensure again: %v", err)
	}
	if a.ID != b.ID {
		t.Fatalf("got two sessions %q and %q, want one", a.ID, b.ID)
	}

	evts, err := st.ListEvents(ctx, events.SubjectTerminalSession, a.ID)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(evts) != 1 || evts[0].Type != events.TerminalSessionStarted {
		t.Fatalf("events = %v, want exactly one terminal_session.started", evts)
	}
}

func TestRecordInputStoresCountsNotBytes(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := terminals.New(st, fixedClock, slog.New(slog.DiscardHandler))
	cs, _ := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")

	if err := svc.RecordInput(ctx, cs.ID, 12); err != nil {
		t.Fatalf("record input: %v", err)
	}

	evts, _ := st.ListEvents(ctx, events.SubjectTerminalSession, cs.ID)
	last := evts[len(evts)-1]
	if last.Type != events.TerminalSessionInputSent {
		t.Fatalf("type = %q", last.Type)
	}
	if got := last.Payload["bytes"]; got != 12 && got != float64(12) {
		t.Fatalf("payload bytes = %v, want 12", got)
	}
	if len(last.Payload) != 1 {
		t.Fatalf("payload = %v, want only a byte count and no input content", last.Payload)
	}
}

func TestRecordExitEndsTheSession(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := terminals.New(st, fixedClock, slog.New(slog.DiscardHandler))
	cs, _ := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")

	if err := svc.RecordExit(ctx, cs.ID); err != nil {
		t.Fatalf("record exit: %v", err)
	}
	got, err := st.GetTerminalSession(ctx, cs.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.EndedAt == nil {
		t.Fatal("EndedAt is nil, want it set")
	}
}

// Changing RO_AGENT under a live session must not relabel it.
func TestAnnounceRefusesADifferentAgent(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := terminals.New(st, fixedClock, slog.New(slog.DiscardHandler))

	first := svc.Announce(ctx, "worker_x", &workerv1.SessionAnnounce{
		TmuxName: "ro-main", WorkspaceDir: "/srv/project", AgentType: "claude-code"})
	if first.SessionId == "" || first.Refusal != workerv1.SessionAssigned_REFUSAL_UNSPECIFIED {
		t.Fatalf("first announce = %v, want an id", first)
	}

	again := svc.Announce(ctx, "worker_x", &workerv1.SessionAnnounce{
		TmuxName: "ro-main", WorkspaceDir: "/srv/project", AgentType: "claude-code"})
	if again.SessionId != first.SessionId {
		t.Fatalf("re-announce got %q, want the same id %q", again.SessionId, first.SessionId)
	}

	other := svc.Announce(ctx, "worker_x", &workerv1.SessionAnnounce{
		TmuxName: "ro-main", WorkspaceDir: "/srv/project", AgentType: "codex"})
	if other.Refusal != workerv1.SessionAssigned_REFUSAL_AGENT_MISMATCH || other.SessionId != "" {
		t.Fatalf("mismatched announce = %v, want an AGENT_MISMATCH refusal", other)
	}
}

func TestAnnounceRefusesEmptyFields(t *testing.T) {
	svc := terminals.New(memory.New(), fixedClock, slog.New(slog.DiscardHandler))
	got := svc.Announce(context.Background(), "worker_x", &workerv1.SessionAnnounce{TmuxName: "ro-main"})
	if got.Refusal != workerv1.SessionAssigned_REFUSAL_INVALID {
		t.Fatalf("got %v, want REFUSAL_INVALID", got)
	}
}
```

- [x] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/controlplane/terminals/ -v`
Expected: compile error, package does not exist.

- [x] **Step 3: Implement**

Create `service.go`. `Ensure` mints a candidate id with `ids.New(ids.TerminalSession)` and runs one transaction calling `EnsureTerminalSession`; if the returned row was not created and its `AgentType` differs from the requested one, it returns `ErrAgentMismatch`, wrapped with both names for the reply's `detail`. Only when `created` is true does it append `terminal_session.started`, so the state change and its ledger entry commit together, as `store`'s doc comment requires. `RecordExit` calls `EndTerminalSession` and appends `terminal_session.exited` in the same transaction. `RecordInput` appends `terminal_session.input_sent` with payload `map[string]any{"bytes": n}` and nothing else.

- [x] **Step 4: Run it and confirm it passes**

Run: `go -C go test -race ./internal/controlplane/terminals/ -v`
Expected: PASS.

- [x] **Step 5: Commit**

```bash
git add go/internal/controlplane/terminals
git commit -m "Answer session announces and track terminal sessions"
```

---

## Task 9: The gateway: registry, outbound queue and router

Today the gateway's read loop accepts only heartbeats, and the loop is the only writer. This task lets the rest of the control plane reach a connected worker and receive its session messages, without two goroutines ever writing to one connection.

**Files:**
- Create: `go/internal/controlplane/workers/gateway/registry.go`
- Modify: `go/internal/controlplane/workers/gateway/gateway.go`
- Test: `go/internal/controlplane/workers/gateway/registry_test.go`, `gateway_test.go` (new)

**Interfaces:**
- Consumes: the Task 3 messages and `workerws.FeatureTerminalSessions`.
- Produces:
  - `gateway.ErrWorkerOffline`, `gateway.ErrQueueFull`
  - `gateway.NewRegistry() *Registry`; `(*Registry).Send(workerID string, msg *workerv1.ControlPlaneMessage) error`. `Send` never blocks: it enqueues on that worker's outbound queue or returns one of the two errors.
  - `gateway.SessionHandler`, implemented by Task 10. A nil handler means no terminal support, and the welcome lists no feature.

    ```go
    // SessionHandler receives a worker's session messages. Methods are called
    // from the connection's read loop and must not block on the network.
    type SessionHandler interface {
    	// Announce answers SessionAnnounce. The gateway queues the reply.
    	Announce(ctx context.Context, workerID string, a *workerv1.SessionAnnounce) *workerv1.SessionAssigned
    	// Assigned runs after the reply is queued, so anything it sends through
    	// the registry (such as re-attaching waiting viewers) arrives after it.
    	Assigned(ctx context.Context, workerID, sessionID string)
    	// FromWorker receives SessionOutput, SessionSnapshot and SessionStatus.
    	FromWorker(ctx context.Context, workerID string, msg *workerv1.WorkerMessage)
    	// WorkerGone runs once when the worker's connection ends.
    	WorkerGone(ctx context.Context, workerID string)
    }
    ```
  - `gateway.New(svc *workers.Service, reg *Registry, sessions SessionHandler, sessionTimeout time.Duration, log *slog.Logger) *Handler`

- [x] **Step 1: Write the failing registry tests**

Create `registry_test.go`:

```go
func TestSendToAnOfflineWorker(t *testing.T) {
	reg := gateway.NewRegistry()
	err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{})
	if !errors.Is(err, gateway.ErrWorkerOffline) {
		t.Fatalf("err = %v, want ErrWorkerOffline", err)
	}
}

// A reconnect registers a new connection before the old one has finished
// closing. The old one's cleanup must not remove the new entry.
func TestNewerConnectionReplacesOlder(t *testing.T) {
	reg := gateway.NewRegistry()
	oldQ, newQ := gateway.NewOutboundForTest(4), gateway.NewOutboundForTest(4)

	unregisterOld := reg.Register("worker_x", oldQ)
	reg.Register("worker_x", newQ)
	unregisterOld()

	if err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{}); err != nil {
		t.Fatalf("send after old cleanup: %v, want the new connection to remain", err)
	}
	if newQ.Len() != 1 || oldQ.Len() != 0 {
		t.Fatalf("queued old=%d new=%d, want the message on the new connection", oldQ.Len(), newQ.Len())
	}
}

func TestFullQueueIsReportedNotBlocked(t *testing.T) {
	reg := gateway.NewRegistry()
	reg.Register("worker_x", gateway.NewOutboundForTest(1))
	_ = reg.Send("worker_x", &workerv1.ControlPlaneMessage{})
	if err := reg.Send("worker_x", &workerv1.ControlPlaneMessage{}); !errors.Is(err, gateway.ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull", err)
	}
}
```

`NewOutboundForTest(n)` and `Len()` are test seams in the package: an outbound queue of capacity `n` with no writer goroutine.

- [x] **Step 2: Write the failing gateway tests**

Create `gateway_test.go`. Run the real handler on `httptest.NewServer` with the memory store, a fake `SessionHandler` that records calls, and a test worker that speaks `workerws.Read`/`Write`:

- `TestWelcomeListsTerminalSessionsOnlyWithAHandler`: with a nil handler the welcome's `features` is empty; with the fake it contains `workerws.FeatureTerminalSessions`.
- `TestAnnounceGetsTheHandlersReply`: the worker sends `SessionAnnounce`; assert it receives the `SessionAssigned` the fake returned, and that the fake's `Assigned` ran after.
- `TestSessionMessagesReachTheHandler`: a `SessionOutput` from the worker arrives at `FromWorker` with the right worker id.
- `TestUnknownBodyIsIgnored`: the worker sends a `WorkerMessage` with an empty body, then a heartbeat. Assert the heartbeat is acked and the connection stays open.
- `TestRegistrySendsReachTheWorker`: after the welcome, call `reg.Send` with a `SessionInput` from twenty goroutines at once while heartbeats run. Assert the worker decodes every frame, so writes never interleave.
- `TestWorkerGoneRunsOnDisconnect`: close the worker; assert `WorkerGone` ran once and `reg.Send` now returns `ErrWorkerOffline`.

- [x] **Step 3: Run them and confirm they fail**

Run: `go -C go test ./internal/controlplane/workers/gateway/ -v`
Expected: compile errors: `NewRegistry`, `SessionHandler` and the new `New` signature do not exist.

- [x] **Step 4: Implement the registry and outbound queue**

`registry.go` holds `map[workerID]*outbound` behind a mutex. `Register` stores the entry and returns an `unregister` that deletes it **only if it still points at the same queue**. An outbound queue is a `chan *workerv1.ControlPlaneMessage` of capacity 256; `enqueue` uses `select` with `default` so it never blocks.

- [x] **Step 5: Give each connection one writer and a router**

In `gateway.go`, after the welcome is accepted:

1. Create the connection's outbound queue and start one writer goroutine that drains it with `workerws.Write`. From here on, nothing else writes to `conn`.
2. Write the welcome through the queue, with `Features: []string{workerws.FeatureTerminalSessions}` when `h.sessions != nil`.
3. `unregister := h.reg.Register(workerID, out)`, deferred together with `h.sessions.WorkerGone(...)`.
4. Replace the "heartbeat or close" check in `loop` with a switch on the body:

```go
		switch b := msg.GetBody().(type) {
		case *workerv1.WorkerMessage_Heartbeat:
			// existing heartbeat handling; the ack goes through out.enqueue.
			// If the queue is full the connection is not keeping up: close it
			// and let the worker reconnect.
		case *workerv1.WorkerMessage_SessionAnnounce:
			if h.sessions == nil {
				continue
			}
			reply := h.sessions.Announce(ctx, workerID, b.SessionAnnounce)
			out.enqueue(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionAssigned{SessionAssigned: reply}})
			if reply.GetSessionId() != "" {
				h.sessions.Assigned(ctx, workerID, reply.GetSessionId())
			}
		case *workerv1.WorkerMessage_SessionOutput,
			*workerv1.WorkerMessage_SessionSnapshot,
			*workerv1.WorkerMessage_SessionStatus:
			if h.sessions != nil {
				h.sessions.FromWorker(ctx, workerID, &msg)
			}
		default:
			log.Debug("ignoring unknown frame from worker", slog.String("body", fmt.Sprintf("%T", msg.GetBody())))
		}
```

Every recognised frame kicks the watchdog, so a busy session never looks idle. A `WorkerHello` after the first frame stays a protocol violation, as today.

- [x] **Step 6: Wire it in `app.go`**

Construct one `gateway.NewRegistry()` and pass it to `gateway.New`, with a nil `SessionHandler` for now. Task 10 replaces the nil with the terminals bridge.

- [x] **Step 7: Run the Go suite**

Run: `go -C go test -race ./internal/controlplane/... ./internal/transport/...`
Expected: PASS, including the existing gateway behaviour (heartbeats, superseded sessions, timeouts), which must be unchanged.

- [x] **Step 8: Commit**

```bash
git add go/internal/controlplane/workers/gateway go/internal/controlplane/app
git commit -m "Route worker messages and reach connected workers through a registry"
```

---

## Task 10: The browser endpoint

The browser side of `controlplane/terminals`: the viewer hub, the stream endpoint, the discovery endpoint, and the bridge that implements `gateway.SessionHandler` so worker messages reach browsers. `controlplane/realtime` is not touched; its doc comment ("it reads; it never writes") stays true (D-008).

**Files:**
- Create: `go/internal/controlplane/terminals/wire.go`, `hub.go`, `bridge.go`, `stream.go`, `routes.go`
- Test: `go/internal/controlplane/terminals/wire_test.go`, `hub_test.go`, `bridge_test.go`, `routes_test.go`
- Modify: `go/internal/controlplane/api/api.go`, `go/internal/controlplane/app/app.go`, `protocol/openapi/` (the discovery route and a `TerminalSession` schema), generated `packages/ts/api-client/src/schema.gen.ts`

**Interfaces:**
- Consumes: `terminals.Service` (Task 8), `gateway.Registry`, `gateway.SessionHandler`, `gateway.ErrWorkerOffline` (Task 9).
- Produces:
  - Frame tags, to browser: `0x01` output (8-byte big-endian seq, then bytes), `0x02` snapshot chunk, `0x03` snapshot final chunk, `0x04` status JSON, `0x05` worker offline (no payload). From browser: `0x01` input (raw bytes), `0x02` resize (two big-endian `uint16`s, five bytes total).
  - `terminals.EncodeOutput(seq uint64, data []byte) []byte`, `terminals.EncodeSnapshot(data []byte, final bool) []byte`, `terminals.EncodeStatus(j []byte) []byte`, `terminals.EncodeOffline() []byte`, `terminals.DecodeClient(frame []byte) (terminals.ClientMsg, error)`
  - `terminals.ClientMsg{Kind terminals.ClientKind; Data []byte; Cols, Rows uint16}` with `terminals.ClientInput` and `terminals.ClientResize`
  - `terminals.NewHub() *Hub`, `(*Hub).Add(sessionID string, c *websocket.Conn, cols, rows uint16) (viewerID string, remove func())`, `(*Hub).Broadcast(sessionID string, frame []byte)`, `(*Hub).SendTo(viewerID string, frame []byte)`, `(*Hub).Viewers(sessionID string) []terminals.ViewerSize`, `(*Hub).SetSize(viewerID string, cols, rows uint16)`
  - `terminals.NewBridge(svc *Service, hub *Hub, reg *gateway.Registry, log *slog.Logger) *Bridge`, which implements `gateway.SessionHandler`
  - `GET /api/v1/sessions/{id}/stream` and `GET /api/v1/workers/{id}/sessions`

Binary tagged frames are used rather than JSON so terminal bytes need no encoding.

- [x] **Step 1: Write the failing wire tests**

Create `go/internal/controlplane/terminals/wire_test.go`:

```go
func TestEncodeOutputRoundTrip(t *testing.T) {
	frame := terminals.EncodeOutput(1<<40, []byte("hello"))
	if frame[0] != 0x01 {
		t.Fatalf("tag = %#x, want 0x01", frame[0])
	}
	if got := binary.BigEndian.Uint64(frame[1:9]); got != 1<<40 {
		t.Fatalf("seq = %d, want %d", got, uint64(1<<40))
	}
	if string(frame[9:]) != "hello" {
		t.Fatalf("payload = %q", frame[9:])
	}
}

func TestEncodeSnapshotMarksFinal(t *testing.T) {
	if got := terminals.EncodeSnapshot([]byte("z"), false)[0]; got != 0x02 {
		t.Fatalf("non-final tag = %#x, want 0x02", got)
	}
	if got := terminals.EncodeSnapshot([]byte("z"), true)[0]; got != 0x03 {
		t.Fatalf("final tag = %#x, want 0x03", got)
	}
}

func TestDecodeClientResize(t *testing.T) {
	frame := []byte{0x02, 0x00, 0x84, 0x00, 0x2b} // 132 x 43
	m, err := terminals.DecodeClient(frame)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if m.Kind != terminals.ClientResize || m.Cols != 132 || m.Rows != 43 {
		t.Fatalf("got %+v, want resize 132x43", m)
	}
}

func TestDecodeClientInput(t *testing.T) {
	m, err := terminals.DecodeClient([]byte{0x01, 'h', 'i'})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if m.Kind != terminals.ClientInput || string(m.Data) != "hi" {
		t.Fatalf("got %+v, want input hi", m)
	}
}

func TestEncodeOfflineIsATagAlone(t *testing.T) {
	if got := terminals.EncodeOffline(); len(got) != 1 || got[0] != 0x05 {
		t.Fatalf("offline frame = %v, want [0x05]", got)
	}
}

func TestDecodeClientRejectsShortAndUnknownFrames(t *testing.T) {
	for _, bad := range [][]byte{{}, {0x02, 0x00}, {0x7f, 0x01}} {
		if _, err := terminals.DecodeClient(bad); err == nil {
			t.Fatalf("want an error for %v", bad)
		}
	}
}
```

- [x] **Step 2: Run them and confirm they fail**

Run: `go -C go test ./internal/controlplane/terminals/ -run 'Encode|Decode' -v`
Expected: compile error, the functions do not exist.

- [x] **Step 3: Implement the wire format**

Create `wire.go` with the tag constants, the four encoders, and `DecodeClient`, which returns an error for an empty frame, an unknown tag, or a resize frame that is not exactly five bytes.

- [x] **Step 4: Write the failing hub test**

Create `hub_test.go` asserting that `Broadcast` reaches every viewer of a session and no viewer of a different session, that `SendTo` reaches exactly one viewer, and that `Viewers` reports each viewer's latest size after `SetSize`. Use `httptest` plus `coder/websocket` clients so the test exercises real connections.

Create `bridge_test.go`, driving the `Bridge` directly with a registry whose worker has a test outbound queue:

- `TestOutputIsBroadcastAndSnapshotGoesToOneViewer`: two viewers on one session; `FromWorker` with a `SessionOutput` reaches both, with a `SessionSnapshot` for viewer A reaches only A.
- `TestExitedStatusEndsTheSession`: `FromWorker` with `SessionStatus{STATE_EXITED}` calls `RecordExit` and broadcasts the status frame.
- `TestWorkerGoneTellsViewersAndKeepsThem`: `WorkerGone` sends `0x05` to every viewer of that worker's sessions and leaves them in the hub.
- `TestAssignedReattachesWaitingViewers`: with one viewer waiting, `Assigned` queues a `SessionAttach` for that viewer with its last size.

- [x] **Step 5: Implement the hub and handler**

`hub.go` keeps `map[sessionID]map[viewerID]*viewer` behind a mutex, with one send channel and one writing goroutine per viewer so writes never race. Each viewer also records its last `cols` and `rows`, for re-attach. A viewer whose queue is full is closed rather than allowed to stall the hub, consistent with the rule that a slow viewer must never stall anything upstream.

`bridge.go` implements `gateway.SessionHandler`:

- `Announce` calls `svc.Announce`.
- `Assigned` queues, through the registry, one `SessionAttach` per viewer already waiting on that session, so open tabs recover after a reconnect with no action from the user.
- `FromWorker` routes by type: `SessionOutput` → `hub.Broadcast(EncodeOutput)`; `SessionSnapshot` → `hub.SendTo(viewer_id, EncodeSnapshot)`; `SessionStatus` → `hub.Broadcast(EncodeStatus)`, plus `svc.RecordExit` when the state is `STATE_EXITED`.
- `WorkerGone` broadcasts `EncodeOffline()` to every live session of that worker, using `svc.List`.

`stream.go` serves `GET /api/v1/sessions/{id}/stream`:

1. `svc.WorkerOf(id)`; an unknown id is `404` before any upgrade.
2. Upgrade, read the first client frame, which must be a resize carrying the initial size, and `hub.Add` with it.
3. `reg.Send(workerID, SessionAttach{session_id, viewer_id, cols, rows})`. On `ErrWorkerOffline`, send the viewer `EncodeOffline()` and keep it registered: `Assigned` re-attaches it when the worker returns.
4. Loop reading client frames. Input → `reg.Send(SessionInput)` and `svc.RecordInput` with the byte count only; if the worker is offline, drop the input and send `EncodeOffline()` again so the tab can say so. Resize → `hub.SetSize` and `reg.Send(SessionResize)`.

`routes.go` serves `GET /api/v1/workers/{id}/sessions` as JSON, newest first: `[{"id","tmux_name","agent_type","status","started_at","ended_at"}]`. Create `routes_test.go` asserting the shape against the memory store, and that an unknown worker returns an empty list, not an error.

- [x] **Step 6: Register the routes and the bridge**

In `api.go`, add them beside the existing routes:

```go
	mux.HandleFunc("GET /api/v1/sessions/{id}/stream", d.Terminals.ServeStream)
	mux.HandleFunc("GET /api/v1/workers/{id}/sessions", d.Terminals.ListForWorker)
```

Add `Terminals` to `api.Deps`. In `app.go`, construct `terminals.New`, `terminals.NewHub` and `terminals.NewBridge` with the registry from Task 9, and pass the bridge to `gateway.New` in place of the nil handler, which turns on the `terminal_sessions` feature. Leave the `projects`, `objectives`, `executions` and `approvals` stubs untouched.

- [x] **Step 7: Declare the discovery route in OpenAPI**

REST shapes are owned by `protocol/openapi/` (see `docs/architecture/naming.md`). Add `GET /api/v1/workers/{id}/sessions` and a `TerminalSession` schema matching `routes.go`, with `status` as an enum. Run `task generate` so `schema.gen.ts` and the TypeScript API client gain `listWorkerSessions`, and commit the generated output.

- [x] **Step 8: Run the Go and web suites**

Run: `task test:go && task test:web`
Expected: PASS.

- [x] **Step 9: Commit**

```bash
git add go/internal/controlplane/terminals go/internal/controlplane/api go/internal/controlplane/app protocol/openapi packages/ts/api-client
git commit -m "Stream a terminal session to the browser and list a worker's sessions"
```

---

**Done (PR for `phase1/task10-browser-endpoint`). What differs from the steps above:**

- The stream and discovery handlers hang off `terminals.Endpoints` (`NewEndpoints(svc, hub, bridge, originPatterns, log)`), so `api.Deps.Terminals` is that type. The bridge has `Join`, `Input` and `Resize` for the stream to call.
- The bridge tracks which worker holds each session on its current connection, pending from `Announce` until `Assigned`. Output, snapshots, status, input and resize pass only for the holder. A tab that opens between announce and `Assigned` waits for `Assigned` instead of seeing a false "offline". Input is recorded only for a held session, which is what makes `RecordInput`'s missing liveness check safe.
- The hub's per-viewer limit is 32 MiB of queued bytes, not 256 frames: a D-013 snapshot of 50,000 lines arrives as a burst of several MiB and must queue, not drop the tab.
- `DecodeClient` also rejects a resize with a zero dimension. Input over 32 KiB is split into several `SessionInput`s.
- A stream to an ended session sends one `STATE_EXITED` status frame and stays open.
- Discovery returns `{"sessions": [...]}`, like `listWorkers`, and `status` is `running` or `exited`, derived from `ended_at`.
- R1: `RO_WEB_ORIGINS` lists the origins allowed past the WebSocket origin check (default `localhost:$RO_WEB_PORT,127.0.0.1:$RO_WEB_PORT` in development, none otherwise). `TestStreamThroughTheWebProxy` showed that the Next.js rewrite carries the upgrade under `next dev` and `next start`.
- Golden frames in `tests/contract/fixtures/terminal/v1/`, which Task 11's codec test should read.

## Task 11: The browser terminal

**Files:**
- Create: `apps/web/lib/terminal-wire.ts`, `apps/web/app/session-terminal.tsx`
- Test: `apps/web/lib/terminal-wire.test.ts`
- Modify: `apps/web/package.json`, `apps/web/app/page.tsx`

**Interfaces:**
- Consumes: the frame format from Task 10, and the generated `listWorkerSessions` client call from Task 10 Step 7.
- Produces: `encodeInput(data: Uint8Array): Uint8Array`, `encodeResize(cols: number, rows: number): Uint8Array`, `decodeServer(frame: Uint8Array): ServerMsg`, where `ServerMsg` is `{kind: "output"; seq: bigint; data: Uint8Array} | {kind: "snapshot"; data: Uint8Array; final: boolean} | {kind: "status"; status: SessionStatus} | {kind: "offline"}`.

- [x] **Step 1: Write the failing test**

Create `apps/web/lib/terminal-wire.test.ts`:

```ts
import { describe, expect, it } from "vitest";
import { decodeServer, encodeResize } from "./terminal-wire";

describe("terminal wire", () => {
  it("encodes a resize as tag plus two big-endian uint16s", () => {
    expect(Array.from(encodeResize(132, 43))).toEqual([0x02, 0x00, 0x84, 0x00, 0x2b]);
  });

  it("decodes an output frame and its sequence number", () => {
    const frame = new Uint8Array([0x01, 0, 0, 0, 0, 0, 0, 0, 7, 104, 105]);
    const msg = decodeServer(frame);
    expect(msg.kind).toBe("output");
    if (msg.kind !== "output") throw new Error("unreachable");
    expect(msg.seq).toBe(7n);
    expect(Array.from(msg.data)).toEqual([104, 105]);
  });

  it("marks the final snapshot frame", () => {
    expect(decodeServer(new Uint8Array([0x03, 122]))).toMatchObject({
      kind: "snapshot",
      final: true,
    });
  });

  it("decodes the worker-offline frame", () => {
    expect(decodeServer(new Uint8Array([0x05]))).toEqual({ kind: "offline" });
  });

  it("rejects an unknown tag", () => {
    expect(() => decodeServer(new Uint8Array([0x7f]))).toThrow();
  });
});
```

- [x] **Step 2: Run it and confirm it fails**

Run: `pnpm --filter web test`
Expected: FAIL, cannot resolve `./terminal-wire`.

- [x] **Step 3: Implement the wire module**

Create `apps/web/lib/terminal-wire.ts` mirroring `wire.go` exactly, using `DataView` for the big-endian reads and `BigInt` for the 64-bit sequence number.

- [x] **Step 4: Run it and confirm it passes**

Run: `pnpm --filter web test`
Expected: PASS.

- [x] **Step 5: Add the terminal dependencies**

Run: `pnpm --filter web add @xterm/xterm @xterm/addon-fit`

- [x] **Step 6: Build the terminal component**

Create `apps/web/app/session-terminal.tsx`, a client component that:
- finds the session to show: lists workers with the existing API client, calls `listWorkerSessions` for each, and picks the newest live session; with none, it shows "No terminal session yet. Start ro-worker with RO_WORKSPACE_DIR set." instead of an empty terminal;
- creates a `Terminal` and `FitAddon` in an effect and disposes both on unmount;
- opens `ws(s)://<host>/api/v1/sessions/<id>/stream` with `binaryType = "arraybuffer"`, and sends `encodeResize` as its first frame, carrying the fitted size;
- buffers snapshot chunks and, on the frame with `final`, calls `term.reset()` then `term.write` once, so a re-attach after a reconnect redraws cleanly;
- on an `offline` frame, shows "Worker offline. Reconnecting…" above the terminal and keeps the socket open; the next snapshot clears the notice;
- if the socket itself closes, reopens it with capped backoff, using the same session id;
- writes output frames straight through, and when `seq` is not the previous `seq + 1`, writes `\r\n[output truncated — resyncing]\r\n` and reopens the socket;
- sends `encodeInput` on `term.onData`;
- calls `fit()` on mount and from a `ResizeObserver`, debounced at 150 ms, then sends `encodeResize(term.cols, term.rows)`.

- [x] **Step 7: Show it on the page**

In `apps/web/app/page.tsx`, render `SessionTerminal` beneath the existing status panel and widen the `max-w-md` container, which is sized for the status card and will crush a terminal.

- [x] **Step 8: Run lint, types and tests**

Run: `task lint:web && task test:web`
Expected: PASS.

- [x] **Step 9: Commit**

```bash
git add apps/web
git commit -m "Render the agent terminal in the dashboard"
```

---

## Task 12: The activity indicator

**Files:**
- Modify: `apps/web/lib/status.ts`, `apps/web/app/session-terminal.tsx`, `README.md`
- Test: `apps/web/lib/status.test.ts`

**Interfaces:**
- Consumes: the `0x04` status frame from Task 10, carrying `{state, lastOutputUnixMs}`.
- Produces: `activity(state: string, lastOutputUnixMs: number, now: number): "working" | "idle" | "stopped"`.

- [x] **Step 1: Write the failing test**

Append to `apps/web/lib/status.test.ts`:

```ts
describe("activity", () => {
  const now = 1_700_000_000_000;

  it("is working while bytes are recent", () => {
    expect(activity("STATE_RUNNING", now - 500, now)).toBe("working");
  });

  it("is idle after 10s", () => {
    expect(activity("STATE_RUNNING", now - 11_000, now)).toBe("idle");
  });

  it("is stopped once the agent exits, however recent the output", () => {
    expect(activity("STATE_EXITED", now - 10, now)).toBe("stopped");
  });
});
```

- [x] **Step 2: Run it and confirm it fails**

Run: `pnpm --filter web test`
Expected: FAIL, `activity` is not exported.

- [x] **Step 3: Implement**

In `apps/web/lib/status.ts` (the threshold was 2 s; §6.2 of the dashboard
spec, `docs/superpowers/specs/2026-10-18-dashboard-and-worker-workspace-design.md`,
raised it to 10 s):

```ts
export const ACTIVITY_TIMEOUT_MS = 10_000;

/** Activity derived from byte timing alone — no agent output is parsed. */
export function activity(
  state: string,
  lastOutputUnixMs: number,
  now: number,
): "working" | "idle" | "stopped" {
  if (state === "STATE_EXITED") return "stopped";
  return now - lastOutputUnixMs < ACTIVITY_TIMEOUT_MS ? "working" : "idle";
}
```

- [x] **Step 4: Run it and confirm it passes**

Run: `pnpm --filter web test`
Expected: PASS.

- [x] **Step 5: Show it**

In `session-terminal.tsx`, hold the latest status frame in state and render a line above the terminal: a filled dot and `working`, a hollow dot and `idle`, a cross and `stopped`. Re-evaluate on a one-second interval so `idle` appears without a new frame arriving.

- [x] **Step 6: Document attaching by hand**

Add to `README.md`, in the operations section:

```markdown
### Attaching to the session by hand

The agent runs in an ordinary tmux session, so you can watch it over SSH:

    tmux attach -d -t ro-main

Use `-d`. tmux sizes a window to its smallest attached client, so attaching an
80-column SSH window without it will shrink what the browser shows.
```

- [x] **Step 7: Run the full suite**

Run: `task lint:web && task test:web && task test:go && task test:python`
Expected: all PASS.

- [x] **Step 8: Commit**

```bash
git add apps/web README.md
git commit -m "Show whether the agent is working, idle or stopped"
```

---

## Task 13: End to end, including a reconnect

Each task above is tested alone. This one proves they connect, which is the failure the 2026-10-10 revision exists to prevent.

**Files:**
- Create: `go/internal/e2e/terminal_test.go`

**Interfaces:**
- Consumes: everything above. The test builds the real control plane in process (`app` wiring with the memory store) and a real `connection.Run` whose session runtime uses a fake PTY: an `io.Pipe` pair standing in for the PTY master, with a `Capture` that returns fixed scrollback.

- [x] **Step 1: Write the test**

```go
func TestKeystrokeAndOutputCrossTheWholePath(t *testing.T) {
	cp := startControlPlane(t)               // httptest server, memory store
	pty := startWorker(t, cp.URL, "ro-main") // real connection, fake PTY

	sess := waitForSession(t, cp.URL, pty.WorkerID()) // GET /workers/{id}/sessions
	tab := openStream(t, cp.URL, sess.ID, 100, 30)    // first frame: resize

	if got := tab.ReadSnapshot(t); string(got) != "scrollback" {
		t.Fatalf("snapshot = %q, want the fake capture", got)
	}

	tab.Type(t, "ls\r")
	if got := pty.ReadInput(t); got != "ls\r" {
		t.Fatalf("pty got %q, want the keystroke unchanged", got)
	}

	pty.Print(t, "file.txt\r\n")
	if out := tab.ReadOutput(t); string(out.Data) != "file.txt\r\n" {
		t.Fatalf("tab got %q", out.Data)
	}
}

func TestReconnectKeepsTheSessionAndReattaches(t *testing.T) {
	cp := startControlPlane(t)
	pty := startWorker(t, cp.URL, "ro-main")
	sess := waitForSession(t, cp.URL, pty.WorkerID())
	tab := openStream(t, cp.URL, sess.ID, 100, 30)
	tab.ReadSnapshot(t)

	pty.DropConnection(t) // the worker's websocket closes; the PTY keeps running
	if f := tab.ReadFrame(t); f[0] != 0x05 {
		t.Fatalf("frame = %#x, want the worker-offline frame", f[0])
	}

	// The worker reconnects by itself and re-announces.
	if got := tab.ReadSnapshot(t); string(got) != "scrollback" {
		t.Fatalf("no re-attach after reconnect; got %q", got)
	}
	if again := waitForSession(t, cp.URL, pty.WorkerID()); again.ID != sess.ID {
		t.Fatalf("session id changed across a reconnect: %q then %q", sess.ID, again.ID)
	}
	if pty.Starts() != 1 {
		t.Fatalf("the PTY was started %d times, want once", pty.Starts())
	}
}
```

Write the helpers in the same file. `DropConnection` closes the worker's websocket from the control-plane side, the way a network failure would. Use short reconnect backoff in the test config.

*As built (14 Oct):* the tests live in `go/internal/e2e/terminal_test.go`, written after auth, so they sign in and join the worker first; the helpers are shared with auth Task 12 in `harness_test.go`. The drop is a TCP proxy between worker and control plane that the test cuts (`tcpProxy.Cut`), which is closer to a network failure than closing from the control plane. A third test covers a tab opened while the worker is away.

- [x] **Step 2: Run it**

Run: `go -C go test -race ./internal/e2e/ -v`
Expected: PASS. A failure here means two tasks disagree; fix the task that broke its stated interface, not the test.

- [x] **Step 3: Commit**

```bash
git add go/internal/e2e
git commit -m "Test a terminal session end to end across a reconnect"
```

---

## Manual verification

Automated tests do not prove a terminal feels right. After Task 13, on the VPS:

1. `tmux -V` reports 3.x, and `RO_WORKSPACE_DIR` points at a real repository.
2. Start PostgreSQL, the control plane, the worker, and the dashboard.
3. Open the dashboard over Tailscale. Scrollback appears immediately.
4. Type `help` and press Enter. It reaches Claude; the reply streams back in colour.
5. Press Ctrl-C. The agent interrupts.
6. Resize the browser window. Run something and confirm output wraps at the new width, not at 80.
7. Run something that prints a lot (`find / -type f` is enough). The page stays responsive and either keeps up or shows the resync notice — and the agent never freezes.
8. Kill `ro-worker`. The tmux session keeps running; restart the worker and the session reappears with full history.
9. `ssh` in and run `tmux attach -d -t ro-main`. The same live session is there.
10. With the tab open, restart the control plane. The tab shows the reconnecting notice, then the screen comes back with the same session.
11. Stop the worker, set `RO_AGENT` to a different adapter, start it again. The worker logs an agent-mismatch refusal naming both agents, and does not stream.

---

## Self-review

**Spec coverage.** §3.1 → Tasks 4, 7. §3.2 (`-A`) → Task 4 Step 7. §3.3 (capture-pane) → Tasks 4, 7. §3.4 (no parsing) → held throughout; Task 12 derives activity from timing only. §3.5 (WebSocket) → Task 10. §4.1 → Task 4. §4.2 → Task 5. §4.3 (worker writer, router, hooks) → Task 6. §4.4 (gateway registry, writer, router, features) → Task 9. §4.5 (terminals package) → Tasks 8, 10. §4.6 → Task 11. §4.7 (config) → Task 7 Steps 5–7. §4.8 (runtime lifetime) → Task 7. §5 (protocol, features, field numbers, framing, `viewer_id`) → Tasks 3, 6, 7, 9, 10. §6.1 → Task 2. §6.2 (no commands table) → honoured; no task adds one. §6.3 (events) → Tasks 2, 8. §6.4 (the gate) → Task 1. §7.0 (handshake) → Tasks 6, 7, 8, 9; proven in Task 13. §7.1–7.5 → Tasks 7, 10, 11, 12. §8.1–8.3 → Tasks 7, 9, 10; proven in Task 13 and manual verification 8 and 10. §8.4 → Task 7 pty EOF and the Task 10 bridge calling `RecordExit`. §8.5 → Task 7 Step 1. §8.6 → Task 12 Step 6 and manual verification 9. §8.7 → Task 4 `Available()`, called from Task 7 `Start`. §8.8 → Task 10 bridge and stream; Task 13. §8.9 → Task 8 `TestAnnounceRefusesADifferentAgent`; manual verification 11. §8.10 → Task 6 and Task 9 unknown-body tests, Task 7 `TestAnnouncesOnlyWhenTheFeatureIsListed`. §9 → no new listeners; nothing binds beyond what already exists. §10 → every task is test-first; CI tmux in Task 4 Step 9; end to end in Task 13.

**Placeholders.** None. Every code step carries real code or an exact, named change.

**Type consistency.** `send func(*workerv1.WorkerMessage) bool` and `connection.Hooks` are identical in Tasks 6 and 7. `EnsureTerminalSession(ctx, TerminalSessionRecord) (TerminalSessionRecord, bool, error)` is identical in Tasks 2 and 8. `gateway.SessionHandler` is defined in Task 9 and implemented by `terminals.Bridge` in Task 10. `workerws.FeatureTerminalSessions` is defined once (Task 3) and used by Tasks 7 and 9. Frame tags `0x01`–`0x05` and the five-byte resize frame match between Task 10 (`wire.go`) and Task 11 (`terminal-wire.ts`), and both test suites assert the same bytes `[0x02, 0x00, 0x84, 0x00, 0x2b]`. `SnapshotLines` and `HistoryLimit` are spelled identically in `session.Config`, and map to `RO_SNAPSHOT_LINES` and `RO_TMUX_HISTORY_LIMIT`. `agents.Names()` is defined in Task 5 and consumed in Task 7 Step 6.
