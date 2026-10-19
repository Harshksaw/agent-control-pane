# Change or restart the agent from the browser — Design

Date: 2026-10-18. Decision: D-035. Backend by Claude Code; UI by Gemini or
Codex (D-017).

## 1. Goal

From a worker's workspace, the owner can:

- **change the agent** (Claude Code, Codex, OpenCode) the machine runs, and
- **start an agent again** after it exited,

without SSH, without editing `worker.env`, and without re-joining. The
files and Git working tree in `RO_WORKSPACE_DIR` stay as they are. The
conversation does not: the new agent starts fresh, and the dashboard says
so before it happens.

## 2. What exists, and the gaps

The worker runs one agent inside tmux session `ro-main` (`RO_TMUX_SESSION`).
`tmux new-session -A` attaches to that session if it exists, so a worker
restart rejoins the running agent (D-013). The agent is chosen by
`RO_AGENT`, read once at start. The control plane fixes a session's
`agent_type` when it creates the row, and refuses an announce whose agent
differs from the live row's (`REFUSAL_AGENT_MISMATCH`).

Gaps found while reading the code (18 Oct):

1. **Changing the agent needs SSH.** The safe sequence today is to exit the
   agent, wait for "agent exited", stop the worker, edit `RO_AGENT`, and
   start the worker. Change `RO_AGENT` while `ro-main` is alive and the
   worker attaches to the old agent but announces the new one. The control
   plane refuses that, and the worker streams nothing.
2. **An agent that exits stays gone.** The runtime reports `STATE_EXITED`
   and stops; nothing starts a new session until `ro-worker` restarts. The
   workspace shows "No agent session is running on this machine", with no
   way to start one.
3. **`capabilities.agents` lists every adapter the binary knows**
   (`agents.Names()`), not the ones installed. The proto documents the field
   as "installed on this worker".
4. **Order is not guaranteed between a status and an announce.** The worker
   sends `SessionAnnounce` on its control queue and `SessionStatus` on the
   data queue, so an `EXITED` status can reach the control plane after the
   next session's announce. A design that relies on "exit first, then
   announce" would hit the mismatch refusal.
5. **Re-running the installer with another agent** writes the new `RO_AGENT`
   and restarts the worker, so it hits gap 1.

## 3. Rules this design keeps

- Nothing parses terminal output, and nothing is typed into the agent on
  the owner's behalf. The old agent is ended with a signal, not a typed
  `/exit`.
- Terminal output is never stored. Ending a tmux session discards its
  scrollback; the confirmation says so.
- One live `TerminalSession` per `(worker_id, tmux_name)`, and a row's
  `agent_type` never changes. Changing the agent ends one row and creates
  another.
- Protobuf changes are additive. A worker or control plane without the new
  feature keeps working as today.
- No new table and no new column.
- The control plane never queues work for an offline worker; the request is
  refused instead.

## 4. Design

### 4.1 The tmux session records which agent it runs

When the worker creates the tmux session it sets a user option on it:

```text
tmux new-session -A -s ro-main -c DIR PROG ARGS... \; set-option -t ro-main @ro_agent opencode
```

(Through the same command sequence `NewSessionArgs` already builds.)
Before starting a client, the worker reads the option with
`tmux show-options -t =ro-main -qv @ro_agent`, picks the agent below, and
passes that same agent to `new-session` and `set-option`. If the session
exists, `-A` attaches and the `set-option` writes back the value it already
had; if it does not, the session is created running that agent. Either way
the option names what runs:

- **The session exists and has `@ro_agent`:** the worker attaches and
  announces that agent, whatever `RO_AGENT` says. If they differ it logs
  that the live session keeps its agent and the new one applies to the next
  session. This closes gaps 1 and 5 for every path, including SSH edits and
  installer re-runs: the worker never announces an agent it is not running.
- **The session exists without `@ro_agent`** (created by an older worker):
  as today, announce the configured agent, and do not set the option, since
  the worker cannot know what that session runs. The mismatch refusal still
  catches a wrong guess. The session gets the option when it is next
  restarted.
- **No session:** start the agent chosen by §4.2.

