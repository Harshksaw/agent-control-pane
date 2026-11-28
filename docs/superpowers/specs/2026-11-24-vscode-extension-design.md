# VS Code extension — Design

Date: 2026-11-24. Decision: D-088 (the owner chose a VS Code extension and
its four features on 24 Nov; the questions in §10 are still open). Built by
Claude Code (D-017, D-081).

## 1. Goal

The cockpit is a web dashboard today. The owner wants it inside VS Code too,
where people who run coding agents already work, with four features:

1. **Live agent status:** which agents run, sit idle or wait for input, on
   every worker, with quota and usage, without opening the dashboard.
2. **Approvals on the go:** a supervised run that needs an answer shows up
   as a VS Code notification and can be approved or denied there, with its
   diff in VS Code's own diff editor.
3. **Start and hand off work:** start an agent on a worker and folder, open
   its terminal as a VS Code terminal, and send the current selection or
   a task into a running session or a new supervised run.
4. **Parallel orchestration:** give one task to several agents at once and
   watch them side by side. This is the long-term vision
   (`2026-10-18-parallel-agents-design.md` §6).

The extension is a second client of the same public API. It adds no
component and does not talk to Postgres or to workers directly.

## 2. What exists, and what is missing

Already there (read 24 Nov):

- **Bearer sign-in.** Every `/api/v1` route takes `Authorization: Bearer
  rols_…`, the 30-day login session token the `ro` CLI keeps
  (`go/cmd/ro/auth.go`, `api/middleware.go` `sessionToken`). A Bearer
  request is exempt from the Origin check (`checkOrigin`).
- **The terminal stream.** `GET /api/v1/sessions/{id}/stream` is a WebSocket
  behind `requireLiveSession`, so it takes the Bearer header too. Its
  Origin check (`websocket.Accept` with `RO_WEB_ORIGINS`) lets a request
  with no `Origin` header through, which is what Node sends. The frame
  format is in `terminals/wire.go`, mirrored by
  `apps/web/lib/terminal-wire.ts`, which imports nothing.
- **Everything the four features read or write:** `listWorkers`,
  `listWorkerSessions`, `startTerminal`, session restart and end,
  `listFiles` (the folder picker), `createRun`, `listRunEvents`,
  `getRunDiff`, `listPendingApprovals`, `decideApproval`, all typed in
  `@ro/api-client`.

Missing:

1. **The extension itself:** a package, a build and a way to install it.
2. **A sign-in that doesn't ask for the password inside VS Code.** The CLI
   asks for email and password. Browser sign-in needs a new API (§4.2,
   phase E5).
3. **A server-side group of runs.** Nothing ties several runs to one goal;
   `Objective` and `WorkUnit` have no table (`state-model.md`). Fan-out
   in this design groups runs inside the extension only (§4.7) until an
   Objective design is approved.

## 3. Rules this design keeps

- **The terminal is bytes end to end.** The extension decodes output as
  UTF-8 for VS Code's terminal (as xterm.js does in the browser) and never
  parses it. "Send selection" writes input bytes; nothing records them
  except the byte count the control plane already counts.
- **Diffs are never stored** (D-068.4). The diff editor reads from a
  virtual document held in memory; nothing goes to disk.
