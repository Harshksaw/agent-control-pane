# Parallel agents on one worker — Design

Date: 2026-10-18. Decision: D-035 (revised twice the same day). Backend by
Claude Code; UI by Gemini or Codex (D-017).

## 1. Goal

The long-term aim is orchestrating several agents towards one goal. It is
reached in steps; this version does two things the owner asked for:

1. **Choose the folder.** Start an agent in a chosen project folder on the
   machine, so it runs with that project's context: its `AGENTS.md` /
   `CLAUDE.md`, files and git history.
2. **Run agents at the same time.** Several agents (Claude Code, Codex,
   OpenCode) run in parallel on one worker, each in its own browser tab
   with its own live terminal: for example Claude Code in `shop-api` and
   Codex in `website`.

In each tab the owner can also change the agent or the folder, restart an
agent that exited, or end it. All without SSH, editing `worker.env`, or
re-joining.

**One agent per folder** in this version (owner's choice): a second agent
in a folder where one runs, or in a folder inside it or around it, is
refused. Two agents on one project through git worktrees is the next
version (§6).

## 2. What exists, and what is missing

Already there:

- **The data model.** At most one *live* `TerminalSession` per
  `(worker_id, tmux_name)`, so several tmux names give several live
  sessions on one worker. `workspace_dir` is already stored per session.
- **The browser stream** is per session id; the viewer hub keys by session
  id; the workspace page already remounts the terminal by session id.

Missing (from reading the code, 18 Oct):

1. **The worker runs exactly one session**: one tmux name
   (`RO_TMUX_SESSION`, default `ro-main`), one agent (`RO_AGENT`) and one
   folder (`RO_WORKSPACE_DIR`), all fixed at start. `session.Runtime` is
   the connection's only session hook.
2. **`SessionAssigned` does not say which announce it answers**, so the
   worker could not match replies with several announces in flight.
3. **An agent that exits stays gone** until `ro-worker` restarts.
4. **Changing the agent needs SSH**, and changing `RO_AGENT` under a live
   `ro-main` makes the worker announce an agent it is not running, which the
   control plane refuses (`REFUSAL_AGENT_MISMATCH`).
5. **Status and announce frames can reorder**: `SessionAnnounce` goes on
   the worker's control queue, `SessionStatus` on the data queue.
6. **`capabilities.agents` lists every adapter the binary knows**, not the
   installed ones, though the proto documents it as "installed".

## 3. Rules this design keeps

- Nothing parses terminal output, and nothing is typed into an agent on the
  owner's behalf. Ending an agent is a signal (tmux `kill-session` →
  SIGHUP).
- Terminal output is never stored. An ended agent's scrollback is gone; the
  UI says so before ending one.
- A `TerminalSession` row's `agent_type` and `workspace_dir` never change.
  Changing a tab's agent or folder ends one row and creates the next.
- Protobuf changes are additive. A worker or control plane without the new
  feature behaves exactly as today: one session, `ro-main`.
- No new table and no new column. The project list is held in memory.
- The control plane never queues work for an offline worker; it refuses.
- Ending an agent never deletes or changes files.

## 4. Design

### 4.1 Slots

A worker's terminal sessions are **slots**, each a tmux session running one
agent in one folder:

| Slot | tmux name | Folder at first start |
|---|---|---|
| main | `ro-main` (`RO_TMUX_SESSION`) | `RO_WORKSPACE_DIR`, or the browser's last choice (§4.4) |
| extra | `ro-` + 4 random base-32 characters, e.g. `ro-k3f9` | the folder chosen in the browser |

- The main slot starts with the worker, as today. Extra slots start only
  from the browser.
- `RO_MAX_TERMINALS` (default 4, main included) bounds the slots: each agent
  costs memory and model quota.
- **One agent per folder:** a folder may not equal, contain, or be inside a
  folder where another live slot runs. Compared after resolving symlinks.

### 4.2 Folders: the projects root

`RO_PROJECTS_DIR` (default: the home directory of the user running the
worker) is the root the browser may choose folders under.
`RO_WORKSPACE_DIR` is always allowed, inside the root or not.

**Checking a folder** (on the worker, for every start): expand a leading
`~/`; require an absolute path; `filepath.Clean`; `EvalSymlinks`; it must be
a directory, and inside the resolved root (or be the resolved
`RO_WORKSPACE_DIR`). The resolved path is what the slot records and
announces.

