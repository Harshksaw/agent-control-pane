# Remote Claude Session (Phase 1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let one person, from a browser, watch and type into a single Claude Code session running inside tmux on their own VPS.

**Architecture:** The browser holds a WebSocket to the Go control plane. The control plane holds the existing worker WebSocket to `ro-worker` on the same VPS. `ro-worker` owns a PTY whose child process is `tmux new-session -A`, with Claude Code inside it. Raw bytes flow end to end; nothing in the middle parses agent output. Scrollback comes from `tmux capture-pane`, so no terminal output is stored anywhere.

**Tech Stack:** Go 1.26, `github.com/creack/pty`, `github.com/coder/websocket`, protobuf via `buf`, PostgreSQL via `pgx` + goose, Next.js / React / TypeScript, `@xterm/xterm` + `@xterm/addon-fit`, tmux 3.x.

**Source spec:** `docs/superpowers/specs/2026-09-30-remote-claude-session-design.md` (commit `50792f1`).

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
| `go/internal/controlplane/sessions/sessions.go` | `terminal_sessions` lifecycle + events |
| `go/internal/controlplane/realtime/hub.go` | Viewer registry and fan-out |
| `go/internal/controlplane/realtime/wire.go` | Browser frame encoding/decoding |
| `go/internal/controlplane/realtime/handler.go` | Browser WebSocket endpoint |
| `apps/web/lib/terminal-wire.ts` | Browser-side frame encode/decode (mirrors `wire.go`) |
| `apps/web/app/session-terminal.tsx` | xterm.js component |

**Modify:** `go/internal/platform/ids/ids.go`, `go/internal/controlplane/store/store.go`, `store/memory/memory.go`, `store/postgres/postgres.go`, `store/storetest/storetest.go`, `go/internal/controlplane/events/events.go`, `go/internal/controlplane/api/api.go`, `go/internal/controlplane/app/app.go`, `go/internal/worker/connection/connection.go`, `go/internal/worker/daemon/daemon.go`, `protocol/proto/orchestrator/worker/v1/worker.proto`, `apps/web/app/page.tsx`, `.env.example`, `.github/workflows/ci.yml`.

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

- [ ] **Step 1: Write the failing test**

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

- [ ] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/platform/ids/ -run TestTerminalSessionPrefix -v`
Expected: compile error, `undefined: ids.TerminalSession`.

- [ ] **Step 3: Add the prefix**

In `go/internal/platform/ids/ids.go`, add to the `Prefix` const block, keeping the existing grouping:

```go
	TerminalSession Prefix = "tsess"
```

- [ ] **Step 4: Run it and confirm it passes**

Run: `go -C go test ./internal/platform/ids/ -v`
Expected: PASS.

- [ ] **Step 5: Write the state model document**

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

- [ ] **Step 6: Commit**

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
  - `store.TerminalSessionRecord{ID, WorkerID, TmuxName, WorkspaceDir, Status string; StartedAt time.Time; EndedAt *time.Time}`
  - `Tx.EnsureTerminalSession(ctx context.Context, cs store.TerminalSessionRecord) (store.TerminalSessionRecord, bool, error)` — returns the existing live row for `(WorkerID, TmuxName)` with `created=false`, or inserts `cs` and returns `created=true`.
  - `Tx.EndTerminalSession(ctx context.Context, id string, at time.Time) error`
  - `Store.GetTerminalSession(ctx context.Context, id string) (store.TerminalSessionRecord, error)`
  - `events.SubjectTerminalSession SubjectKind = "terminal_session"`, `events.TerminalSessionStarted`, `events.TerminalSessionExited`, `events.TerminalSessionInputSent`

- [ ] **Step 1: Write the failing contract test**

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
		WorkspaceDir: "/srv/project", Status: "running", StartedAt: at,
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
		return nil
	}); err != nil {
		t.Fatalf("ensure again: %v", err)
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

- [ ] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/controlplane/store/... -run TestContract -v`
Expected: compile error, `EnsureTerminalSession` undefined on `store.Tx`.