The state model's rule, "a live session whose agent differs from the
configured agent is an error, never a silent reuse", becomes: the worker
announces the agent the tmux session actually runs, and the mismatch
refusal remains for sessions it cannot tell.

### 4.2 Which agent a new session runs

A browser choice must survive a worker restart and a reboot. The worker
keeps it in its state directory (`RO_WORKER_STATE_DIR`, already holding
the identity and update state) as `agent.json`:

```json
{"agent": "opencode", "set_at": "2026-10-18T21:04:05Z", "env_agent": "claude-code"}
```

`env_agent` is the `RO_AGENT` value in force when the choice was made. A
new session runs:

1. the `agent.json` choice, if `RO_AGENT` still equals its `env_agent`;
2. otherwise `RO_AGENT`, and the worker deletes `agent.json`.

So the newest explicit choice wins: a browser change outlives restarts, and
a later edit of `worker.env` or an installer re-run overrides it. The worker
writes the file (0600, atomic rename) only after the new session has
started. A file it cannot parse is logged and ignored.

### 4.3 Installed agents

`capabilities.agents` lists the adapters whose program `exec.LookPath`
finds on the worker's `PATH` when the hello is built. The adapter being
run is always included, even if `LookPath` fails, because that is the
field's existing meaning for older control planes. The hello is built at
process start, so an agent installed later appears after the next worker
restart; the restart command checks `LookPath` again in any case (§4.5).

The control plane already stores capabilities in `workers.capabilities`
and returns them as `Worker.capabilities.agents`, so the dashboard reads the
list from there. Nothing new is persisted.

### 4.4 Protocol (additive, `orchestrator.worker.v1`)

```proto
// ControlPlaneMessage
SessionRestart session_restart = 13;

// WorkerMessage
SessionRestartRefused session_restart_refused = 13;

// Ends the live terminal session (if any) and starts a new one running
// agent_type in the same tmux name and workspace. Sent only to a worker
// whose hello listed the "session_restart" feature, on a connection whose
// welcome listed it too.
message SessionRestart {
  // Opaque, chosen by the control plane; echoed in a refusal and in the
  // next announce.
  string request_id = 1;
  // Adapter name, e.g. "opencode". May equal the current agent: that
  // restarts it.
  string agent_type = 2;
  // The session the browser saw as current, or empty if none was live.
  // The worker refuses if its current session is a different one.
  string session_id = 3;
}

message SessionRestartRefused {
  string request_id = 1;
  Reason reason = 2;
  string detail = 3;
  enum Reason {
    REASON_UNSPECIFIED = 0;
    REASON_UNKNOWN_AGENT = 1;      // not an adapter this binary knows
    REASON_NOT_INSTALLED = 2;      // LookPath failed on the worker
    REASON_STALE = 3;              // session_id is not the current session
    REASON_BUSY = 4;               // a restart is already in progress
    REASON_FAILED = 5;             // tmux could not start the new session
  }
}

// SessionAnnounce, new fields
string replaces_session_id = 4;  // the session this one ends
string restart_request_id = 5;   // the SessionRestart that caused it
```

`replaces_session_id` closes gap 4: the control plane ends the replaced
session and creates the new one in one transaction, so it does not matter
whether the old session's `EXITED` status arrives before or after. A late
`EXITED` for an already ended row is ignored today (`RecordExit`).

Feature string: `session_restart` (`workerws.FeatureSessionRestart`), in the
hello's features and the welcome's features.

### 4.5 The worker's sequence

On `SessionRestart`:

1. Refuse with `REASON_UNKNOWN_AGENT` or `REASON_NOT_INSTALLED` if the
   adapter is unknown or its program is not on `PATH`; with `REASON_STALE`
   if `session_id` is set and is not the current session id; with
   `REASON_BUSY` if a restart is already running. Nothing has changed yet.
2. Stop forwarding input to the old session and mark it ending.
3. If the tmux session exists, end it: `tmux kill-session -t =ro-main`.
   tmux hangs up the pane, and the agent receives SIGHUP, as when a terminal
   window closes. The runtime's client sees EOF; `run` reports
   `STATE_EXITED` for the old session id as today.