- **Agent-neutral names.** Views say "agent" and show `agent_type`.
- **No new table.** Phases E1 to E4 change no server code at all.
- **The token stays on the person's machine.** It is kept in VS Code's
  `SecretStorage` (the OS keychain), never in settings or workspace state,
  and sent only to the server that issued it (the CLI's rule).

## 4. Design

### 4.1 Package and build

- `apps/vscode`, a pnpm workspace member next to `apps/web`, TypeScript.
  esbuild bundles it into one `dist/extension.js`, because
  `@ro/api-client` exports TypeScript source.
- `terminal-wire.ts` moves from `apps/web/lib` into `@ro/protocol`, so the
  dashboard and the extension decode frames with one module. Its contract
  fixtures (`tests/contract/fixtures/terminal/v1`) test it there.
- `extensionKind: ["ui"]`: the extension runs on the person's own machine
  even when the window is connected over Remote-SSH, so the token never
  lands on a remote host.
- WebSocket: the `ws` package (Node has no WebSocket client that takes
  headers on VS Code's minimum version).
- Tests: Vitest for the logic (wire, polling, tree building, fan-out),
  `@vscode/test-electron` for a smoke test that activates the extension.
  They run in CI's TypeScript check, through `task test:web`.

### 4.2 Sign-in

- **E1:** the command "Run Control: Sign In" asks for the server URL
  (default `https://cockpit.harshsaw.ca`), the email and the password, and
  calls `POST /api/v1/auth/login` with a Bearer reply, as the CLI does.
  "Sign Out" calls `logout` and deletes the secret.
- **E5:** browser sign-in. The extension opens
  `<server>/connect/client?code=…`; the signed-in person approves it in
  the dashboard; the extension polls and receives a token. This reuses the
  worker connect flow's shape (`/api/v1/workers/connect`, D-029) but
  issues a login session, not a worker credential, so it needs its own
  routes and a decision. It is the reason E5 is separate.

### 4.3 Live agent status (E1)

- **Activity Bar container "Run Control"** with three views: Fleet,
  Approvals, Runs.
- **Fleet:** worker → its sessions. A worker row shows name, online or
  offline, and the agent count; its tooltip shows the usage and quota
  windows the cards show (#209). A session row shows `agent_type`, the
  folder, and its state (running, idle, waiting, exited) with the
  last-output time from the same `lib/time.ts` rules (moved to a shared
  package alongside the wire module if it imports nothing from the web).
- **Status bar item:** "3 running · 1 approval". Clicking it focuses
  Approvals when there are any, else Fleet.
- **Polling:** the dashboard's rule (D-086): `listWorkers` and one
  `listWorkerSessions` per online worker every 5 s, only while the VS Code
  window is focused; every 60 s while it isn't, so the status bar and
  notifications stay roughly current. No new push endpoint.

### 4.4 Terminals and starting agents (E2)

- **Open a session** (click a session row): a VS Code terminal backed by a
  `Pseudoterminal`. It opens the stream with the Bearer header, sends the
  resize frame first, writes snapshot and output bytes through a streaming
  `TextDecoder`, sends typed input as input frames and resizes as resize
  frames. The offline frame shows a one-line notice and keeps the
  terminal; status frames update the tree.
- **Start agent…** (Fleet title bar, or a worker's context menu): quick
  picks for worker, folder (from `listFiles` on the projects root, with
  "Browse…" into subfolders) and agent type (the worker's installed
  agents), then `startTerminal`. The new session is opened as a terminal
  when it appears in `listWorkerSessions`; a refusal from the worker
  shows as an error notification.
- Restart and End on a session's context menu, with VS Code's modal
  confirmation for End.

### 4.5 Approvals and runs (E3)

- **Approvals view:** `listPendingApprovals`, oldest first, each row with
  its run's task and what it asks. Approve and Deny inline buttons call
  `decideApproval`.
- **Notifications:** a new pending approval raises a VS Code notification
  with Approve, Deny and Show. Each approval notifies once per window.
  A setting turns this off.
- **Runs view:** the signed-in account's runs with state; a run opens its
  timeline (from `listRunEvents`, followed with `next_cursor` while it
  runs) in a read-only webview or output channel. "Show diff" opens each
  changed file in the diff editor through a `ro-run:` virtual document
  provider that reads `getRunDiff` and keeps the result in memory only.
- Supervised runs are off unless the control plane sets
  `RO_MANAGED_RUNS` (D-062) and need Claude Code or Codex (ACP). The views
  say so instead of showing an empty list with no reason.

### 4.6 Hand off (E4)

- **Send selection to agent:** from the editor context menu, pick a
  running session; the selection is sent as input bytes, prefixed with
  `path:line` relative to the workspace folder so the agent knows where
  it came from. It is not submitted (no Enter), so the person reviews it
  in the terminal first. Files from the local machine are not copied to
  the worker: the agent works on the worker's copy of the project.
- **New run from selection or task:** a quick input for the task, prefilled
  with the selection, then worker, folder and agent; calls `createRun`
  and focuses the run.

### 4.7 Fan-out (E6, the first step towards orchestration)

- **"Fan out task…":** one task, then a multi-select of targets (worker
  and folder pairs, and the agent for each). The extension calls
  `createRun` once per target and opens a "Fan-out" view that lists the
  runs side by side with state and approval counts, and a split editor of
  their diffs when they finish.
- **The group lives in the extension** (`globalState`, run ids and a
  label), not on the server. Another device does not see the group, only
  the runs. When an Objective design is approved (`state-model.md`), the
  group moves to the server and the extension reads it from there; the
  view does not change.
- Two targets in the same folder need the worktree step of the parallel
  agents design (§6.1); until then the picker refuses a folder already
  used in the same fan-out, as the worker would.

### 4.8 Failure cases

- **401:** the token expired or was signed out elsewhere. Views show
  "Signed out" with a Sign In button; the secret is deleted.
- **Control plane unreachable:** views keep the last data, greyed, with
  the time it was read; polling backs off to 30 s.
- **Worker offline while a terminal is open:** the offline frame's
  notice; the terminal re-attaches when the worker returns, as the
  browser does (the bridge re-attaches registered viewers).
- **A server older than the extension:** a 404 on a route the extension
  needs hides that feature with "needs a newer control plane".

## 5. Distribution

A `.vsix` built by the TypeScript check and attached to each `v*` release
by `ro-release`, plus "Install the VS Code extension" in the in-app
install guide. Publishing to the Visual Studio Marketplace and Open VSX
needs a publisher account the owner holds (§10, question 2).

## 6. Phases (one PR each)

| Phase | What | Server change |
|---|---|---|
| E1 | Package, sign-in by password, Fleet view, status bar, polling; wire module moved to `@ro/protocol` | none |
| E2 | Terminals over the stream, Start agent, Restart, End | none |
| E3 | Approvals view and notifications, Runs view, diff editor | none |
| E4 | Send selection, New run from selection | none |
| E5 | Browser sign-in | new routes, decision |
| E6 | Fan-out with a local group | none (an Objective design later) |

E1 to E4 can ship without touching Go, so they need no worker release.

## 7. Out of scope for this version

- Editing files on the worker from VS Code (Remote-SSH already does this;
  the file browser stays read-only, D-047).
- A webview copy of the dashboard.
- Push from the control plane (Server-Sent Events or a WebSocket for
  fleet changes). Polling is enough at one person's scale; revisit with
  the problem reports (D-087) if notifications feel slow.
- JetBrains, Cursor-specific or browser extensions. Cursor and VSCodium
  install a `.vsix` as VS Code does, so they come for free from Open VSX.

## 8. Testing

- Unit: the wire module against the Go fixtures; tree building from
  recorded API replies; polling stops while unfocused; fan-out refuses a
  repeated folder.
- Integration: a test control plane from the Go test harness (as the
  dashboard's browser tests use), the extension signed in by password,
  a session opened, bytes round-tripped through the Pseudoterminal.
- Manual before each phase merges: against `cockpit.harshsaw.ca` with a
  real worker.

## 9. Risks

- **A 30-day token on the laptop.** Same as the CLI. The OS keychain
  holds it; "Sign Out" revokes it on the server.
- **Polling cost:** one more client polling every 5 s while focused.
  At one person's fleet this is a handful of requests a second at most.
- **VS Code API churn:** `Pseudoterminal` and `SecretStorage` have been
  stable since 2020; the minimum engine is the one a year back.

## 10. Questions for the owner

1. **Sign-in for E1:** is password sign-in (as the CLI) acceptable until
   E5, or should E5 come first?
2. **Marketplace:** publish to the VS Code Marketplace and Open VSX
   (needs a publisher account you create), or only a `.vsix` from
   releases for now?
3. **Name:** "Run Control" in VS Code, as the public product name (D-044,
   `2026-10-22-run-control-brand-design.md`)?
4. **Fan-out before the Objective design:** is a group kept only in the
   extension acceptable, or should E6 wait for the server-side Objective?