- [ ] **Step 3: Extend the store interface**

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

- [ ] **Step 4: Write the migration**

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

- [ ] **Step 5: Implement in the PostgreSQL store**

In `store/postgres/postgres.go`, following the file's existing query style. `EnsureTerminalSession` takes a transaction-scoped advisory lock keyed on the pair so concurrent ensures serialise, then selects the live row, then inserts if absent:

```go
func (t *tx) EnsureTerminalSession(ctx context.Context, cs store.TerminalSessionRecord) (store.TerminalSessionRecord, bool, error) {
	if _, err := t.c.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended($1, 0), hashtextextended($2, 0))`,
		cs.WorkerID, cs.TmuxName); err != nil {
		return store.TerminalSessionRecord{}, false, err
	}

	got, err := scanTerminalSession(t.c.QueryRow(ctx,
		`SELECT id, worker_id, tmux_name, workspace_dir, status, started_at, ended_at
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
		   (id, worker_id, tmux_name, workspace_dir, status, started_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		cs.ID, cs.WorkerID, cs.TmuxName, cs.WorkspaceDir, cs.Status, cs.StartedAt,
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

Add `GetTerminalSession` on the store type and a `scanTerminalSession` helper that maps a nullable `ended_at` to `*time.Time`.

- [ ] **Step 6: Implement in the memory store**

In `store/memory/memory.go`, mirror the semantics exactly: a map keyed by id, a lookup over values for a live `(workerID, tmuxName)`, and the same `ErrNotFound` behaviour on ending an already-ended session. The existing mutex covers serialisation.

- [ ] **Step 7: Add the event types**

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

- [ ] **Step 8: Run both store suites**

Run: `go -C go test -race ./internal/controlplane/store/...`
Expected: memory PASS. PostgreSQL PASS when `RO_TEST_DATABASE_URL` is set, SKIP otherwise. To run it locally, start Docker and `docker compose up -d postgres`, then re-run.

- [ ] **Step 9: Commit**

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
- Produces Go types in `workerv1`: `SessionOutput`, `SessionSnapshot`, `SessionStatus`, `SessionStatus_State` (`STATE_UNSPECIFIED|STARTING|RUNNING|EXITED`), `SessionAttach`, `SessionInput`, `SessionResize`, plus oneof wrappers `WorkerMessage_SessionOutput`, `WorkerMessage_SessionSnapshot`, `WorkerMessage_SessionStatus`, `ControlPlaneMessage_SessionAttach`, `ControlPlaneMessage_SessionInput`, `ControlPlaneMessage_SessionResize`.

- [ ] **Step 1: Extend the proto**

In `protocol/proto/orchestrator/worker/v1/worker.proto`, add to the existing oneofs **without touching existing field numbers**:

```proto
message WorkerMessage {
  oneof body {
    WorkerHello hello = 1;
    WorkerHeartbeat heartbeat = 2;
    SessionOutput session_output = 3;
    SessionSnapshot session_snapshot = 4;
    SessionStatus session_status = 5;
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
  }
}
```

Then append the message definitions:

```proto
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

- [ ] **Step 2: Lint and check for breaking changes**

Run: `task proto:lint` then `task proto:breaking`
Expected: both pass. A breaking-change failure means a field number was reused — fix the proto, do not override the check.

- [ ] **Step 3: Regenerate**

Run: `task generate`
Expected: new types appear under `go/gen/`, `packages/ts/protocol/src/gen/`, and the Python package. Commit generated output; CI fails if it drifts.

- [ ] **Step 4: Add a cross-language fixture**

Follow the existing pattern in `tests/contract/fixtures`: add a fixture holding a serialised `WorkerMessage` carrying a `SessionOutput` with `session_id` `tsess_00000000000000000000000000`, `seq` 1, and `data` of the bytes `hi`. Extend the Go, TypeScript and Python contract tests that already read the fixtures directory so each decodes it and asserts those three values.

- [ ] **Step 5: Run every contract test**

Run: `task test:go && task test:web && task test:python`
Expected: all PASS.

- [ ] **Step 6: Commit**

```bash
git add protocol go/gen packages/ts/protocol python/packages/ro_protocol tests/contract
git commit -m "Add session output, input and status to worker protocol v1"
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

- [ ] **Step 1: Write the failing PTY tests**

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

- [ ] **Step 2: Run them and confirm they fail**

Run: `go -C go test ./internal/worker/pty/ -v`
Expected: compile error, package `pty` has no `Start`.

- [ ] **Step 3: Add the dependency and implement the PTY**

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

- [ ] **Step 4: Run the PTY tests and confirm they pass**

Run: `go -C go test -race ./internal/worker/pty/ -v`
Expected: PASS.

- [ ] **Step 5: Write the failing tmux tests**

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

- [ ] **Step 6: Run them and confirm they fail**

Run: `go -C go test ./internal/worker/pty/ -run Tmux -v`
Expected: compile error, `pty.Tmux` undefined.

- [ ] **Step 7: Implement the tmux helper**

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

- [ ] **Step 8: Run the tmux tests and confirm they pass**

Run: `go -C go test -race ./internal/worker/pty/ -v`
Expected: PASS. If tmux is absent they skip with a clear reason rather than failing.

- [ ] **Step 9: Install tmux in CI**

In `.github/workflows/ci.yml`, in the `go` job, before `task test:go`:

```yaml
      - name: Install tmux
        # The pty package tests tmux behaviour against a private socket, so a
        # real tmux must be present or those tests silently skip.
        run: sudo apt-get update && sudo apt-get install -y tmux
```

- [ ] **Step 10: Commit**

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

- [ ] **Step 1: Write the failing test**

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

- [ ] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/worker/agents/ -v`
Expected: compile error, `agents.Get` undefined.

- [ ] **Step 3: Implement**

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

- [ ] **Step 4: Run it and confirm it passes**

Run: `go -C go test -race ./internal/worker/agents/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add go/internal/worker/agents
git commit -m "Add the agent adapter interface and a Claude Code adapter"
```

---

## Task 6: One writer on the worker connection

`connection.go` runs an errgroup with a heartbeat writer and a reader. `coder/websocket` permits one concurrent writer, so output cannot become a second writing goroutine. Route every outbound message through one channel drained by one goroutine. This task changes no behaviour; the existing tests must still pass.

**Files:**
- Modify: `go/internal/worker/connection/connection.go`
- Test: `go/internal/worker/connection/connection_test.go` (new)

**Interfaces:**
- Consumes: nothing.
- Produces: inside `connection`, an outbound `chan *workerv1.WorkerMessage` of capacity 256 and a `send(msg *workerv1.WorkerMessage) bool` closure, passed to the session runtime in Task 7. `false` means the queue was full and the message was dropped.

- [ ] **Step 1: Write the failing test**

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

Implement `newTestControlPlane` and `startWorker` as helpers in the same file, using `workerws.Read` and `workerws.Write` so the test speaks the real binding. `startWorker` returns the connection's `send` closure and a stop function.

- [ ] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/worker/connection/ -v`
Expected: fails to compile — there is no way to enqueue an outbound message today.

- [ ] **Step 3: Refactor to a single writer**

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

The heartbeat goroutine now calls `send(...)` instead of `workerws.Write`.

- [ ] **Step 4: Run every worker and transport test**

Run: `go -C go test -race ./internal/worker/... ./internal/transport/...`
Expected: PASS, including the pre-existing heartbeat and workerws tests, which must be unchanged.

- [ ] **Step 5: Commit**

```bash
git add go/internal/worker/connection
git commit -m "Serialise worker frames through a single writer"
```

---

## Task 7: The worker session runtime

The glue: start the PTY, chunk output, number it, drop under backpressure, answer attach with a snapshot, apply input and resize, and report status.

**Files:**
- Create: `go/internal/worker/session/session.go`
- Test: `go/internal/worker/session/session_test.go`
- Modify: `go/internal/worker/daemon/daemon.go`, `go/internal/worker/connection/connection.go`, `go/internal/platform/config/config.go`, `.env.example`

**Interfaces:**
- Consumes: `pty.Start`, `pty.Tmux`, `agents.Get`, and `send func(*workerv1.WorkerMessage) bool` from Task 6.
- Produces:
  - `session.Config{Agent, TmuxSession, WorkspaceDir string; SnapshotLines int; Cols, Rows uint16}`
  - `session.New(cfg Config, send func(*workerv1.WorkerMessage) bool, log *slog.Logger) (*session.Runtime, error)`
  - `(*Runtime).Start(ctx context.Context) error`, `.OnAttach(ctx context.Context, a *workerv1.SessionAttach)`, `.OnInput(m *workerv1.SessionInput)`, `.OnResize(m *workerv1.SessionResize)`, `.Close() error`
  - Test seams in the same package: `NewForTest(t *testing.T, send func(*workerv1.WorkerMessage) bool) *Runtime`, `(*Runtime).PumpOnce(b []byte)`, `(*Runtime).EmitSnapshot(viewerID string, data []byte)`

- [ ] **Step 1: Write the failing tests**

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

- [ ] **Step 2: Run them and confirm they fail**

Run: `go -C go test ./internal/worker/session/ -v`
Expected: compile error, package `session` does not exist.

- [ ] **Step 3: Implement the runtime**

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
			msg := &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{
				SessionOutput: &workerv1.SessionOutput{
					SessionId: r.sessionID, Seq: seq, Data: chunk,
				}}}
			if !r.send(msg) {
				r.dropped.Add(1) // seq already advanced; the gap is the signal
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

- [ ] **Step 4: Run them and confirm they pass**

Run: `go -C go test -race ./internal/worker/session/ -v`
Expected: PASS.

- [ ] **Step 5: Add an Int config helper**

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

- [ ] **Step 6: Wire it into the daemon and connection**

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
	cfg.SnapshotLines = e.Int("RO_SNAPSHOT_LINES", 2000)
```

In `connection.go`, construct the runtime once the welcome arrives, and dispatch the three new control-plane bodies to `OnAttach`, `OnInput` and `OnResize` in the existing read loop.

- [ ] **Step 7: Document the settings**

Add to `.env.example`, in the worker section, matching its neighbours' comment style:

```bash
# Agent adapter the worker runs. Must be one the worker binary knows.
RO_AGENT=claude-code
# tmux session the agent runs inside. It survives worker restarts.
RO_TMUX_SESSION=ro-main
# Directory the agent runs in. Required: there is no safe default.
RO_WORKSPACE_DIR=
# Lines of tmux scrollback replayed to a viewer on attach.
RO_SNAPSHOT_LINES=2000
```

- [ ] **Step 8: Run the whole Go suite**

Run: `task test:go`
Expected: PASS.

- [ ] **Step 9: Commit**

```bash
git add go/internal/worker go/internal/platform/config .env.example
git commit -m "Run an agent in tmux and stream its terminal from the worker"
```

---

## Task 8: Control-plane session records

**Files:**
- Create: `go/internal/controlplane/sessions/sessions.go`
- Test: `go/internal/controlplane/sessions/sessions_test.go`

**Interfaces:**
- Consumes: `store.Store`, `store.TerminalSessionRecord`, `events.*` (Task 2).
- Produces:
  - `sessions.New(st store.Store, clk clock.Clock, log *slog.Logger) *sessions.Service`
  - `(*Service).Ensure(ctx context.Context, workerID, tmuxName, workspaceDir string) (store.TerminalSessionRecord, error)`
  - `(*Service).RecordExit(ctx context.Context, sessionID string) error`
  - `(*Service).RecordInput(ctx context.Context, sessionID string, n int) error`

- [ ] **Step 1: Write the failing test**

Create `go/internal/controlplane/sessions/sessions_test.go`, against the memory store:

```go
func TestEnsureIsIdempotentAndWritesOneEvent(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := sessions.New(st, fixedClock, slog.New(slog.DiscardHandler))

	a, err := svc.Ensure(ctx, "worker_x", "ro-main", "/srv/project")
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	b, err := svc.Ensure(ctx, "worker_x", "ro-main", "/srv/project")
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
	svc := sessions.New(st, fixedClock, slog.New(slog.DiscardHandler))
	cs, _ := svc.Ensure(ctx, "worker_x", "ro-main", "/srv/project")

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
	svc := sessions.New(st, fixedClock, slog.New(slog.DiscardHandler))
	cs, _ := svc.Ensure(ctx, "worker_x", "ro-main", "/srv/project")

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
```

- [ ] **Step 2: Run it and confirm it fails**

Run: `go -C go test ./internal/controlplane/sessions/ -v`
Expected: compile error, package does not exist.

- [ ] **Step 3: Implement**

Create `sessions.go`. `Ensure` mints a candidate id with `ids.New(ids.TerminalSession)` and runs one transaction calling `EnsureTerminalSession`; only when `created` is true does it append `terminal_session.started`, so the state change and its ledger entry commit together, as `store`'s doc comment requires. `RecordExit` calls `EndTerminalSession` and appends `terminal_session.exited` in the same transaction. `RecordInput` appends `terminal_session.input_sent` with payload `map[string]any{"bytes": n}` and nothing else.

- [ ] **Step 4: Run it and confirm it passes**

Run: `go -C go test -race ./internal/controlplane/sessions/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add go/internal/controlplane/sessions
git commit -m "Track terminal sessions in the control plane"
```

---

## Task 9: The browser endpoint

**Files:**
- Create: `go/internal/controlplane/realtime/wire.go`, `hub.go`, `handler.go`
- Delete: `go/internal/controlplane/realtime/doc.go`
- Test: `go/internal/controlplane/realtime/wire_test.go`, `hub_test.go`
- Modify: `go/internal/controlplane/api/api.go`, `go/internal/controlplane/app/app.go`

**Interfaces:**
- Consumes: `sessions.Service`, and the worker gateway's ability to send a `ControlPlaneMessage` to the connected worker.
- Produces:
  - Frame tags, to browser: `0x01` output (8-byte big-endian seq, then bytes), `0x02` snapshot chunk, `0x03` snapshot final chunk, `0x04` status JSON. From browser: `0x01` input (raw bytes), `0x02` resize (two big-endian `uint16`s, five bytes total).
  - `realtime.EncodeOutput(seq uint64, data []byte) []byte`, `realtime.EncodeSnapshot(data []byte, final bool) []byte`, `realtime.EncodeStatus(j []byte) []byte`, `realtime.DecodeClient(frame []byte) (realtime.ClientMsg, error)`
  - `realtime.ClientMsg{Kind realtime.ClientKind; Data []byte; Cols, Rows uint16}` with `realtime.ClientInput` and `realtime.ClientResize`
  - `realtime.NewHub() *Hub`, `(*Hub).Add(sessionID string, c *websocket.Conn) (viewerID string, remove func())`, `(*Hub).Broadcast(sessionID string, frame []byte)`, `(*Hub).SendTo(viewerID string, frame []byte)`

Binary tagged frames are used rather than JSON so terminal bytes need no encoding.

- [ ] **Step 1: Write the failing wire tests**

Create `go/internal/controlplane/realtime/wire_test.go`:

```go
func TestEncodeOutputRoundTrip(t *testing.T) {
	frame := realtime.EncodeOutput(1<<40, []byte("hello"))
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
	if got := realtime.EncodeSnapshot([]byte("z"), false)[0]; got != 0x02 {
		t.Fatalf("non-final tag = %#x, want 0x02", got)
	}
	if got := realtime.EncodeSnapshot([]byte("z"), true)[0]; got != 0x03 {
		t.Fatalf("final tag = %#x, want 0x03", got)
	}
}

func TestDecodeClientResize(t *testing.T) {
	frame := []byte{0x02, 0x00, 0x84, 0x00, 0x2b} // 132 x 43
	m, err := realtime.DecodeClient(frame)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if m.Kind != realtime.ClientResize || m.Cols != 132 || m.Rows != 43 {
		t.Fatalf("got %+v, want resize 132x43", m)
	}
}

func TestDecodeClientInput(t *testing.T) {
	m, err := realtime.DecodeClient([]byte{0x01, 'h', 'i'})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if m.Kind != realtime.ClientInput || string(m.Data) != "hi" {
		t.Fatalf("got %+v, want input hi", m)
	}
}

func TestDecodeClientRejectsShortAndUnknownFrames(t *testing.T) {
	for _, bad := range [][]byte{{}, {0x02, 0x00}, {0x7f, 0x01}} {
		if _, err := realtime.DecodeClient(bad); err == nil {
			t.Fatalf("want an error for %v", bad)
		}
	}
}
```

- [ ] **Step 2: Run them and confirm they fail**

Run: `go -C go test ./internal/controlplane/realtime/ -v`
Expected: compile error, the functions do not exist.

- [ ] **Step 3: Implement the wire format**

Delete `doc.go`. Create `wire.go` with the tag constants, the three encoders, and `DecodeClient`, which returns an error for an empty frame, an unknown tag, or a resize frame that is not exactly five bytes.

- [ ] **Step 4: Write the failing hub test**

Create `hub_test.go` asserting that `Broadcast` reaches every viewer of a session and no viewer of a different session, and that `SendTo` reaches exactly one viewer. Use `httptest` plus `coder/websocket` clients so the test exercises real connections.

- [ ] **Step 5: Implement the hub and handler**

`hub.go` keeps `map[sessionID]map[viewerID]*viewer` behind a mutex, with one send channel and one writing goroutine per viewer so writes never race. A viewer whose queue is full is closed rather than allowed to stall the hub, consistent with the rule that a slow viewer must never stall anything upstream.

`handler.go` serves `GET /api/v1/sessions/{id}/stream`: upgrade the connection, register the viewer, send `SessionAttach` to the worker carrying the new `viewer_id` and the client's initial size, then loop reading client frames and translating them into `SessionInput` and `SessionResize`. Input frames also call `sessions.Service.RecordInput` with the byte count only.

- [ ] **Step 6: Register the route**

In `api.go`, add it beside the existing routes:

```go
	mux.HandleFunc("GET /api/v1/sessions/{id}/stream", d.Realtime.ServeHTTP)
```

Add `Realtime` to `api.Deps` and construct it in `app.go` alongside the existing services. Leave the `projects`, `objectives`, `executions` and `approvals` stubs untouched.

- [ ] **Step 7: Run the Go suite**

Run: `task test:go`
Expected: PASS.

- [ ] **Step 8: Commit**

```bash
git add go/internal/controlplane/realtime go/internal/controlplane/api go/internal/controlplane/app
git commit -m "Stream a session to the browser over a websocket"
```

---

## Task 10: The browser terminal

**Files:**
- Create: `apps/web/lib/terminal-wire.ts`, `apps/web/app/session-terminal.tsx`
- Test: `apps/web/lib/terminal-wire.test.ts`
- Modify: `apps/web/package.json`, `apps/web/app/page.tsx`

**Interfaces:**
- Consumes: the frame format from Task 9.
- Produces: `encodeInput(data: Uint8Array): Uint8Array`, `encodeResize(cols: number, rows: number): Uint8Array`, `decodeServer(frame: Uint8Array): ServerMsg`, where `ServerMsg` is `{kind: "output"; seq: bigint; data: Uint8Array} | {kind: "snapshot"; data: Uint8Array; final: boolean} | {kind: "status"; status: SessionStatus}`.

- [ ] **Step 1: Write the failing test**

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

  it("rejects an unknown tag", () => {
    expect(() => decodeServer(new Uint8Array([0x7f]))).toThrow();
  });
});
```

- [ ] **Step 2: Run it and confirm it fails**

Run: `pnpm --filter web test`
Expected: FAIL, cannot resolve `./terminal-wire`.

- [ ] **Step 3: Implement the wire module**

Create `apps/web/lib/terminal-wire.ts` mirroring `wire.go` exactly, using `DataView` for the big-endian reads and `BigInt` for the 64-bit sequence number.

- [ ] **Step 4: Run it and confirm it passes**

Run: `pnpm --filter web test`
Expected: PASS.

- [ ] **Step 5: Add the terminal dependencies**

Run: `pnpm --filter web add @xterm/xterm @xterm/addon-fit`

- [ ] **Step 6: Build the terminal component**

Create `apps/web/app/session-terminal.tsx`, a client component that:
- creates a `Terminal` and `FitAddon` in an effect and disposes both on unmount;
- opens `ws(s)://<host>/api/v1/sessions/<id>/stream` with `binaryType = "arraybuffer"`;
- buffers snapshot chunks and calls `term.write` once on the frame with `final`;
- writes output frames straight through, and when `seq` is not the previous `seq + 1`, writes `\r\n[output truncated — resyncing]\r\n` and reopens the socket;
- sends `encodeInput` on `term.onData`;
- calls `fit()` on mount and from a `ResizeObserver`, debounced at 150 ms, then sends `encodeResize(term.cols, term.rows)`.