4. Start a new client with the new adapter (§4.1 sets `@ro_agent`). On
   failure: send `SessionRestartRefused{REASON_FAILED}` and stay with no
   session. The owner can try again; the dashboard shows the empty state.
5. Write `agent.json` (§4.2).
6. Reset the per-session runtime state (`exitReported`, `state`, the
   session id; `seq` keeps counting, which viewers allow since each
   attach starts with a snapshot) and send `SessionAnnounce` with
   `replaces_session_id` = the old id and `restart_request_id`.
7. `SessionAssigned` arrives as today, and streaming resumes for the new
   id. Viewers of the old id get `STATE_EXITED` and close; the workspace
   picks up the new live session from its poll (it already keys the
   terminal by session id).

If the connection drops between steps 3 and 7, the new session still runs;
the next connection's announce carries `replaces_session_id` (the runtime
keeps it until an assignment succeeds), so the control plane still ends the
old row.

### 4.6 Control plane

**API.** `POST /api/v1/workers/{id}/terminal/restart`, body
`{"agent_type": "opencode", "session_id": "tsess_..."}` (`session_id`
optional). Owner-only, like every worker route. Answers:

| Status | `error` | When |
|---|---|---|
| 202 | — | Sent. Body `{"request_id": "rreq_..."}` |
| 404 | `not_found` | Unknown worker, or another account's |
| 409 | `worker_offline` | No live connection |
| 409 | `not_supported` | The worker's hello did not list `session_restart` (update the worker) |
| 409 | `restart_in_progress` | A request for this worker was sent in the last 30 s and neither its announce nor its refusal has arrived |
| 422 | `unknown_agent` | Not an adapter name the control plane knows |
| 422 | `agent_not_installed` | Not in the worker's reported `capabilities.agents` |

The 202 means "sent", not "done". The browser follows the result through
the sessions poll (a new live session) or the worker's refusal (below).

**Pending requests** live in memory on the gateway, per worker, for 30 s
(at most one). They exist to answer 409 to a double click and to attach
the refusal to the request; a control plane restart forgets them, which is
harmless.

**Announce with `replaces_session_id`.** `terminals.Service.Ensure`, in its
transaction: if the replaced row is live, belongs to this worker and has
this tmux name, end it and append `terminal_session.exited` with payload
`{"reason": "replaced", "restart_request_id": ...}`; then create the new row
as today. A `replaces_session_id` that names anything else is ignored, and
the normal mismatch rule applies.

**Refusals.** `SessionRestartRefused` clears the pending request and appends
`terminal_session.restart_refused` (subject: worker; payload: request_id,
reason, agent_type). The latest refusal is returned on
`GET /api/v1/workers/{id}` as `terminal_restart` (below), so the browser can
show it without a new stream.

**Ledger.** New event types, no new tables:

- `terminal_session.restart_requested`, subject: worker; payload:
  `account_id`, `request_id`, `agent_type`, `replaces_session_id`. This is
  the record of who changed the agent.
- `terminal_session.restart_refused`, as above.
- `terminal_session.started` gains `restart_request_id` in its payload when
  set.

**Worker read model.** `Worker` gains an optional, read-only
`terminal_restart` object, built from memory, present only while a request
is pending or for 5 minutes after a refusal:

```json
{"request_id": "rreq_...", "agent_type": "opencode", "state": "pending" | "refused",
 "reason": "not_installed", "detail": "opencode was not found on PATH", "at": "..."}
```

### 4.7 Browser (Gemini or Codex)