**The project list** shown in the browser: the worker walks the root to
depth 2 and lists directories, skipping hidden ones and `node_modules`, not
descending into a git repository (a directory with `.git`), at most 200
entries, git repositories marked. `RO_WORKSPACE_DIR` is always listed. It
sends the list in `ProjectsReport` after each welcome and again every 60 s
when it changed. The control plane keeps the latest list in memory for
online workers only. The browser also accepts a typed path; the worker
checks it like any other.

Bounding to a root guards against typos (`/`, `/etc`) more than against
the agent, which can read anything its user can.

### 4.3 tmux is the registry

Each tmux session the worker creates carries two user options, set in the
same command sequence as `new-session`:

```text
@ro_agent   codex
@ro_dir     /home/ro-agent/projects/website
```

On start, the worker lists its sessions
(`tmux list-sessions -F '#{session_name}\t#{@ro_agent}\t#{@ro_dir}'`) and
re-attaches every `ro-*` session that has `@ro_agent`, announcing the agent
and folder **tmux records**, not its configuration. A worker restart or a
self-update (D-033) rejoins every running agent. After a reboot tmux is
empty: the main slot starts again (§4.4); extra slots do not.

`ro-main` without `@ro_agent` was created by an older worker: the worker
announces the configured agent and folder and does not set the options,
since it cannot know what runs. The mismatch refusal still catches a wrong
guess. This also makes an `RO_AGENT` edit or an installer re-run safe: the
new agent applies to the next main session.

### 4.4 What the main slot starts

When `ro-main` does not exist, the worker starts:

1. the browser's last choice for the main slot, kept in the state
   directory as `main-slot.json`:
   `{"agent": "codex", "dir": "/home/ro-agent/projects/website",
   "set_at": "...", "env_agent": "claude-code", "env_dir": "/home/ro-agent/ro-workspace"}`,
   if `RO_AGENT` and `RO_WORKSPACE_DIR` still equal `env_agent` and
   `env_dir` and the folder still passes §4.2;
2. otherwise `RO_AGENT` in `RO_WORKSPACE_DIR`, and the file is deleted.

The newest explicit choice wins: a browser choice survives a reboot, and a
later `worker.env` edit replaces it. Written 0600 by atomic rename after the
new session started; an unreadable file is logged and ignored.

### 4.5 Installed agents

`capabilities.agents` lists the adapters whose program `exec.LookPath`
finds when the hello is built, plus every agent running in a slot. The
control plane already stores capabilities and returns them as
`Worker.capabilities.agents`. A start checks `LookPath` again in any case.

### 4.6 Protocol (additive, `orchestrator.worker.v1`)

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
ProjectsReport projects_report = 14;

// Starts an agent in a slot. Sent only on a connection where both the
// hello and the welcome list "parallel_terminals".
message SessionStart {
  string request_id = 1;
  string agent_type = 2;
  // Empty: a new extra slot, named by the worker. Otherwise an existing
  // slot's tmux name: end its session (if live) and start this one there.
  string tmux_name = 3;
  // The session the browser saw live in that slot. Must match the slot's
  // current session, or the start is refused as stale. Empty if none.
  string replaces_session_id = 4;
  // The folder, absolute or "~/...". Empty: the slot's current folder
  // (required for a new slot).
  string directory = 5;
}

// Ends a slot's live session. Files are not touched.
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
    REASON_UNKNOWN_AGENT = 1;    // not an adapter this binary knows
    REASON_NOT_INSTALLED = 2;    // LookPath failed
    REASON_STALE = 3;            // the session named is not the slot's current one
    REASON_BUSY = 4;             // that slot is already starting or ending
    REASON_LIMIT = 5;            // RO_MAX_TERMINALS reached
    REASON_BAD_DIRECTORY = 6;    // missing, not a directory, or outside RO_PROJECTS_DIR
    REASON_FOLDER_IN_USE = 7;    // another live slot's folder equals, contains or is inside it
    REASON_FAILED = 8;           // tmux failed; detail says how
  }
}