- [ ] **Step 7: Show it on the page**

In `apps/web/app/page.tsx`, render `SessionTerminal` beneath the existing status panel and widen the `max-w-md` container, which is sized for the status card and will crush a terminal.

- [ ] **Step 8: Run lint, types and tests**

Run: `task lint:web && task test:web`
Expected: PASS.

- [ ] **Step 9: Commit**

```bash
git add apps/web
git commit -m "Render the agent terminal in the dashboard"
```

---

## Task 11: The activity indicator

**Files:**
- Modify: `apps/web/lib/status.ts`, `apps/web/app/session-terminal.tsx`, `README.md`
- Test: `apps/web/lib/status.test.ts`

**Interfaces:**
- Consumes: the `0x04` status frame from Task 9, carrying `{state, lastOutputUnixMs}`.
- Produces: `activity(state: string, lastOutputUnixMs: number, now: number): "working" | "idle" | "stopped"`.

- [ ] **Step 1: Write the failing test**

Append to `apps/web/lib/status.test.ts`:

```ts
describe("activity", () => {
  const now = 1_700_000_000_000;

  it("is working while bytes are recent", () => {
    expect(activity("STATE_RUNNING", now - 500, now)).toBe("working");
  });

  it("is idle after two quiet seconds", () => {
    expect(activity("STATE_RUNNING", now - 2_500, now)).toBe("idle");
  });

  it("is stopped once the agent exits, however recent the output", () => {
    expect(activity("STATE_EXITED", now - 10, now)).toBe("stopped");
  });
});
```

