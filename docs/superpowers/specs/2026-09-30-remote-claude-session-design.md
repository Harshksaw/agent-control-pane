# Remote Claude Session — Phase 1 Design

Date: 2026-09-30
Status: Approved for implementation planning

## 1. Goal

Let one person, from a browser at work, watch and drive a single Claude Code
session running on their own VPS.

The first version ships fewer features than the eventual product, but uses the
same architecture, so later phases add rows and messages rather than replacing
structure.

### In scope (v1)

- Live terminal output from the Claude Code session in the browser.
- Scrollback shown on connect, so an idle session is never a blank screen.
- Keyboard input sent from the browser to the session, including control
  characters such as Ctrl-C.
- Terminal resize propagated from the browser to the session.
- A coarse activity signal: working / idle / stopped.
- One session, named by configuration. One worker. One VPS.

### Out of scope (v1, deliberately)

- Start / stop / restart buttons. `tmux new-session -A` makes the session
  self-healing, which covers the common case without a control surface.
- Interpreted task status ("editing the login page"). Inferring meaning from
  agent output is fragile and belongs to Phase 2.
- Multiple sessions, file browsing, git views, approvals, artifacts.
- Objectives, work units, executions, leases, scheduling.
- User login, worker enrollment, TLS, OIDC. Network-level access control
  (Tailscale) is the v1 security boundary. See section 9.

## 2. Topology

Everything runs on one VPS. Only the dashboard port is reachable, and only
over Tailscale.

```text
Browser at work
      |
      |  HTTPS + WebSocket, over Tailscale
      v
+--------------------------- the VPS ---------------------------+
|                                                               |
|  Next.js dashboard            (tailscale interface, :3000)    |
|        |                                                      |
|        v                                                      |
|  Go control plane             (127.0.0.1:8080)                |
|        |          \                                           |
|        |           +---- PostgreSQL  (127.0.0.1:5432)         |
|        |                                                      |
|        v  WebSocket, loopback only                            |
|  ro-worker                                                    |
|        |                                                      |
|        v  PTY master                                          |
|  tmux session "ro-main"       (server outlives the worker)    |
|        |                                                      |
|        v                                                      |
|  claude                                                       |
|        |                                                      |
|        v                                                      |
|  the project working tree                                     |
+---------------------------------------------------------------+
```

The browser never addresses the worker. The worker dials outward to the
control plane. Adding a second VPS later changes nothing about this shape: it
dials in too.

## 3. Decisions and rationale

### 3.1 The worker owns a PTY running a tmux client

The worker calls `forkpty` and executes:

```text
tmux new-session -A -s <session> <agent command>
```

Rejected alternatives and why:

- **`tmux pipe-pane` + `send-keys` (no PTY).** A tmux session with no attached
  client has a window size of 80x24. Measured on tmux 3.7c: a detached session
  reports `80x24`, and changing it requires setting `window-size manual` and
  issuing an explicit `resize-window` on every browser resize. With a PTY
  client attached, tmux's default `window-size latest` makes the window follow
  that client automatically, so `TIOCSWINSZ` -> `SIGWINCH` resizes the session
  with no bookkeeping. `send-keys` also makes raw control characters a quoting
  hazard.
- **tmux control mode (`tmux -CC`).** A structured protocol, better if the UI
  ever renders individual panes separately. It is a parser to write and
  maintain for a capability no planned phase needs: multiple sessions are
  separate tmux sessions, each with its own PTY. Not chosen now; this design
  does not block adopting it later.

A PTY also matters for correctness, not just convenience. CLI programs call
`isatty()` and change behaviour: colour, progress rendering, interactive
prompts, and assumed width all differ when output is a pipe. Reading Claude
through a pipe would capture a degraded Claude.

Accepted costs: `tmux` becomes a required package on the VPS, and
`github.com/creack/pty` becomes a Go dependency.

### 3.2 `-A` makes the session self-healing

`tmux new-session -A -s ro-main` attaches if the session exists and creates it
otherwise. After a VPS reboot or a worker restart, the worker re-establishes
the session without a control surface. This is why v1 ships no start button.

### 3.3 tmux holds the scrollback; the control plane stores none

On viewer attach the worker runs `tmux capture-pane -e -p -S -<lines>` and
sends the result. tmux already keeps this history, it survives control-plane
restarts, and it is exactly what a manual `tmux attach` would show.

