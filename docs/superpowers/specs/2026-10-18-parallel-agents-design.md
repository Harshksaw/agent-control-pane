# Parallel agents on one worker — Design

Date: 2026-10-18. Decision: D-035 (revised the same day). Backend by Claude
Code; UI by Gemini or Codex (D-017).

## 1. Goal

The owner asked for several agents working **at the same time** on one
machine, with the browser switching between them like tabs. It is a step
towards the long-term aim: orchestrating several agents towards one goal.

From a worker's workspace, the owner can:

- **start another agent** (Claude Code, Codex, OpenCode) next to the ones
  already running, each in **its own git worktree and branch**, so agents
  never edit the same files;
- **switch** between the running agents in tabs, each with its own live
  terminal;
- **change or restart** the agent in a tab, keeping that tab's worktree;
- **end** an agent, keeping its worktree and branch.

All without SSH, editing `worker.env`, or re-joining. The conversation of
an agent that is ended or replaced is lost; files and branches are not.

## 2. What exists, and what is missing

What already allows it:

- **The data model.** At most one *live* `TerminalSession` per
  `(worker_id, tmux_name)`, so several tmux names give several live
  sessions on one worker without a schema change.
- **The browser stream** is per session id, and the viewer hub keys by
  session id.
- **Worktrees.** `internal/worker/git.AddWorktree` (supervised runs) creates a
  worktree on a new branch and reuses one left by a crash.

What is missing (from reading the code, 18 Oct):

1. **The worker runs exactly one session.** `session.Runtime` is one tmux
   name (`RO_TMUX_SESSION`, default `ro-main`) and one agent (`RO_AGENT`),
   and it is the connection's only session hook.
2. **`SessionAssigned` does not say which announce it answers.** With
   several announces in flight, the worker cannot match a reply to a
   session.
3. **An agent that exits stays gone** until `ro-worker` restarts: the
   runtime reports `STATE_EXITED` and stops.
4. **Changing the agent needs SSH**, and changing `RO_AGENT` under a live
   `ro-main` makes the worker announce an agent it is not running, which the
   control plane refuses (`REFUSAL_AGENT_MISMATCH`).
5. **Status and announce frames can reorder.** `SessionAnnounce` goes on
   the worker's control queue and `SessionStatus` on the data queue, so
   "send the old session's exit, then announce the new one" is not safe.
6. **`capabilities.agents` lists every adapter the binary knows**, not the
   installed ones, though the proto documents it as "installed".

## 3. Rules this design keeps

- Nothing parses terminal output, and nothing is typed into an agent on the
  owner's behalf. Ending an agent is a signal (tmux `kill-session` → SIGHUP).
- Terminal output is never stored. An ended tmux session's scrollback is
  gone; the UI says so before ending one.
- A `TerminalSession` row's `agent_type` never changes. Changing a tab's
  agent ends one row and creates the next.
- Protobuf changes are additive. A worker or control plane without the new
  feature behaves exactly as today: one session, `ro-main`.
- No new table and no new column.
- The control plane never queues work for an offline worker; it refuses.
- Partial work is kept: ending an agent never deletes its worktree or
  branch (as for supervised runs).

## 4. Design

### 4.1 Slots: the main session and parallel ones

A worker's terminal sessions are **slots**, each a tmux session:

| Slot | tmux name | Directory | Branch |
|---|---|---|---|
| main | `ro-main` (`RO_TMUX_SESSION`) | `RO_WORKSPACE_DIR` | whatever is checked out there |
| parallel | `ro-` + 4 random base-32 characters, e.g. `ro-k3f9` | `RO_WORKTREES_DIR/<name>`, default `~/.local/share/remote-orchestrator/worktrees/ro-k3f9` | `ro/k3f9`, created from the main checkout's `HEAD` |

- The main slot works as today. It exists whether or not
  `RO_WORKSPACE_DIR` is a git repository.
- Parallel slots need `RO_WORKSPACE_DIR` to be a git repository; otherwise
  the worker refuses with `REASON_NOT_A_REPOSITORY` and the dashboard says
  "Parallel agents need the workspace to be a git repository (`git init`)".