- **Agent control in the workspace header**, next to the agent label:
  "Change agent". A menu lists Claude Code, Codex and OpenCode. Agents not in
  `capabilities.agents` are disabled with "Not installed on this machine"
  and a link to `/install#agents`. Hidden when the worker is offline, and
  when its features lack `session_restart` (with a tooltip: "Update this
  worker to change agents from the browser").
- **Confirmation dialog** before sending:
  > Switch to OpenCode? The current Claude Code session ends, and its
  > conversation and terminal history are lost. Files in
  > `~/ro-workspace`, including uncommitted changes, stay. To carry context
  > over, ask the agent to write a handoff note first.

  Buttons: "Switch to OpenCode" (primary) and "Cancel". The same dialog with
  the same agent reads "Restart Claude Code?".
- **Empty state** ("No agent session is running on this machine") gets a
  "Start Claude Code" button (the last session's agent) and the same
  "Change agent" menu. No confirmation is needed when nothing is live.
- **While pending:** the terminal shows "Switching to OpenCode…"; the 5 s
  poll picks up the new live session, and the terminal remounts on it (it is
  already keyed by session id). After 30 s without a new session, show
  "The worker did not answer" with a retry.
- **Refused:** show `terminal_restart.detail` inline under the header, with
  the menu still available.
- **Activity tab:** "Agent changed to OpenCode by you" from
  `restart_requested`, and refusals.

### 4.8 Failure cases

| Case | Result |
|---|---|
| Worker goes offline after the 202, before ending the old agent | Nothing changed; the request expires; the owner retries when it is back |
| Worker goes offline after ending the old agent | The new session runs; the next announce carries `replaces_session_id`; the old row ends then |
| Old agent ignores SIGHUP | tmux has destroyed the pane, so the process is orphaned until it exits. The new session is not blocked. Logged by the worker with the PID tmux reported, if any |
| The new agent exits at once (for example, not signed in) | Reported `STATE_EXITED` as any exit; the empty state offers to start it again. Signing in stays a terminal task (`opencode auth login`) |
| Two tabs click at once | One gets 202, the other 409 `restart_in_progress` |
| Browser's `session_id` is stale (another tab already switched) | Worker refuses `REASON_STALE`; the poll already shows the new session |
| Control plane older than the worker | Its welcome lacks `session_restart`; the worker never expects the command |
| Worker older than the control plane | Its hello lacks the feature; the API answers 409 `not_supported` |

### 4.9 The installer

`install.sh` keeps writing `RO_AGENT` and restarting the worker. With §4.1,
a re-run no longer breaks a running session: the worker keeps announcing the
agent tmux runs, and logs that the new agent applies to the next session.
The installer prints that line too, with "change it now from the dashboard"
when the control plane supports it. Ending the session from the installer is
left out: it would discard a conversation without a confirmation in front of
the owner.

## 5. Out of scope

- Carrying the conversation between agents. Context crosses only through
  files (`AGENTS.md`, a handoff note, commits).
- Several terminal sessions per worker, or running two agents at once.
- Restarting an agent automatically when it exits.
- Queuing a change for an offline worker.
- Typing anything into the agent (for example `/exit`) to end it gracefully.
- Changing the workspace directory from the browser.

## 6. Tasks

Backend, Claude Code, one PR each:

- [ ] SW1 Protocol: `SessionRestart`, `SessionRestartRefused`, the two
      `SessionAnnounce` fields, `FeatureSessionRestart`; `task generate`;
      `buf breaking` clean.
- [ ] SW2 Worker, no protocol use yet: `@ro_agent` on the tmux session and
      announcing it (§4.1); `agent.json` precedence (§4.2); installed agents
      by `LookPath` (§4.3). Tests with a private tmux socket, under race.
- [ ] SW3 Worker restart (§4.5): the runtime ends and starts sessions, keeps
      `replaces_session_id` until assigned, refusals; the hello lists the
      feature. Race-clean tests with the fake backend and the tmux backend.
- [ ] SW4 Control plane: `Ensure` with `replaces_session_id`; gateway
      routing of `SessionRestart` and `SessionRestartRefused`; pending
      requests; the welcome lists the feature; events.
- [ ] SW5 API: the restart route, `Worker.terminal_restart`, OpenAPI,
      `@ro/api-client`; handler tests.
- [ ] SW6 End-to-end: switch claude-code → shell-like fake agent and back
      with a live viewer; a refusal; a disconnect between kill and announce.
- [ ] SW7 Installer message (§4.9) and `docs/install.md`: "Changing the
      agent".

UI, Gemini or Codex, after SW5:

- [ ] SW8 Header "Change agent" menu, confirmation dialog, pending and
      refused states; empty-state "Start" button; Activity lines.
      Playwright: switch with a mocked API, disabled uninstalled agent,
      offline and `not_supported` hidden, 409 shown inline, 390 px layout.