Rejected: an in-memory ring buffer in the control plane (lost on restart, and
duplicates what tmux already has), and persisting output to PostgreSQL
(continuous writes and unbounded growth for bytes that are rarely re-read).

### 3.4 Nothing in the middle interprets the stream

The worker does not parse agent output. The control plane does not parse it.
Both move bytes. This keeps the path simple and keeps the design agent-neutral,
consistent with `worker/agents`: nothing above that package knows which agent
is running.

### 3.5 The browser transport is a WebSocket

Traffic is bidirectional — output down, keystrokes and resizes up — so
server-sent events do not fit.

## 4. Components

### 4.1 `go/internal/worker/pty` (new)

Owns one PTY and the tmux client inside it.

```text
Start(ctx, spec)  forkpty + exec the tmux command
Read(p)           bytes produced by the session
Write(p)          bytes delivered to the session
Resize(cols,rows) ioctl TIOCSWINSZ on the master
Snapshot(ctx)     run `tmux capture-pane -e -p -S -N`, return its bytes
Stop(ctx)         close the PTY; the tmux server and session survive
```

`Snapshot` runs `tmux` as a separate short-lived process against the same
server; it does not disturb the attached client.

On session creation the worker sets `status off` on the session, so tmux's
own status bar neither consumes a row of the browser terminal nor appears in
captured output. The browser renders session state itself (section 7.5).

### 4.2 `go/internal/worker/agents` (new)

The adapter interface, plus a `claudecode` adapter. The adapter supplies the
command to run and the tmux session name; nothing above it names Claude.

### 4.3 `go/internal/worker/connection` (modified)

Today an errgroup runs one writer goroutine (heartbeats) and one reader.
`coder/websocket` permits a single concurrent writer, so output cannot simply
become a second writer goroutine.

Change: every outbound message is placed on a buffered channel drained by one
writer goroutine. Heartbeats, output, snapshots and status all use it.

```text
heartbeat --+
output    --+--> outbound chan --> single writer --> conn
status    --+
```

### 4.4 `go/internal/controlplane/sessions` (new)

Owns `terminal_sessions` rows and routes bytes between browser connections and
the worker connection. Finds-or-creates the session row keyed by
`(worker_id, tmux_name)`.

### 4.5 `go/internal/controlplane/realtime` (currently an empty placeholder)

Becomes the browser-facing WebSocket endpoint at
`/api/v1/sessions/{id}/stream`. Tracks connected viewers, assigns each a
`viewer_id`, fans output out and funnels input in.

### 4.6 `apps/web` (modified)

Adds `@xterm/xterm` and `@xterm/addon-fit`. A terminal component owns the
WebSocket, renders output, sends keystrokes, and reports size. Resize events
are debounced at 150 ms so dragging a window does not flood the wire.

### 4.7 Configuration

New worker settings, following the existing `RO_` convention in `.env.example`
and read through `platform/config`:

```text
RO_AGENT            default "claude-code"   selects the adapter
RO_TMUX_SESSION     default "ro-main"       tmux session name
RO_WORKSPACE_DIR    required                directory the agent runs in
RO_SNAPSHOT_LINES   default 2000            capture-pane scrollback depth
```

`RO_WORKSPACE_DIR` has no safe default, so the worker fails at startup if it
is unset, in the same way `RO_DATABASE_URL` is already required by the control
plane.

The session identifier is minted by the control plane, which owns PostgreSQL;
the worker reports only the tmux name and the control plane finds-or-creates
the matching row.

## 5. Protocol

New messages are added as new fields in the existing `oneof` bodies of
`orchestrator.worker.v1`. Only additions are made, so the package's own
compatibility rules hold and `buf breaking` stays green.

### Worker to control plane

```proto
message SessionOutput {
  string session_id = 1;
  uint64 seq        = 2;  // per session, increments per chunk PRODUCED
  bytes  data       = 3;
}

message SessionSnapshot {
  string session_id = 1;
  string viewer_id  = 2;  // routed to this viewer only
  uint64 seq        = 3;  // ordering within this snapshot
  bytes  data       = 4;
  bool   final      = 5;  // last frame of this snapshot
}

message SessionStatus {
  string session_id          = 1;
  State  state               = 2;
  int64  last_output_unix_ms = 3;  // drives the working/idle indicator

  enum State {
    STATE_UNSPECIFIED = 0;
    STATE_STARTING    = 1;
    STATE_RUNNING     = 2;
    STATE_EXITED      = 3;
  }
}
```

### Control plane to worker