- Worktrees live outside the workspace, so the main agent does not see its
  siblings as untracked files, and `git worktree list` in the workspace
  shows all of them.
- The branch name is derived from the tmux name, so the dashboard shows it
  without storing it: `ro/` + the name without `ro-`.
- `RO_MAX_TERMINALS` (default 4, main included) bounds the slots. Each
  agent costs memory and model quota, and the owner raises it knowingly.

### 4.2 tmux is the registry

Each tmux session the worker creates carries user options:

```text
@ro_agent      opencode
@ro_dir        /home/ro-agent/.local/share/remote-orchestrator/worktrees/ro-k3f9
```

set in the same command sequence as `new-session`. On start, the worker
lists its sessions:

```text
tmux list-sessions -F '#{session_name}	#{@ro_agent}	#{@ro_dir}'
```

and re-attaches every `ro-*` session that has `@ro_agent`, announcing the
agent and directory **tmux records**, not its configuration. A worker
restart (or self-update, D-033) therefore rejoins every running agent.
After a reboot tmux is empty: the main slot starts again (§4.3); parallel
slots do not, and their worktrees stay for the owner to restart or discard.

`ro-main` without `@ro_agent` was created by an older worker: the worker
announces the configured agent and does not set the option, since it cannot
know what runs. The mismatch refusal still catches a wrong guess.

The state model's rule, "a live session whose agent differs from the
configured agent is an error", becomes: the worker announces what tmux
runs, and the refusal remains only for sessions it cannot tell. This also
makes an `RO_AGENT` edit or an installer re-run safe: the new agent applies
to the next main session.

### 4.3 What the main slot starts

When `ro-main` does not exist, the worker starts, in order:

1. the agent chosen for it in the browser, kept in the state directory as
   `main-agent.json`
   (`{"agent": "opencode", "set_at": "...", "env_agent": "claude-code"}`),
   if `RO_AGENT` still equals its `env_agent`;
2. otherwise `RO_AGENT`, and the file is deleted.

The newest explicit choice wins: a browser change survives a reboot, and a
later `worker.env` edit replaces it. The file is written 0600 by atomic
rename, after the new session started. One it cannot parse is logged and
ignored.

### 4.4 Installed agents

`capabilities.agents` lists the adapters whose program `exec.LookPath`
finds when the hello is built, plus every agent running in a slot. The
control plane already stores capabilities (`workers.capabilities`) and
returns them as `Worker.capabilities.agents`. An agent installed later
appears after the next worker restart; a start command checks `LookPath`
again in any case.

### 4.5 Protocol (additive, `orchestrator.worker.v1`)

```proto
// WorkerCapabilities, new field
// Slots this worker runs at most, main included (RO_MAX_TERMINALS). Zero
// from workers without "parallel_terminals": one slot.
uint32 max_terminal_sessions = 4;

// SessionAnnounce, new fields
string replaces_session_id = 4;  // the session this one ends, if any
string start_request_id = 5;     // the SessionStart that caused it, if any

// SessionAssigned, new field
string tmux_name = 4;            // echoes the announce it answers

// ControlPlaneMessage
SessionStart session_start = 13;
SessionEnd session_end = 14;

// WorkerMessage
SessionCommandRefused session_command_refused = 13;

// Starts an agent in a slot. Sent only on a connection where both the
// hello and the welcome list "parallel_terminals".
message SessionStart {
  string request_id = 1;
  string agent_type = 2;
  // The slot. Empty: a new parallel slot, named by the worker. "ro-main" or
  // an existing parallel name: (re)start that slot in its own directory.
  string tmux_name = 3;
  // The session the browser saw live in that slot; the worker ends it
  // first. Must match the slot's current session, or the start is refused
  // as stale. Empty when the browser saw none live.
  string replaces_session_id = 4;
}

// Ends a slot's live session. The worktree and branch stay.
message SessionEnd {
  string request_id = 1;
  string session_id = 2;
}

message SessionCommandRefused {
  string request_id = 1;
  Reason reason = 2;
  string detail = 3;
  enum Reason {
    REASON_UNSPECIFIED = 0;
    REASON_UNKNOWN_AGENT = 1;      // not an adapter this binary knows
    REASON_NOT_INSTALLED = 2;      // LookPath failed
    REASON_STALE = 3;              // the session named is not the slot's current one
    REASON_BUSY = 4;               // that slot is already starting or ending
    REASON_LIMIT = 5;              // RO_MAX_TERMINALS reached
    REASON_NOT_A_REPOSITORY = 6;   // parallel slot without a git workspace
    REASON_FAILED = 7;             // git or tmux failed; detail says which
  }
}
```