- [ ] **Step 2: Run it and confirm it fails**

Run: `pnpm --filter web test`
Expected: FAIL, `activity` is not exported.

- [ ] **Step 3: Implement**

In `apps/web/lib/status.ts`:

```ts
/** Activity derived from byte timing alone — no agent output is parsed. */
export function activity(
  state: string,
  lastOutputUnixMs: number,
  now: number,
): "working" | "idle" | "stopped" {
  if (state === "STATE_EXITED") return "stopped";
  return now - lastOutputUnixMs < 2_000 ? "working" : "idle";
}
```

- [ ] **Step 4: Run it and confirm it passes**

Run: `pnpm --filter web test`
Expected: PASS.

- [ ] **Step 5: Show it**

In `session-terminal.tsx`, hold the latest status frame in state and render a line above the terminal: a filled dot and `working`, a hollow dot and `idle`, a cross and `stopped`. Re-evaluate on a one-second interval so `idle` appears without a new frame arriving.

- [ ] **Step 6: Document attaching by hand**

Add to `README.md`, in the operations section:

```markdown
### Attaching to the session by hand

The agent runs in an ordinary tmux session, so you can watch it over SSH:

    tmux attach -d -t ro-main

Use `-d`. tmux sizes a window to its smallest attached client, so attaching an
80-column SSH window without it will shrink what the browser shows.
```