```proto
message SessionAttach {
  string session_id = 1;
  string viewer_id  = 2;
  uint32 cols       = 3;
  uint32 rows       = 4;
}

message SessionInput {
  string session_id = 1;
  bytes  data       = 2;  // raw bytes, including control characters
}

message SessionResize {
  string session_id = 1;
  uint32 cols       = 2;
  uint32 rows       = 3;
}
```

### Framing rules

- `workerws.MaxFrameBytes` is 64 KiB. Output and snapshot chunks are capped at
  **32 KiB** of payload to leave room for protobuf overhead.
- A snapshot of 2000 coloured lines routinely exceeds 64 KiB, so snapshots are
  multi-frame. The browser buffers until `final` is true, then renders once.
- `SessionOutput.seq` increments for every chunk the worker *produces*, not
  every chunk it sends. A gap in `seq` therefore tells the browser that bytes
  were dropped (see 8.5), and the browser re-attaches to resynchronise. No
  separate "lagged" message is needed.

### Why `viewer_id` exists

With two browser tabs open, a refresh in one must not inject that tab's
scrollback into the other's live stream. `viewer_id` lets the control plane
deliver a snapshot to exactly one viewer while output is broadcast to all.

## 6. Data model

### 6.1 Migration `00002_terminal_sessions.sql`

```sql
CREATE TABLE terminal_sessions (
    id            text PRIMARY KEY CHECK (id ~ '^tsess_[0-9a-z]{26}$'),
    worker_id     text        NOT NULL REFERENCES workers (id),
    tmux_name     text        NOT NULL,
    workspace_dir text        NOT NULL,
    status        text        NOT NULL,
    started_at    timestamptz NOT NULL,
    ended_at      timestamptz
);

CREATE UNIQUE INDEX terminal_sessions_one_live_per_name
    ON terminal_sessions (worker_id, tmux_name) WHERE ended_at IS NULL;
```

The partial unique index mirrors `worker_sessions_one_open_per_worker`: one
live session per tmux name per worker.

A `tsess` prefix is added to `platform/ids`, following the existing prefixes.

### 6.2 No `commands` table

The original sketch had `Command / Interaction` under `TerminalSession`. A PTY
stream has no command boundary: no delimiter, no exit code, no defined start
or end. Modelling commands in v1 would persist a fiction. Input is recorded in
the event ledger instead, and a real command concept can be introduced in
Phase 2 when task control gives it meaning.

### 6.3 Events

New subject kind `terminal_session`, and new types following the existing
`<subject>.<verb-ed>` convention:

```text
terminal_session.started
terminal_session.exited
terminal_session.input_sent   (payload records byte count, never the bytes)
```

Input content is not stored. Byte counts are enough for audit and avoid
persisting whatever was typed.

### 6.4 The migration gate

`00001_workers_sessions_events.sql` states that further tables wait until the
state model is approved in `docs/architecture/state-model.md`, which does not
exist. This work writes that document, covering only Worker, WorkerSession and
TerminalSession, and marking Objective, WorkUnit, AgentRun and Execution
explicitly as not yet designed. The gate is met rather than moved.

## 7. Data flows

### 7.1 Viewer attaches

```text
browser opens WebSocket
  -> control plane assigns viewer_id
  -> control plane sends SessionAttach{session_id, viewer_id, cols, rows}
  -> worker begins buffering live output
  -> worker applies the resize
  -> worker runs capture-pane
  -> worker sends SessionSnapshot frames (final=true on the last)
  -> worker flushes buffered live output
  -> worker resumes normal streaming
```

Buffering starts *before* the capture so no bytes fall into the gap between
the two. Duplication at the seam is acceptable and invisible: the snapshot ends
where the buffer begins.

### 7.2 Keystroke

```text
xterm.js onData -> WebSocket -> control plane
  -> SessionInput{session_id, data} -> worker
  -> write(ptyMaster, data) -> tmux -> claude
```

Control characters need no special handling: Ctrl-C is the byte `0x03`.

### 7.3 Output

```text
read(ptyMaster) -> chunk <= 32 KiB -> seq++
  -> SessionOutput -> control plane -> every attached viewer -> xterm.js
```

### 7.4 Resize

```text
addon-fit measures -> debounce 150 ms -> WebSocket
  -> SessionResize -> worker -> TIOCSWINSZ on master
  -> tmux client receives SIGWINCH -> window resizes (window-size latest)
```

### 7.5 Activity indicator