// The folders the browser may offer (§4.2). Sent after each welcome that
// lists "parallel_terminals", and when the list changes.
message ProjectsReport {
  string root = 1;               // resolved RO_PROJECTS_DIR
  repeated Project projects = 2;
  bool truncated = 3;            // more than 200 found
  message Project {
    string path = 1;             // absolute, resolved
    bool git = 2;
  }
}
```

Feature string: `parallel_terminals`, in the hello's and the welcome's
features. Without it on both sides the worker runs `ro-main` only.

The worker names new slots itself, so a retried request cannot collide
with a name the control plane guessed; the name reaches the control plane
in the announce, with `start_request_id`.

`replaces_session_id` closes gap 5: the control plane ends the replaced row
and creates the new one in one transaction, whatever order the old
session's `EXITED` status arrives in. A late `EXITED` for an ended row is
already ignored (`RecordExit`).

### 4.7 The worker

`session.Runtime` stays the runtime of **one** slot, with two additions: it
can be told to end (kill its tmux session, report `EXITED` once), and it no
longer owns the connection hooks. A new `session.Manager` implements
`connection.Hooks`:

- **Connected:** announces every slot without an assigned session,
  including a `replaces_session_id` not yet confirmed; sends
  `ProjectsReport`.
- **SessionAssigned:** routed by `tmux_name` (from an older control plane,
  to the main slot).
- **SessionAttach / Input / Resize:** routed by `session_id`.
- **SessionStart:**
  1. Check, before changing anything: adapter known and on `PATH`; slot not
     busy; `replaces_session_id` matches the slot's current session; a new
     slot within `RO_MAX_TERMINALS`; the folder passes §4.2 and is not in
     use by another live slot (the slot being replaced does not count).
     Refuse otherwise.
  2. If the slot has a live session: stop routing input to it, kill its
     tmux session, and let its runtime report `EXITED`.
  3. Start the new runtime (tmux with `@ro_agent`, `@ro_dir`), in the
     folder.
  4. For the main slot, write `main-slot.json`.
  5. Announce with `replaces_session_id` and `start_request_id`.
  If step 3 fails, refuse with `REASON_FAILED`; the slot is empty and can
  be started again.
- **SessionEnd:** kill that slot's tmux session; its runtime reports
  `EXITED`. An extra slot then disappears; the main slot stays empty until
  started.
- **Close:** detaches every runtime; tmux keeps every agent running.

If the connection drops mid-start, the new session still runs; the next
connection's announce carries the unconfirmed `replaces_session_id`, so the
old row still ends.

### 4.8 Control plane

**Announce.** `terminals.Service.Ensure` in its transaction: if
`replaces_session_id` names a live row of this worker and tmux name, end it
and append `terminal_session.exited` with `{"reason": "replaced"}`; then
create the new row. Anything else in that field is ignored and the
mismatch rule applies. `SessionAssigned` echoes `tmux_name`.

**Commands** go through the gateway to the worker's live connection.
Pending requests are kept in memory per worker for 30 s: at most one per
slot and one new slot at a time. They answer 409 to a double click and tie
a refusal to its request; a control plane restart forgets them, harmlessly.
`ProjectsReport` is kept in memory per connection and dropped when it ends.

**API** (owner-only, like every worker route):

| Route | Body | Does |
|---|---|---|
| `POST /api/v1/workers/{id}/terminals` | `{"agent_type", "directory"}` | Starts a new agent in a new tab |
| `POST /api/v1/sessions/{id}/restart` | `{"agent_type", "directory"?}` | Ends that session and starts `agent_type` in the same slot, in `directory` or the same folder. The same agent and folder restarts it. Also starts again a slot's last ended session |
| `POST /api/v1/sessions/{id}/end` | — | Ends that session |

All answer 202 `{"request": TerminalRequest}`: sent, not done. Errors are
problem details with a `code` member (an additive field on `Problem`). The browser sees the
result in the 5 s sessions poll. Errors:

| Status | `code` | When |
|---|---|---|
| 404 | `not_found` | Unknown or another account's worker or session |
| 409 | `worker_offline` | No live connection |
| 409 | `not_supported` | The hello lacked `parallel_terminals` (update the worker) |
| 409 | `busy` | A pending request for that slot, or a pending new slot |
| 409 | `limit_reached` | Live sessions ≥ `max_terminal_sessions` (new slot only) |
| 409 | `folder_in_use` | A live session's `workspace_dir` equals, contains or is inside `directory` (checked on the stored paths; the worker checks again after resolving) |
| 409 | `not_live` | `end` on an ended session; `restart` on an ended session that is not its slot's latest |
| 422 | `agent_not_installed` | Not in the worker's `capabilities.agents`. The control plane does not import the worker's adapter list, so an unknown name is also "not installed"; the worker refuses an unknown adapter with `REASON_UNKNOWN_AGENT` |
| 422 | `invalid_directory` | Empty, or neither absolute nor `~/` |

The worker's refusals are kept with the pending request and shown on
`GET /api/v1/workers/{id}` as `terminal_requests`, built from memory:
pending requests, and refusals for 5 minutes:

```json
[{"request_id": "treq_...", "kind": "start" | "restart" | "end", "agent_type": "codex",
  "directory": "~/projects/website", "session_id": "tsess_...",
  "state": "pending" | "refused", "reason": "folder_in_use",
  "detail": "Claude Code is already running in /home/ro-agent/projects/website", "at": "..."}]