- [ ] **Step 7: Run the full suite**

Run: `task lint:web && task test:web && task test:go && task test:python`
Expected: all PASS.

- [ ] **Step 8: Commit**

```bash
git add apps/web README.md
git commit -m "Show whether the agent is working, idle or stopped"
```

---

## Manual verification

Automated tests do not prove a terminal feels right. After Task 11, on the VPS:

1. `tmux -V` reports 3.x, and `RO_WORKSPACE_DIR` points at a real repository.
2. Start PostgreSQL, the control plane, the worker, and the dashboard.
3. Open the dashboard over Tailscale. Scrollback appears immediately.
4. Type `help` and press Enter. It reaches Claude; the reply streams back in colour.
5. Press Ctrl-C. The agent interrupts.
6. Resize the browser window. Run something and confirm output wraps at the new width, not at 80.
7. Run something that prints a lot (`find / -type f` is enough). The page stays responsive and either keeps up or shows the resync notice — and the agent never freezes.
8. Kill `ro-worker`. The tmux session keeps running; restart the worker and the session reappears with full history.
9. `ssh` in and run `tmux attach -d -t ro-main`. The same live session is there.

---

## Self-review

**Spec coverage.** §3.1 → Tasks 4, 7. §3.2 (`-A`) → Task 4 Step 7. §3.3 (capture-pane) → Tasks 4, 7. §3.4 (no parsing) → held throughout; Task 11 derives activity from timing only. §3.5 (WebSocket) → Task 9. §4.1 → Task 4. §4.2 → Task 5. §4.3 (single writer) → Task 6. §4.4 → Task 8. §4.5 → Task 9. §4.6 → Task 10. §4.7 (config) → Task 7 Steps 5–7. §5 (protocol, framing, `viewer_id`) → Tasks 3, 7, 9. §6.1 → Task 2. §6.2 (no commands table) → honoured; no task adds one. §6.3 (events) → Tasks 2, 8. §6.4 (the gate) → Task 1. §7.1–7.5 → Tasks 7, 9, 10, 11. §8.1–8.3 → Task 7 plus the existing reconnect loop; checked in manual verification 8. §8.4 → Task 7 pty EOF and Task 8 `RecordExit`. §8.5 → Task 7 Step 1. §8.6 → Task 11 Step 6 and manual verification 9. §8.7 → Task 4 `Available()`, called from Task 7 `Start`. §9 → no new listeners; nothing binds beyond what already exists. §10 → every task is test-first; CI tmux in Task 4 Step 9.

**Placeholders.** None. Every code step carries real code or an exact, named change.

**Type consistency.** `send func(*workerv1.WorkerMessage) bool` is identical in Tasks 6 and 7. `EnsureTerminalSession(ctx, TerminalSessionRecord) (TerminalSessionRecord, bool, error)` is identical in Tasks 2 and 8. Frame tags `0x01`–`0x04` and the five-byte resize frame match between Task 9 (`wire.go`) and Task 10 (`terminal-wire.ts`), and both test suites assert the same bytes `[0x02, 0x00, 0x84, 0x00, 0x2b]`. `SnapshotLines` is spelled identically in `session.Config` and `RO_SNAPSHOT_LINES`. `agents.Names()` is defined in Task 5 and consumed in Task 7 Step 6.