The worker records the time of the last byte read from the PTY and reports it
in `SessionStatus`, sent on state change and at most every 2 seconds while
running. The browser renders:

```text
last output < 2s ago   ->  working
otherwise, running     ->  idle
state EXITED           ->  stopped
```

No output parsing is involved.

## 8. Failure handling

### 8.1 Browser disconnects

Nothing changes on the VPS. The worker keeps its tmux client attached, so the
window keeps its size and the agent keeps running. The next attach gets a
fresh snapshot.

### 8.2 Worker crashes or restarts

The tmux server is a separate process, so the session is untouched. The worker
restarts, runs `new-session -A`, re-attaches, and the next viewer attach shows
full scrollback. No work is lost.

### 8.3 Control plane restarts

The worker's existing reconnect loop in `worker/connection` handles it
unchanged. Browsers reconnect and re-attach.

### 8.4 The agent exits

tmux closes the window; `tmux attach` returns; the worker sees EOF on the PTY
master. The worker sends `SessionStatus{STATE_EXITED}`, the control plane sets
`ended_at` and appends `terminal_session.exited`, and the browser shows a stopped
state rather than silently freezing.

### 8.5 Output outruns the connection

The worker must never let a slow viewer stall the agent. Blocking the PTY read
would fill the PTY buffer and freeze the agent, so instead:

- The outbound path uses a bounded queue of 256 chunks.
- When the queue is full the oldest chunk is dropped. `seq` still advances.
- The browser sees a `seq` gap, shows a brief "resyncing" notice, and
  re-attaches for a fresh snapshot.

tmux's scrollback is what makes dropping safe: discarded bytes are still
recoverable with `capture-pane`.

### 8.6 Two clients on one tmux session

tmux sizes a window to its smallest attached client, so an 80-column SSH
attach would shrink the browser's view. This is documented in the README as
`tmux attach -d` (detach other clients) rather than engineered around.

### 8.7 tmux missing on the VPS

The worker checks for `tmux` at startup and fails with a clear message naming
the missing binary, rather than failing obscurely at first attach.

## 9. Security

v1's boundary is the network, not the application.

- The dashboard binds to the Tailscale interface. Nothing is published to the
  public internet.
- The control plane binds to `127.0.0.1:8080` and PostgreSQL to
  `127.0.0.1:5432`.
- The worker's WebSocket is loopback, so it never crosses a network. The
  existing `TODO(auth)` in `workers/gateway` therefore reduces to "a process
  already on this VPS could register a worker", which is acceptable for a
  single-user tool and is recorded, not forgotten.
- Input bytes are never persisted.

Worker enrollment tokens, user login, TLS and OIDC arrive when a second
machine or a second person does. Neither exists in v1.

## 10. Testing

Follow the existing habit of shared contract suites (`store/storetest`).

- **PTY, against deterministic programs, never against Claude.** Spawn
  `sh -c 'printf "hello\r\n"'` and assert the exact bytes. Spawn `cat`, write
  `"ping\r"`, and assert it returns — proving both directions.
- **tmux, for real, on a private socket.** `tmux -L <test-socket>` creates an
  isolated server that cannot touch a developer's own sessions. Assert
  `capture-pane` output, that resize propagates through an attached PTY client,
  and that the session survives closing the client.
- **Protocol fixtures.** New messages join `tests/contract/fixtures`, which
  already checks that Go, Python and TypeScript agree on the wire format.
- **Backpressure.** Feed a deliberately slow consumer; assert chunks are
  dropped rather than blocking, that `seq` keeps advancing, and that the gap is
  detectable.
- **Snapshot chunking.** Assert a payload larger than one frame is split and
  reassembles in order with exactly one `final`.
- **End to end, in process.** Fake PTY -> worker -> control plane -> fake
  viewer, asserting bytes arrive unchanged and in order.
- **Store contract.** `terminal_sessions` operations are added to the shared
  suite so the memory and PostgreSQL implementations stay equivalent.

CI: install `tmux` in the Go job.

## 11. What later phases add

Phase 2 adds start / stop / interrupt controls, a task concept, and
interpreted status. Phase 3 adds project directory selection, git status and
diffs, and approvals. Phase 4 adds multiple sessions, which under this design
is more rows in `terminal_sessions` and more PTYs — no architectural change.
Phase 5 adds the orchestration nouns, which remain gated on their own state
model.

The rule that decides inclusion: a change must improve remote control of a
real agent session, or wait.
