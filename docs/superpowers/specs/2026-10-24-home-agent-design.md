# Home agent — Design

Date: 2026-10-24. Decision: D-046. Backend and UI by Claude Code (D-037).
Status: v1 built (H0–H7, #136–#145; Linux only). The delegation tools are
not built. Originally a proposal: it comes after P8 and the file browser (D-047), and reuses
the file browser's git helpers.

## 1. Goal

Today Run Control is a remote control: the owner picks a machine, a folder
and an agent, then types. The owner asked for "a main brain that can
navigate for the user". The Home agent is that, built from the owner's own
agent:

- "What is going on across my projects?" It lists every project with its
  branch, uncommitted changes and last commit, and which agents run where.
- "Where is the payment webhook handled?" It reads and searches across the
  projects itself.
- "Open Codex on website." A new tab appears in the dashboard.
- Later, once supervised runs exist: "Fix the footer on website and the
  flaky test in shop-api." It starts two supervised runs, follows them and
  reports what each changed and cost.

Fear it kills: "I will come back and not know what happened", across every
project at once. With delegation, also "It will break something": tasks run
supervised, each on its own worktree and branch.

## 2. What exists

- Slots (D-035): tmux sessions, each running one agent in one folder, with
  `@ro_agent` and `@ro_dir`; start, restart and end from the browser through
  the control plane (`terminals/commands.go`); one agent per folder, checked
  on the worker (`session/manager.go`) and the control plane.
- The projects root and its list (`internal/worker/projects`).
- Adapters (`internal/worker/agents`) that name a program with no arguments.
- No local socket on the worker and no MCP code. `golang.org/x/sys` is
  already an indirect dependency.
- Installed here, 24 Oct: Claude Code 2.1.310 has `--mcp-config <json>` and
  `--append-system-prompt`. Codex 0.163.0 takes `-c key=value` overrides,
  including `mcp_servers.<name>.*`. OpenCode 2.0.32 shows no per-launch
  config flag.
- **H0, 30 Oct** (`docs/research/2026-10-30-home-agent-h0-spike.md`; Claude
  Code 2.1.314, codex-cli 0.165.0, OpenCode 2.0.32): all three load the Home
  tools and brief per launch, keep the owner's MCP servers, and start the
  server as a descendant of the pane process. OpenCode's way is
  `--standalone` with `OPENCODE_CONFIG_CONTENT`.

## 3. Rules this design keeps

- **Nothing is typed into an agent on the owner's behalf.** The Home agent
  never types into another tab. A task with a prompt goes through a
  supervised run, which takes it as a structured ACP message.
- **Nothing parses terminal output.** The Home agent never sees another
  tab's screen. It sees run events, git state, files, and what the worker
  knows about its slots.
- **The Home agent acts through the owner's checks.** Every action goes
  through the control plane: ownership, the agent limit, one agent per
  folder, installed agents. Each is recorded as made by the Home agent. It
  cannot raise a limit.
- **Ending an agent needs the owner's click.** Opening one does not: nothing
  is lost, and the new tab waits for a human.
- Additive protobuf only. No new table: requests and confirmations are
  held in memory, and the ledger records them.

## 4. Design

### 4.1 The Home slot

- **One per worker**, in tmux session `ro-home`, with `@ro_agent`, `@ro_dir`
  and `@ro_role home`. It is started from the dashboard ("Start Home"),
  never by itself. Like an extra slot, it survives a worker restart, not a
  reboot.
- **Agent:** Claude Code, Codex or OpenCode: H0 confirmed all three load
  the Home tools per launch (§4.2).
- **Folder:** always the resolved projects root. The tab menu offers "Change
  agent", "Restart" and "End", not "Change folder".
- **Counts towards `RO_MAX_TERMINALS`:** it costs memory and quota like any
  agent.
- **Its tmux name, `ro-home`, also fits the extra slots' pattern** (`ro-` and
  four letters). So a new extra slot is never given it. A `ro-home` session
  without `@ro_role home`, which an older worker could have named by chance,
  stays an extra slot, and Home is refused while it runs (H2a).