Feature string: `parallel_terminals`, in the hello's and the welcome's
features. Without it on both sides the worker runs `ro-main` only and
ignores nothing new, because nothing new is sent.

The worker names new parallel slots itself, so a retried request cannot
collide with a name the control plane guessed; the name reaches the control
plane in the announce, with `start_request_id`.

`replaces_session_id` closes gap 5: the control plane ends the replaced row
and creates the new one in one transaction, whatever order the old
session's `EXITED` status arrives in. A late `EXITED` for an ended row is
already ignored (`RecordExit`).

### 4.6 The worker

`session.Runtime` stays the runtime of **one** slot, with two additions:
it can be told to end (kill its tmux session and report `EXITED` once),
and it no longer owns the connection hooks. A new `session.Manager`
implements `connection.Hooks`:

- **Connected:** announces every slot that has no assigned session yet,
  including a `replaces_session_id` it has not had confirmed.
- **SessionAssigned:** routed by `tmux_name` (or, from an older control
  plane, to the main slot).
- **SessionAttach / Input / Resize:** routed by `session_id`.
- **SessionStart:**
  1. Check, before changing anything: adapter known and on `PATH`; slot
     not busy; `replaces_session_id` matches the slot's current session;
     a new slot within `RO_MAX_TERMINALS`; a git workspace for a parallel
     slot. Refuse otherwise.
  2. If the slot has a live session: stop routing input to it, kill its
     tmux session, and let its runtime report `EXITED`.
  3. For a new parallel slot: pick a free name; `git.AddWorktree`
     (`RO_WORKSPACE_DIR`, `RO_WORKTREES_DIR/<name>`, `ro/<suffix>`,
     `HEAD`). For an existing one the worktree is reused as it is.
  4. Start the new runtime (tmux with `@ro_agent`, `@ro_dir`).
  5. For the main slot, write `main-agent.json`.
  6. Announce with `replaces_session_id` and `start_request_id`.
  On a failure in steps 3–4, refuse with `REASON_FAILED`; the slot is
  empty, and the owner can try again.
- **SessionEnd:** kill that slot's tmux session; its runtime reports
  `EXITED`. A parallel slot then disappears from the worker; its worktree
  and branch stay. The main slot stays empty until started.
- **Close:** detaches every runtime; tmux keeps every agent running.

If the connection drops mid-start, the new session still runs; the next
connection's announce carries the unconfirmed `replaces_session_id`, so the
old row still ends.

### 4.7 Control plane

**Announce.** `terminals.Service.Ensure` in its transaction: if
`replaces_session_id` names a live row of this worker and tmux name, end it
and append `terminal_session.exited` with `{"reason": "replaced"}`; then
create the new row as today. Anything else in that field is ignored, and the
mismatch rule applies. `SessionAssigned` echoes `tmux_name`.

**Commands** go through the gateway to the worker's live connection. The
gateway keeps pending requests in memory, per worker, for 30 s: at most one
per slot, and one "new slot" at a time. They answer 409 to a double click
and tie a refusal to its request; a control plane restart forgets them,
harmlessly.

**API** (owner-only, like every worker route):

| Route | Body | Does |
|---|---|---|
| `POST /api/v1/workers/{id}/terminals` | `{"agent_type"}` | Starts a new parallel agent |
| `POST /api/v1/terminal-sessions/{id}/restart` | `{"agent_type"}` | Ends that session and starts `agent_type` in the same slot and directory. The same agent restarts it. Works on the last ended session of a slot too, to start it again |
| `POST /api/v1/terminal-sessions/{id}/end` | — | Ends that session |

All answer 202 `{"request_id"}`: sent, not done. The browser sees the
result in the 5 s sessions poll. Errors:

| Status | `error` | When |
|---|---|---|
| 404 | `not_found` | Unknown or another account's worker or session |
| 409 | `worker_offline` | No live connection |
| 409 | `not_supported` | The hello lacked `parallel_terminals` (update the worker) |
| 409 | `busy` | A pending request for that slot, or a pending new slot |
| 409 | `limit_reached` | Live sessions ≥ `max_terminal_sessions` (new slot only) |
| 409 | `not_live` | `end` on an ended session; `restart` on an ended session that is not its slot's latest |
| 422 | `unknown_agent` / `agent_not_installed` | Against the adapter list and `capabilities.agents` |

The worker can still refuse (limits and `PATH` checked there too); its
refusal is kept with the pending request and shown on
`GET /api/v1/workers/{id}` as `terminal_requests`, a read-only list built
from memory: pending requests, and refusals for 5 minutes:

```json
[{"request_id": "treq_...", "kind": "start" | "restart" | "end", "agent_type": "codex",
  "session_id": "tsess_...", "state": "pending" | "refused",
  "reason": "not_installed", "detail": "codex was not found on PATH", "at": "..."}]
```

**Sessions list.** `TerminalSession` in the API gains derived, read-only
`slot` (`"main"` or `"parallel"`) and `branch` (`ro/<suffix>` for parallel
slots, empty for main), computed from `tmux_name`. Nothing new is stored.

**Ledger** (new types, no new tables):

- `terminal_session.start_requested`, subject worker: `account_id`,
  `request_id`, `agent_type`, `tmux_name` (empty for a new slot),
  `replaces_session_id`. The record of who started or changed an agent.
- `terminal_session.end_requested`, subject the session: `account_id`,
  `request_id`.
- `terminal_session.command_refused`, subject worker: `request_id`,
  `reason`.
- `terminal_session.started` gains `start_request_id` when set;
  `terminal_session.exited` gains `reason: "replaced"` as above.

### 4.8 Browser (Gemini or Codex)

- **Tabs over the terminal**, one per live session: agent icon and label,
  the branch for parallel slots (`Codex · ro/k3f9`), and the activity dot
  from that session's status. The main slot's tab is first and reads
  "main". Selecting a tab mounts that session's terminal (already keyed by
  session id); the others keep running on the worker.