```

`GET /api/v1/workers/{id}` also returns `projects`
(`{"root", "items": [{"path", "git"}], "truncated"}`) while the worker is
online, else `null`, and `max_terminal_sessions` (null unless online with
parallel terminals). `TerminalSession` gains `workspace_dir` (stored
already) and a derived, read-only `slot` (`"main"` or `"extra"`, from
`tmux_name`). The session routes sit under `/api/v1/sessions/`, beside the
existing stream route.

**Ledger** (new types, no new tables):

- `terminal_session.start_requested`, subject worker: `account_id`,
  `request_id`, `agent_type`, `directory`, `tmux_name` (empty for a new
  slot), `replaces_session_id`. The record of who started or changed an
  agent, where.
- `terminal_session.end_requested`, subject the session: `account_id`,
  `request_id`.
- `terminal_session.command_refused`, subject worker: `request_id`,
  `reason`.
- `terminal_session.started` gains `start_request_id` when set;
  `terminal_session.exited` gains `reason: "replaced"` as above.

### 4.9 Browser (Gemini or Codex)

- **Tabs over the terminal**, one per live session: agent icon and label,
  the folder's last path segment (`Codex · website`, full path in the
  tooltip), and the activity dot from that session's status. Main is
  first. Selecting a tab mounts that session's terminal; the others keep
  running on the worker.
- **"+ Agent"** after the tabs opens a small dialog: agent (Claude Code,
  Codex, OpenCode; those not in `capabilities.agents` disabled, "Not
  installed on this machine", link to `/install#agents`) and folder (a
  searchable list from `projects`, git repositories first, folders with a
  live agent disabled and named, plus "Type a path…"). "Start". No
  confirmation: nothing is lost. The new tab shows "Starting…" until the
  poll shows it. Disabled with a reason at the limit, when offline, or
  without `parallel_terminals` ("Update this worker to run agents in
  parallel").
- **A tab's menu:** "Change agent ▸", "Change folder…", "Restart", "End".
  Change and Restart confirm:
  > Switch this tab to Codex? The current Claude Code conversation and its
  > terminal history end. Files in `~/projects/website`, including
  > uncommitted changes, stay. To carry context over, ask the agent to write
  > a handoff note first.

  "End" confirms: "Files in `~/projects/website` stay."
- **Ended slots:** the main slot's empty state offers "Start <last agent>
  in <last folder>" and the dialog. Ended sessions are listed in the
  Sessions tab with "Start again".
- **Pending and refused:** from `terminal_requests`; a refusal shows inline
  over the terminal with its `detail`.
- **Activity tab:** "Codex started in website by you", "Agent changed to
  OpenCode", "Ended", and refusals.

### 4.10 Failure cases

| Case | Result |
|---|---|
| Worker offline after the 202, before acting | Nothing changes; the request expires after 30 s |
| Worker offline after ending the old agent | The new session runs; the next announce carries `replaces_session_id`; the old row ends then |
| Old agent ignores SIGHUP | tmux has destroyed the pane, so the process is orphaned until it exits; the new session is not blocked |
| The new agent exits at once (not signed in) | Reported `EXITED`; the tab offers "Start again". Signing in stays a terminal task |
| Two tabs click at once | One 202, the other 409 `busy` |
| The browser's session is stale | Worker refuses `REASON_STALE`; the poll already shows the current one |
| Folder deleted or moved since the list was sent | Worker refuses `REASON_BAD_DIRECTORY` |
| Folder is a symlink into another slot's folder | Caught by the worker's resolved-path check (`REASON_FOLDER_IN_USE`) |
| Reboot | `ro-main` starts again (§4.4); extra slots end |
| Older worker | Hello lacks the feature: 409 `not_supported`; it runs `ro-main` as today |
| Older control plane | Welcome lacks the feature: the worker runs `ro-main` only; extra tmux sessions keep running until a new control plane arrives |

### 4.11 The installer

`install.sh` keeps writing `RO_AGENT` and restarting the worker; with §4.3
a re-run no longer breaks a running `ro-main`. It prints "Running agents
keep their agent; the new one applies to the next main session" and, when
the control plane supports it, "Start more agents from the dashboard". It
adds `RO_PROJECTS_DIR` and `RO_MAX_TERMINALS` to `worker.env`, commented,
with their defaults.

## 5. Out of scope for this version

- Two agents on one project at once (next version, §6).
- Carrying a conversation between agents; context crosses through files
  (`AGENTS.md`, handoff notes, commits).
- Creating, cloning or deleting folders from the dashboard.
- Labels or first prompts for tabs.
- Restarting agents automatically when they exit, or extra slots after a
  reboot.
- Queuing commands for an offline worker; typing into an agent to end it.

## 6. Next steps towards orchestration

Each a design of its own, in this order unless the owner reorders:

1. **Two agents on one project:** "+ Agent" on a folder in use offers a git
   worktree of it, on branch `ro/<slot>`, kept when the agent ends
   (`internal/worker/git.AddWorktree`, already used by supervised runs).
   This was the owner's choice for sharing a project (18 Oct).
2. **Tasks per tab:** start an agent with a first prompt and a label naming
   its part of the goal (a column: state-model approval first); see each
   branch's diff; merge with a button.
3. **Goals:** an Objective is split into WorkUnits, each dispatched as a
   supervised run (structured, budgeted, ACP) or, for agents without ACP,
   as a terminal slot. Branches converge through review
   (`execution-model.md`: Project > Objective > WorkUnit > AgentRun).

## 7. Tasks

Backend, Claude Code, one PR each:

- [x] P1 Protocol: the messages and fields in §4.6, the
      `parallel_terminals` feature constant; `task generate`; `buf
      breaking` clean.
- [x] P2 Worker, tmux registry and folders: `@ro_agent`/`@ro_dir` on
      creation, listing and re-attaching `ro-*` sessions, announcing what
      tmux records; `main-slot.json`; installed agents by `LookPath`;
      folder checking and the project walk (§4.2). Tests on a private tmux
      socket and temp trees with symlinks, under race.
- [x] P3 Worker, `session.Manager`: several runtimes, routing by tmux name
      and session id, start/restart/end, one agent per folder,
      `RO_MAX_TERMINALS`, refusals, unconfirmed `replaces_session_id`,
      `ProjectsReport`; the hello lists the feature and
      `max_terminal_sessions`. Race-clean tests with the fake backend and
      with tmux.
- [x] P4 Control plane: `Ensure` with `replaces_session_id`; `tmux_name` in
      `SessionAssigned`; gateway routing of the commands, refusals and
      project reports; pending requests; the welcome lists the feature;
      events.
- [x] P5 API: the three routes, `terminal_requests`, `projects`, `slot`,
      OpenAPI, `@ro/api-client`; handler tests.
- [x] P6 End-to-end: two agents in two folders with a viewer on each;
      change one agent's folder while the other streams; a refused second
      agent in a busy folder; end one; a disconnect between kill and
      announce; worker restart re-attaching both.
- [x] P7 Installer (§4.11); `docs/install.md` "Running several agents".

UI, Gemini or Codex, after P5:

- [x] P8 Tabs, the "+ Agent" dialog with the folder picker, the tab menu
      and its confirmations, pending and refused states, ended slots,
      Activity lines. Playwright with a mocked API: start a second agent in
      another folder and switch tabs; a busy folder disabled; a typed path
      refused inline; change an agent; end one; uninstalled agent disabled;
      limit, offline and `not_supported` states; 390 px with three tabs and
      no horizontal scroll. Built by Claude Code (D-037). Choices beyond
      the text above: the tab strip is hidden in focus mode (leave it to
      switch tabs); a request the worker has not answered after 40 s shows
      as "no answer"; a refusal dismissed in a browser stays dismissed
      there; an extra tab whose agent exited by itself stays, with Start
      again and Close, while one ended from the page closes; the folder
      list puts free folders before taken ones within each group; the
      Activity lines come from the sessions and `terminal_requests` until
      the ledger timeline has an API (B4). The tab menu is a new `Menu` in
      `@ro/ui`, with no new dependency.