- **Exempt from one agent per folder.** The root contains every project, so
  the overlap check skips any pair that includes the Home slot, in both
  directions: on the worker (`manager.go`) and on the control plane
  (`commands.go`). The exemption is keyed on the role, and it holds only
  while the Home slot's folder is the projects root.
- **Docs:** set `RO_PROJECTS_DIR` to a projects folder (for example
  `~/projects`), not the home directory, so Home does not start among
  `~/.ssh` and other dotfiles.

### 4.2 How the agent gets its tools and its brief

Adapters gain an optional interface:

```go
// HomeLauncher is implemented by adapters that can run as the Home agent.
type HomeLauncher interface {
	// HomeCommand is AgentCommand plus what loads the Home tools and brief:
	// the program, its arguments, and NAME=value environment variables.
	HomeCommand(h HomeLaunch) (prog string, args, env []string, err error)
}

type HomeLaunch struct {
	Worker    string // absolute path of the running ro-worker binary
	Brief     string // the Home brief (embedded, about 1.5 KiB)
	BriefFile string // <state dir>/home-brief.md, for OpenCode
}
```

The server is named `run_control` in all three agents (`agents.HomeServer`),
so the brief names one server. tmux runs the program with its arguments as
given, with no shell, so only Codex's TOML values need quoting. No argument may
end in `;`: tmux would end the command there (H2a checks every Home argument).

- **Claude Code:** `claude --mcp-config '{"mcpServers":{"run_control":
  {"command":"<Worker>","args":["mcp","--state-dir","<StateDir>"]}}}'
  --append-system-prompt '<Brief>'`.