- **"+ Agent"** after the tabs: a menu of Claude Code, Codex and OpenCode.
  Agents not in `capabilities.agents` are disabled ("Not installed on this
  machine", link to `/install#agents`). Disabled with a reason at the limit,
  when the worker is offline, or without `parallel_terminals` ("Update this
  worker to run agents in parallel"). No confirmation: nothing is lost. The
  new tab appears in "Starting…" until the poll shows it.
- **A tab's menu:** "Change agent ▸", "Restart", "End". Change and Restart
  confirm:
  > Switch this tab to OpenCode? The current Claude Code conversation and
  > its terminal history end. The files in `ro/k3f9` stay, including
  > uncommitted changes. To carry context over, ask the agent to write a
  > handoff note first.

  "End" confirms with: "The worktree and branch `ro/k3f9` stay on the
  machine." (For main: "Files in `~/ro-workspace` stay.")
- **Ended slots:** the main slot's empty state offers "Start <last agent>"
  and the agent menu. Ended parallel sessions are listed in the Sessions
  tab with "Start again here" (restart on the ended session).
- **Pending and refused:** from `terminal_requests`; a refusal shows inline
  over the terminal with its `detail`.
- **Activity tab:** "Codex started on ro/k3f9 by you", "Agent changed to
  OpenCode", "Ended", and refusals.

### 4.9 Failure cases

| Case | Result |
|---|---|
| Worker offline after the 202, before acting | Nothing changes; the request expires after 30 s |
| Worker offline after ending the old agent | The new session runs; the next announce carries `replaces_session_id`; the old row ends then |
| Old agent ignores SIGHUP | tmux has destroyed the pane, so the process is orphaned until it exits; the new session is not blocked |
| The new agent exits at once (not signed in) | Reported `EXITED`; the tab offers "Start again". Signing in stays a terminal task |
| Two tabs click at once | One 202, the other 409 `busy` |
| The browser's session is stale | Worker refuses `REASON_STALE`; the poll already shows the current one |
| Reboot | `ro-main` starts again (§4.3); parallel slots end; worktrees stay |
| Worktree directory removed by hand | Restarting that slot recreates it if the branch is gone, or fails `REASON_FAILED` naming the existing branch, which is never reset |
| Older worker | Hello lacks the feature: 409 `not_supported`; it runs `ro-main` as today |
| Older control plane | Welcome lacks the feature: the worker runs `ro-main` only and re-attaches nothing else; parallel tmux sessions keep running until a new control plane arrives |

### 4.10 The installer

`install.sh` keeps writing `RO_AGENT` and restarting the worker; with §4.2
a re-run no longer breaks a running `ro-main`. It prints "Running agents
keep their agent; the new one applies to the next main session" and, when
the control plane supports it, "Start more agents from the dashboard". It
gains `RO_MAX_TERMINALS` in `worker.env` with the default commented.

## 5. How this leads to orchestration

Each parallel slot is an agent working on its own branch in its own
worktree. That is the shape the long-term model needs (`execution-model.md`:
Project > Objective > WorkUnit > AgentRun):

- **Today (this design):** the owner is the orchestrator. They start
  agents, give each a part of the task in its tab, and merge the branches.
- **Next:** a slot can be started with a first prompt and a label naming
  its part of the goal; the dashboard shows each branch's diff against the
  main checkout, and merges one with a button. Both need their own design;
  the label needs a column, so state-model approval first.
- **Later:** an Objective is split into WorkUnits, each dispatched as a
  supervised run (structured, budgeted, ACP) or, for agents without ACP,
  as a parallel slot. The branches converge through review. Supervised runs
  already use the same worktree-per-execution layout, so both paths meet
  at "a branch per piece of work".

## 6. Out of scope

- Carrying a conversation between agents; context crosses through files
  (`AGENTS.md`, handoff notes, commits).
- Agents in parallel sharing one directory.
- Removing worktrees or branches from the dashboard (the owner runs
  `git worktree remove` for now), merging branches, and diff views.
- Labels or first prompts for slots (§5 "Next").
- Restarting agents automatically when they exit, or after a reboot for
  parallel slots.
- Queuing commands for an offline worker; typing into an agent to end it.
- Several workspaces (repositories) per worker.

## 7. Tasks

Backend, Claude Code, one PR each:

- [ ] P1 Protocol: the messages and fields in §4.5, the
      `parallel_terminals` feature constant; `task generate`; `buf
      breaking` clean.
- [ ] P2 Worker, tmux registry: `@ro_agent`/`@ro_dir` on creation, listing
      and re-attaching `ro-*` sessions, announcing what tmux records;
      `main-agent.json`; installed agents by `LookPath`. Tests on a private
      tmux socket, under race.
- [ ] P3 Worker, `session.Manager`: several runtimes, routing by tmux name
      and session id, start/restart/end, worktrees, `RO_MAX_TERMINALS`,
      refusals, unconfirmed `replaces_session_id`; the hello lists the
      feature and `max_terminal_sessions`. Race-clean tests with the fake
      backend and with tmux.
- [ ] P4 Control plane: `Ensure` with `replaces_session_id`; `tmux_name` in
      `SessionAssigned`; gateway routing of the commands and refusals;
      pending requests; the welcome lists the feature; events.
- [ ] P5 API: the three routes, `terminal_requests`, `slot`/`branch` on
      `TerminalSession`, OpenAPI, `@ro/api-client`; handler tests.
- [ ] P6 End-to-end: two agents in parallel with a viewer on each; change
      one agent while the other streams; end one; a refusal; a disconnect
      between kill and announce; worker restart re-attaching both.
- [ ] P7 Installer messages and `RO_MAX_TERMINALS` (§4.10);
      `docs/install.md` "Running agents in parallel".

UI, Gemini or Codex, after P5:

- [ ] P8 Tabs, "+ Agent", the tab menu with its confirmations, pending and
      refused states, ended slots, Activity lines. Playwright with a mocked
      API: start a second agent and switch tabs; change an agent; end one;
      uninstalled agent disabled; limit, offline and `not_supported`
      states; a 409 inline; 390 px with three tabs and no horizontal
      scroll.