- **Codex:** `codex -c check_for_update_on_startup=false -c
  'mcp_servers.run_control.command="<Worker>"' -c
  'mcp_servers.run_control.args=["mcp","--state-dir","<StateDir>"]' -c
  'developer_instructions="<Brief>"'`
  (H0; not `base_instructions`, which replaces Codex's own prompt). Without the
  update check off, Codex's "Update available" prompt holds the MCP server back
  until someone answers it (H0 addendum; checked off in H2a, 30 Oct). Values
  are TOML, so the brief is a TOML basic string with escapes. Overrides put
  Codex in embedded mode: the tab runs its own Codex process, not the shared
  background server.
- **OpenCode:** `opencode --standalone`, with
  `OPENCODE_CONFIG_CONTENT='{"mcp":{"run_control":{"type":"local","command":["<Worker>","mcp","--state-dir","<StateDir>"],"enabled":true}},"instructions":["<brief file>"]}'`
  in the slot's environment (H0). Without `--standalone` the shared
  background service ignores the variable. `instructions` takes file paths,
  so the worker writes the brief 0600 as `<state dir>/home-brief.md`. The
  variable's config is merged with the owner's, not swapped for it.
- **The owner's own MCP servers and settings stay loaded**
  (no `--strict-mcp-config`): it is the owner's agent. H0 saw them load
  beside the Home server in all three.
- **The brief** (`internal/worker/home/brief.md`, embedded) says it is the
  Home agent of this machine; names the projects root, the `run_control`
  server and each of its tools (H0: Claude Code defers MCP tools behind a
  search when many servers load, and OpenCode reaches them through its
  `execute` tool); and
  tells it to:
  - work across projects by reading;
  - hand edits out (open an agent there, later start a run) rather than
    edit project files itself;
  - give the owner a reason when it asks to end an agent.

  The MCP server's `instructions` repeat a short version.
- No token travels in arguments or the environment: the server finds the
  Home socket and token in the worker's state directory (§4.4). The state
  directory itself is an argument, `--state-dir` (H2b): the tab's
  environment need not hold the worker's `RO_WORKER_STATE_DIR` (tmux gives
  a session its server's environment), and an agent may not pass its
  environment on to its MCP servers. The worker binary's path, the state
  directory and the brief file's path are not secrets.

### 4.3 `ro-worker mcp`

A stdio MCP server, a subcommand of the same binary:
`ro-worker mcp --state-dir <dir>` (package `internal/worker/hometools`). It
uses the official Go SDK (`github.com/modelcontextprotocol/go-sdk` v1.8.0,
pinned in H2b). It keeps no state: each tool call is one connection to the
Home socket, and the answer is returned as the tool's result, structured,
or as the tool's error in words. If the socket or token is missing, or the
worker runs no Home agent, every tool answers "the Home tab is not running
on this worker". It answers `server/discover`, which Claude Code sends
before `initialize`, with "method not found", as H0's stand-in did, and the
session goes on (tested).

### 4.4 The Home socket

`<state dir>/home.sock`: the daemon listens on it for as long as it runs,
on Linux only (below). While no Home agent runs, a same-user peer is told
"the Home tab is not running on this worker" and nothing else; check 2
cannot pass without a Home pane. (Written 24 Oct as created at each Home
start and removed at its end. H2b listens throughout instead: the checks
are the same, and the worker need not follow an agent that exits by
itself.) The state directory is 0700 and the socket 0600. Each connection
passes three checks, or is closed:

1. **Same user:** `SO_PEERCRED`'s uid is the worker's.
2. **Inside the Home tab:** the peer's pid descends from the Home pane's
   process (tmux `#{pane_pid}`), found by walking parents in
   `/proc/<pid>/stat`. A process that left the tree (double fork, reparented)
   is refused: the check fails closed.
3. **The current Home token:** 32 random bytes, written 0600 as
   `<state dir>/home-token` and renewed each time the Home slot starts. The
   server sends it first; it is compared in constant time. A worker restart
   keeps it, so a running Home agent's server goes on working.

Each connection carries one call as newline-delimited JSON: `{"token"}`,
then `{"tool","args"}`, answered by `{"result"|"error"}`. It runs between
two copies of the same binary, so it is internal and is not part of the
protobuf contract.

**Linux only, for now.** `SO_PEERCRED` and `/proc` are Linux's. On other
platforms the worker does not listen, runs no Home slot and does not list
`home_agent` in its hello, so the dashboard does not offer Home there. H5's
wording must fit both an older worker and one that cannot run Home. macOS (`LOCAL_PEERCRED`, `LOCAL_PEERPID` and `kern.proc`) is a
follow-up.

**What this does not stop.** These checks stop other tabs' agents and
supervised runs from using the Home tools by accident, or casually. They do
not stop a determined process of the same user, which can type into
`ro-home` through tmux (D-045's limits). The real boundary between agents of
one user is #41-2 (a separate agent user). The docs say so.

### 4.5 Tools, v1

| Tool | Answers | Served by |
|---|---|---|
| `list_projects` | Each project under the root: path, git or not, branch, uncommitted change count, ahead/behind, last commit (hash, subject, time), the agent running there if any | The worker: the project walk, the file browser's git helpers, the slots |
| `list_agents` | Live tabs on this worker: session id, agent, folder, slot (`main` / `extra` / `home`), activity, started | The worker's slots |
| `open_agent` `{folder, agent}` | `pending` with a request id, or a refusal with its reason | The control plane (§4.6) |
| `end_agent` `{session_id, reason}` | `awaiting_owner` with a request id, or a refusal | The control plane, then the owner |
| `request_status` `{request_id}` | `pending`, `awaiting_owner`, `done` (with the session id), `refused`, `denied` or `expired` | The control plane |

Commit subjects are repository data, not terminal output, as in the
dashboard spec (§9). There are no file tools: the agent reads files itself.

### 4.6 Through the control plane

Protocol (additive, `orchestrator.worker.v1`, feature `home_agent` in the
hello and the welcome):

```proto
// SessionStart, new field
SessionRole role = 6;        // SESSION_ROLE_HOME starts the Home slot
// SessionAnnounce, new field
SessionRole role = 6;

enum SessionRole {
  SESSION_ROLE_UNSPECIFIED = 0;  // main or extra, by tmux name, as today
  SESSION_ROLE_HOME = 1;
}

// WorkerMessage
HomeCommand home_command = 19;
// ControlPlaneMessage
HomeCommandResult home_command_result = 18;

message HomeCommand {
  string request_id = 1;     // made by the worker
  string home_session_id = 2;
  oneof kind {
    OpenAgent open = 3;
    EndAgent end = 4;
    string status_of = 5;    // a request_id
  }
}

message OpenAgent {
  string agent_type = 1;
  string directory = 2;      // absolute or "~/..."
}

message EndAgent {
  string session_id = 1;
  string reason = 2;         // shown to the owner; at most 200 characters
}

message HomeCommandResult {
  string request_id = 1;
  State state = 2;
  string reason = 3;         // the D-035 error code when refused
  string detail = 4;
  string session_id = 5;     // when done
  enum State {
    STATE_UNSPECIFIED = 0;
    STATE_PENDING = 1;
    STATE_AWAITING_OWNER = 2;
    STATE_DONE = 3;
    STATE_REFUSED = 4;
    STATE_DENIED = 5;
    STATE_EXPIRED = 6;
  }
}
```

(Written 24 Oct with 16 in both envelopes. By H1, 30 Oct, 15–18 were taken:
the file browser's, D-047; update control's, D-056; usage's, D-053; and
worker restart's, D-057. H1 took the next free numbers.)

- **Who may ask:** only the worker's live session with role home
  (`HomeCommand.home_session_id`). Anything else is `refused` with `stale`.
  The role is stored on the session (D-059, `terminal_sessions.role`),
  accepted only under the tmux name `ro-home` and only where both sides
  listed `home_agent`.
- **open:** handled exactly as the owner's `POST /workers/{id}/terminals`
  (`Commands`: limit, busy, installed agent, one agent per folder), then
  SessionStart to the worker. The worker's request id is the request's id,
  so it becomes the new session's `start_request_id`. It is `done` when the
  announce carries it.
- **end:** a confirmation for the owner, held in memory for 5 minutes and
  shown in `terminal_requests` with state `awaiting_owner` and the Home
  agent's reason (trimmed, cut to 200 characters; an empty one is
  `refused` with `invalid`). **Allow** sends SessionEnd; **Deny** or expiry
  answers `denied` or `expired`. If the agent ends before the owner
  answers, the end is `done`.
- **Refusals** use the worker's D-035 codes: `not_found`, `offline`,
  `not_supported`, `busy`, `limit`, `folder_in_use`, `stale`,
  `not_installed`, `bad_directory`, plus `invalid`, `failed` and, for a
  start the worker never reported within 30 seconds, `no_answer`.
- **request_status:** answered from memory. What became of a request is
  kept an hour, at most 64 per worker; after that, or after a control plane
  restart, it is `refused` with `unknown`.
- **Limits:** at most one Home open being carried out and one end waiting
  for the owner at a time per worker, and at most 10 opens and ends a minute
  (`request_status` is not counted). Over that, `refused` with `busy`.
- **Ledger** (new types, no tables):
  - `terminal_session.start_requested` and `end_requested` gain
    `requested_by: "home"` and `home_session_id`; an end also gains the
    `reason`, and a start of the Home slot `role: "home"`;
  - `terminal_session.end_confirmed` and `end_declined` record the owner's
    answer. Expiry is not an answer: it is logged, not recorded.

### 4.7 API and browser

- `POST /api/v1/workers/{id}/terminals` accepts `"role": "home"`. The
  directory is ignored, and a second Home answers 409 `home_exists`. A
  worker whose connection did not list `home_agent` answers 409
  `not_supported`. Restarting the Home tab in another folder is 422
  `home_folder`.
- `POST /api/v1/terminal-requests/{id}/allow` and `/deny` answer an
  `awaiting_owner` request. Owner-only: another account's request is 404.
  Allow answers 202 with the request, now `pending`; deny answers 200 with
  it `denied`. A request that was answered, expired, or whose agent ended
  first is 409 `not_awaiting` for the hour the control plane remembers it,
  then 404.
- `TerminalSession.slot` gains `"home"`. `terminal_requests` entries gain
  `requested_by` (`owner` or `home`) and `end_reason`, the Home agent's
  reason: `reason` already holds the worker's refusal code. The worker
  read model gains `home_agent`, whether its connection can run a Home tab
  (null while offline), so the browser offers "Start Home" only there.
- **Browser:**
  - **Tabs:** the Home tab is pinned first, as "Home · Claude Code" with a
    house icon. When there is none, the tab bar offers "Start Home", with a
    one-line explanation.
  - **End requests:** a banner over the workspace asks: "Home wants to end
    Codex · website: '<reason>'", with **End it** and **Keep**.
  - **Labels:** tabs and Activity lines opened by Home say "by Home".

### 4.8 Later: delegation (v2)

After supervised runs (A7–A10), the credential boundary (#41-2) and A0:

- `start_run` `{folder, task, agent, limits}`: a supervised run, recorded
  with `requested_by: "home"`. By default each one waits for the owner's
  click, like `end_agent`; a setting may later allow runs under the
  account's limits.
- `run_status`, `run_result` (outcome, stop reason, usage, approvals asked,
  diff summary) and `cancel_run`.

Goals and their pieces (Objective → WorkUnit) wait for `state-model.md`.

## 5. Failure cases

| Case | Result |
|---|---|
| Worker offline from the control plane | `open_agent` and `end_agent` answer "Run Control is unreachable; nothing was started or ended"; the read tools still answer |
| The Home agent exits | Its MCP server goes with it (H0 addendum); a call from anywhere else answers "not running" |
| Home restarted | A new token; the old server's connection is refused |
| The owner never answers an end request | `expired` after 5 minutes; nothing ends |
| A second Home | 409 `home_exists` |
| Another tab's agent runs `ro-worker mcp` | Refused: not inside the Home pane's process tree |
| Older worker or control plane | No `home_agent` feature: "Update this worker to use Home" |

## 6. Out of scope for v1

- A Home agent for every machine of the account at once.
- Typing into tabs, or reading their output.
- File tools; the agent has its own.
- Starting Home automatically, or after a reboot.
- Delegation (§4.8) and stored goals.

## 7. Tasks

- [x] **H0 Spike** (needs the owner's go-ahead: it spends model quota).
      Done 30 Oct at the owner's go-ahead:
      `docs/research/2026-10-30-home-agent-h0-spike.md`.
      Launch Claude Code and Codex in a tmux slot with §4.2's arguments.
      Record the versions, and confirm:
      - the tools appear and the brief is honoured;
      - the owner's own MCP servers still load;
      - the stdio server is a descendant of the pane process (so check 2
        holds);
      - which Codex key carries the brief.

      Look for a per-launch OpenCode config.
- [x] **H1 Protocol:** §4.6's messages and fields, the `home_agent`
      feature; `task generate`; `buf breaking` clean. Done 30 Oct, with golden
      fixtures that Go writes and Python and TypeScript decode.
- [x] **H2 Worker,** in two parts:
      - [x] **H2a,** the Home slot: the role and `@ro_role`; a fixed folder;
            the exemption; adoption after a restart; announced and started
            only where the welcome lists `home_agent`; and `HomeLauncher` for
            Claude Code, Codex and OpenCode (H0), with the embedded brief.
      - [x] **H2b,** the tools:
            - the socket with its three checks;
            - `ro-worker mcp` with the five tools;
            - Home commands over the connection;
            - `home_agent` in the hello.

            Done 31 Oct. Changes from this spec, written into §4.2-§4.4: the
            server takes `--state-dir`; the socket listens while the worker
            runs; Linux only. A live check, with no model call: Claude Code
            2.1.316, codex-cli 0.165.0 and OpenCode 2.0.32, launched with the
            Home arguments in a folder they trust, each started
            `ro-worker mcp` below its pane, in H0's three shapes. In a
            folder they do not yet trust, Claude Code and Codex first ask,
            and load the tools once the owner answers (for H7).

      Tests, under race: a non-descendant peer, a wrong or stale token,
      the exemption in both directions, adapter arguments (a brief holding
      `"`, `'`, `\` and newlines survives TOML and shell quoting),
      `server/discover` before `initialize` (Claude Code sends it),
      `list_projects` on temp git repositories.
- [x] **H3 Control plane:** Home commands through `Commands`, owner
      confirmations in memory with expiry, the ledger fields, `role` in
      `Ensure` (`slot: home`), one Home per worker.
      Done 31 Oct, as §4.6 now says: the role is a column (D-059); the
      gateway lists `home_agent` wherever it lists parallel terminals;
      `Commands.StartHome` and `Commands.Answer` are ready for H4's routes.
      Left to H4: `slot: "home"` in the API. `terminal_requests` already has
      a `reason` (the worker's refusal code), so the Home agent's reason
      needs another name there, such as `end_reason`.
- [x] **H4 API:** `role` on start, allow and deny, the new
      `terminal_requests` fields, OpenAPI, `@ro/api-client`. Handler tests
      for ownership, `home_exists`, `not_awaiting` and expiry.
      Done 1 Nov, as §4.7 now says: the reason is `end_reason`, the worker
      read model gains `home_agent`, and deny answers 200. `apps/web` only
      follows the contract's types (test fixtures, and `AgentTab.slot` is
      `TerminalSession["slot"]`); the Home tab is H5's. For H5: a tab opened
      by Home can be labelled while its request is in `terminal_requests`
      (`requested_by`, then the session's `start_request_id`); after a
      reload nothing in the API says so, since the ledger is not served.
- [x] **H5 Browser:** the Home tab, "Start Home", the end-request banner,
      "by Home" labels and Activity lines. Playwright with a mocked API,
      including 390 px.
      Done 1 Nov (`apps/web/tests/test_home_ui.py`):
      - **Start Home** is offered only where the worker read model says
        `home_agent: true` and no Home tab shows. It opens a dialog to
        choose the agent: Claude Code, Codex or OpenCode.
      - **Tabs:** a Home tab that exits by itself stays, like an extra one,
        with Start again. Its menu has no folder to change.
      - **Folders:** the Home tab never makes a folder look taken.
      - **"by Home"** comes from the start requests this browser has seen
        Home make, kept in local storage like dismissed refusals. Another
        browser, or one opened after the request was done, shows the agent
        as the owner's.
      - **Activity** also shows "Home asks to end …" while an end waits,
        and ", asked by Home" on Home's refusals.
- [x] **H6 End-to-end:** a scripted MCP client plays the Home agent with no
      model: list, open, end with allow, end with deny, end expired.
      Done 1 Nov (`go/internal/e2e/home_test.go`): the real control plane
      and worker in one process, with fake terminals. The owner starts Home
      through the API; the client, the SDK's own, runs the Home tools'
      server as its child (the test binary again, as the agent runs
      `ro-worker mcp`), so the socket's three checks run for real against
      the Home pane, which is the test's process. Besides the five cases it
      checks a second Home (409 `home_exists`), `folder_in_use` on an open,
      `not_awaiting` after deny and after expiry, the new session's
      `start_request_id`, and the ledger: start requested by Home, end
      declined and confirmed, and nothing recorded for an expiry. Two hooks
      for tests: `daemon.Config.HomeWorker` turns Home on over fake
      terminals, and `app.Config.TerminalClock` moves the 5-minute wait on.
- [x] **H7 Docs:** "The Home agent" in `docs/install.md`: what it can do,
      `RO_PROJECTS_DIR` advice, §4.4's limits, and that Codex's Home tab
      runs in embedded mode and OpenCode's on a private server (H0).
      Done 1 Nov: "The Home agent" in `docs/install.md`, after "Running
      several agents", which now points to it for `RO_PROJECTS_DIR`. It also
      covers the trust prompt on a first start (H2b), the end request's
      5 minutes, the rate limits, and where "by Home" comes from (H5).
