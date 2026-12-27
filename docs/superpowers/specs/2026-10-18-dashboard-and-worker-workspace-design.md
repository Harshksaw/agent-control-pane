# Dashboard and Worker Workspace — Design

Status (updated 27 Nov): U12 (#208) and U13 (#213) are built too. Updated 16 Nov: Phase 1 (U1–U7), U14, U18, rename and icons (§12),
and tags and notes (§13, N1–N3; its two Activity lines wait for a worker
timeline API) are built; U11–U13, U15–U17 are not. Originally: **proposed** (18 Oct 2026), at the owner's request ("revamp the
dashboard, give each worker a workspace, better visibility"). Phase 1 needs
no backend change and can start now. Phase 2 is API work inside Claude
Code's area (D-017) and adds no table. Phase 3 needs the owner's yes (§9).
Builds on: D-029 (hosted service), the Phase 1 terminal design, and the
supervised-runs design (its review page is Phase 4 here).

## 1. Goal

Today a signed-in user gets one page: a system-status panel and one
terminal, the first live session of the first worker it finds. With two
machines you cannot pick one. With one machine you cannot tell, without
opening it, whether the agent is working, idle, exited or unreachable, or
what happened while you were away.

After this:

1. **Fleet dashboard** (`/`): every worker at a glance: online or offline,
   which agent, and whether that agent is **working**, **idle** or
   **exited**, with how long ago it last did something.
2. **Worker workspace** (`/workers/{id}`): one page per machine, with its
   terminal, its facts, its sessions, and a timeline of what happened on it
   (connects, disconnects with the reason, agent started and exited, when
   someone typed).
3. Later: what the agent changed in the workspace (Phase 3) and supervised
   runs (Phase 4).

**Which fear it kills** (`docs/product.md`):
- *"It is wedged and I cannot tell"*: working/idle/exited/offline on every
  card, with the time since the last output.
- *"I will come back and not know what happened"*: the activity timeline
  now, the workspace changes in Phase 3.
- *"I cannot stop it"*: revoke from the workspace now, stopping a run in
  Phase 4.

## 2. Rules this design keeps

- Nothing parses agent terminal output. "Working" and "idle" come from the
  **time of the last output byte** the worker already reports
  (`SessionStatus.last_output_unix_ms`), never from what the bytes say.
- Terminal input is never shown or stored. The timeline shows that input
  was sent and how many bytes, which is what the ledger has.
- No new table. Activity state is derived and kept in memory, like worker
  liveness. History comes from the existing `events` and `worker_sessions`
  tables.
- Agent-neutral: the UI shows `agent_type` through one label map (§6.4), so
  a new adapter such as `opencode` (D-030) needs only one line in the UI.

## 3. Information architecture

```text
/                        Fleet dashboard (signed in) or the landing page
/workers/{id}            Worker workspace: Terminal tab (default)
/workers/{id}?tab=activity   Activity timeline
/workers/{id}?tab=sessions   Terminal sessions, live and ended
/workers/{id}?tab=details    Machine facts, connection history, revoke
/install, /connect, /signup, /login   unchanged
```

Tabs are a query parameter, not routes, so the terminal stays mounted when
switching tabs on a wide screen (§5.3). The existing `SessionTerminal`
becomes the Terminal tab; nothing about the stream changes.

**App shell** (every signed-in page): a top bar with the product name
(link to `/`), a worker switcher (a dropdown of workers with status dots;
`⌘K`/`Ctrl-K` opens it), "+ Add worker", and the account menu (email,
sign out). The system-status panel moves into the account menu as
"Service status", because it describes the service, not the user's fleet.

## 4. Fleet dashboard (`/`)

```text
┌──────────────────────────────────────────────────────────────────────┐
│ Remote Orchestrator    [▾ my-vps ●]               [+ Add worker] [me]│
├──────────────────────────────────────────────────────────────────────┤
│  3 workers · 2 online · 1 agent working            filter: [all ▾]   │
│                                                                      │
│ ┌─────────────────────┐ ┌─────────────────────┐ ┌─────────────────┐ │
│ │ ● my-vps     online │ │ ● laptop     online │ │ ○ gpu-box offline│ │
│ │ Claude Code         │ │ OpenCode            │ │ Codex            │ │
│ │ ◉ working · 4s ago  │ │ ◌ idle · 23 min     │ │ last seen 2h ago │ │
│ │ linux/arm64 v0.2.1  │ │ darwin/arm64 v0.2.1 │ │ heartbeat timeout│ │
│ │ [Open workspace →]  │ │ [Open workspace →]  │ │ [Details →]      │ │
│ └─────────────────────┘ └─────────────────────┘ └─────────────────┘ │
└──────────────────────────────────────────────────────────────────────┘
```

**Summary line:** worker count, how many online, how many agents working.
Filter: all, online, offline.

**Worker card**, one per worker, sorted online first, then by display name.

| Element | Source (Phase 1) | Source (Phase 2) |
|---|---|---|
| Name, status dot | `Worker.display_name`, `Worker.status` | same |
| Agent label | live session's `agent_type` from `listWorkerSessions` | `Worker.terminal.agent_type` (B2) |
| Activity: working / idle / exited | not available, so show "running" or "exited" from `TerminalSession.status` | `Worker.terminal.last_output_at` (B1), see §6.2 |
| OS/arch, version | `Worker.os`, `architecture`, `worker_version` | same |
| Offline line | "last seen" from `session.last_heartbeat_at`, reason from `session.end_reason` | same |
| Action | "Open workspace" → `/workers/{id}` | same |

**Empty state** (no workers): the one install command from the D-029
handoff (page 4), with a copy button, and "waiting for your machine…"
that polls and turns into the card when the worker appears.

**Refresh:** poll `listWorkers` every 5 s while the tab is visible
(`document.visibilityState`), and stop when hidden. In Phase 1, also poll
`listWorkerSessions` per online worker. That is N+1 calls, which is fine for
the handful of workers an account has; B2 removes it.

## 5. Worker workspace (`/workers/{id}`)

```text
┌──────────────────────────────────────────────────────────────────────┐
│ ← Fleet   my-vps ● online   Claude Code ◉ working · 4s               │
│ [Terminal] [Activity] [Sessions] [Details]                           │
├───────────────────────────────────────────────┬──────────────────────┤
│                                               │ Machine              │
│   (terminal: the existing TerminalView,       │ linux/arm64 · 4 CPU  │
│    stream, reconnect and fullscreen as        │ ro-worker v0.2.1     │
│    today)                                     │ connected 3h 12m     │
│                                               │                      │
│                                               │ Recent activity      │
│                                               │ 10:41 input 12 bytes │
│                                               │ 10:02 agent started  │
│                                               │ 09:58 connected      │
│                                               │ [All activity →]     │
└───────────────────────────────────────────────┴──────────────────────┘
```

### 5.1 Header
Back link, name and status dot, agent label and activity state (§6.2),
updated by the same 5 s poll. On the Terminal tab, the stream's own status
frames update the activity state in real time; they already arrive there.

### 5.2 Tabs

- **Terminal** (default): the live session's terminal. With no live
  session: "No agent session is running on this machine" and the last
  ended session's exit time. Offline worker: the terminal is replaced by
  the offline panel (last seen, end reason in words, §6.3, and "the agent
  keeps running in tmux on the machine; this reconnects by itself").
- **Activity**: the timeline (§6.5), newest first, 50 per page, "Load
  more". Phase 1 shows a placeholder line ("Activity history arrives with
  B4"); it is not built against made-up data.
- **Sessions**: table of `listWorkerSessions`: agent, tmux name, started,
  ended or "running", duration. Only the live one has "Open".
- **Details**: machine facts (`os`, `architecture`, `worker_version`,
  `capabilities.cpu_count`, `memory_bytes` when non-zero, supported agents,
  first seen, id with a copy button), connection history (B3; Phase 1
  shows only the current `session`), and a danger zone with **Revoke this
  worker** (`POST /api/v1/workers/{id}/revoke`, exists today) behind a
  confirmation dialog that says the machine must be joined again.

### 5.3 Layout
At 1024 px and wider, the right rail (Machine, Recent activity: the last 5
events) sits beside the terminal on the Terminal tab. Narrower, the rail is
hidden and the tabs carry everything. The terminal keeps its fullscreen
button.

### 5.4 Errors
A 404 from `getWorker` (not yours or does not exist) shows "This worker
does not exist or is not yours" with a link to `/`, never a different
message for the two cases (the API deliberately cannot tell them apart).

## 6. Shared definitions

### 6.1 Worker status
`online` or `offline`, from the API as today. Never computed in the UI.

### 6.2 Agent activity state
For the worker's live terminal session:

| State | Rule | Shown as |
|---|---|---|
| working | `last_output_at` within the last **10 s** | filled dot, pulsing, "working · 4s ago" |
| idle | `last_output_at` older than 10 s, or null | hollow dot, "idle · 23 min" |
| exited | session `status = exited` | grey, "exited at 10:32" |
| unknown | worker offline | no dot, "last seen 2h ago" |

10 s is a UI constant in one place, `apps/web/lib/status.ts`; the
terminal's `ActivityDot` (`session-terminal.tsx`) moves its rule there so the
card, the header and the terminal agree. The worker reports status every
2 s while output arrives (`statusEvery`), so 10 s covers several reports.

### 6.3 End reasons in words
`closed_by_worker` "the worker stopped", `disconnected` "connection lost",
`heartbeat_timeout` "stopped responding", `superseded` "reconnected from
another process", `control_plane_restart` "the service restarted".

### 6.4 Agent labels
One map in the web app: `claude-code` → "Claude Code", `codex` → "Codex",
`opencode` → "OpenCode", `shell` → "Shell", anything else → the raw
`agent_type`. No icons or colours per vendor.

### 6.5 Activity timeline entries
From the ledger (B4). Only these types are shown; everything else is
skipped, so a new event type never leaks into the UI unreviewed:

| Event type | Line |
|---|---|
| `worker.joined` | Joined this account |
| `worker.registered` | First connected |
| `worker.session_opened` | Connected (protocol vN) |
| `worker.session_ended` | Disconnected: {reason in words} |
| `worker.credential_revoked` | Revoked |
| `worker.renamed` | Renamed to "{name}" (or "Name reset to the host name") |
| `worker.icon_changed` | Icon changed |
| `terminal_session.started` | {Agent} started in tmux `{tmux_name}` |
| `terminal_session.exited` | {Agent} exited |
| `terminal_session.input_sent` | Input sent: {n} bytes (consecutive ones within 60 s collapse into one line: "Input sent ×7, 312 bytes") |

## 7. API additions (Phase 2, Claude Code)

All additive to `protocol/openapi/public/v1/openapi.yaml` and
`@ro/api-client`, with the usual ownership rule: another account's worker
is 404, the same as a missing one.

- **B1 · Terminal activity.** `TerminalSession` gains
  `last_output_at: string(date-time) | null`, present for live sessions.
  The control plane keeps the latest `SessionStatus` per live terminal
  session in memory (the bridge already receives every one) and forgets it
  when the session ends. Not stored, so it is null after a control-plane
  restart until the next status report.
- **B2 · Worker summary.** `Worker` gains `terminal: { id, agent_type,
  status, started_at, last_output_at } | null`, the live (else the newest)
  terminal session, so the dashboard needs one call. `listWorkers` fills it
  with one query, not one per worker.
- **B3 · Connection history.** `GET /api/v1/workers/{id}/connections?limit=20&before=<started_at>`
  returns `WorkerSession` rows, newest first. The table already exists and
  keeps its history on purpose (state model).
- **B4 · Activity.** `GET /api/v1/workers/{id}/activity?limit=50&before=<cursor>`
  returns `{ events: [{ id, type, at, subject_kind, subject_id, data }],
  next: cursor | null }`: ledger events whose subject is the worker or one
  of its terminal sessions, restricted to the allowlist in §6.5. `data` is
  built per type on the server from the payload (`bytes`, `end_reason`,
  `agent_type`, `tmux_name`); raw payloads are never passed through. The
  existing index `events_by_subject (subject_kind, subject_id, seq)` serves
  it; the cursor is `seq`. No migration.
- **B5 · Live updates (optional).** Polling is enough for v1. If it is not,
  `GET /api/v1/fleet/stream` (SSE) pushes worker status and terminal
  activity changes. Decide after Phase 2 is in use.

Each of B1–B4 is one PR with store, service, handler and contract tests,
then `task generate` for the client.

## 8. Phases and tasks

**Phase 1: UI only, against today's API (Gemini or Codex).** Branch
`ui/fleet-and-workspace`, base `main`.

- [x] U1 App shell: top bar, worker switcher, account menu with service
      status. The signed-in `/` uses it.
- [x] U2 `lib/agents.ts` label map (§6.4) and `lib/status.ts` helpers:
      activity state (§6.2) and end reasons (§6.3), with unit tests.
- [x] U3 Fleet dashboard: summary line, filter, cards, empty state with the
      install command, 5 s visible-only polling.
- [x] U4 `/workers/[id]`: header, tabs via `?tab=`, Terminal tab reusing
      `TerminalView`, offline panel, 404 page.
- [x] U5 Sessions and Details tabs, Revoke with a confirmation dialog.
- [x] U6 Right rail at ≥1024 px.
- [x] U7 Playwright: two workers render as two cards; a card opens its
      workspace; an offline worker shows its end reason; revoke asks first.

**Phase 1.5: top bar, sidebar and modular code (Gemini or Codex).** U11–U17,
see §11.

**Phase 2: API (Claude Code), then UI wiring (Gemini or Codex).**

- [ ] B1, B2 (one PR), then U8: cards and header show working/idle.
- [ ] B3, then U9: connection history in Details.
- [ ] B4, then U10: Activity tab and the rail's recent activity.

**Phase 3: needs the owner's yes (§9).** Workspace view and host vitals.

**Phase 4: supervised runs.** A Runs tab on the workspace and the review
page from the supervised-runs design §10, once A8 lands.

## 9. Phase 3 proposals (owner decides)

**P1 · Workspace view: what the agent changed.** The worker reports, on
request, the git state of each repository under `RO_WORKSPACE_DIR`: path,
branch, ahead/behind, number of changed files, last commit (hash, subject,
time). No file contents and no diffs in v1. It needs new worker protocol
messages (additive: `WorkspaceQuery`/`WorkspaceReport`) and a Workspace tab.
It kills "I will come back and not know what happened" for terminal
sessions, not only supervised runs.
*Recommendation: yes, after Phase 2.* It reads git metadata through `git`
commands on the worker, not terminal output, so the parsing rule holds.
Open point: whether commit subjects (written by the agent) may be shown;
they are repository data, not terminal output.

**P2 · Host vitals.** `WorkerHeartbeat` gains optional load average, memory
used and free disk on the workspace's filesystem (additive fields). Kept in
memory, shown on the card and in Details. It catches "the disk is full, so
the agent is wedged".
*Recommendation: yes, small*, but only after P1, since it kills a narrower
fear.

**P3 · Rename from the dashboard.** The display name comes from the
worker's hello (`RO_WORKER_DISPLAY_NAME` or the host name) on every
connect, so a name set in the browser would be overwritten. Either the
dashboard name wins (a nullable override column on `workers`: a schema
change needing state-model approval) or renaming stays on the machine.
*Recommendation: stay on the machine for now.*
**Decided 18 Oct (D-032): the dashboard name wins, with icons and random
names. Design in §12.**

## 10. Out of scope

Multiple terminal sessions per worker (one tmux session per worker stays,
Phase 1 design). Sharing a worker with another account. Metrics history or
charts. Notifications. Mobile-first layouts beyond the narrow-screen rule in
§5.3.

## 11. Phase 1.5: top bar and sidebar, a bigger workspace, modular UI code

Asked for by the owner on 18 Oct after seeing Phase 1 in a browser: "give
more space to the workspace, make other things collapsible if needed, a
sidebar, and modular UI code". Recorded as D-031. UI only (Gemini or
Codex); no API change. It fixes three problems found in the same review
(§11.4).

### 11.1 App shell: a top bar for status, a sidebar for management

Revised the same day after the owner's review: both bars stay, each with
its own job. The **top bar** answers "how is everything right now" (status
and numbers). The **sidebar** is where you manage things and go next
(workers, Add worker).

```text
┌───────────────────────────────────────────────────────────────────────────────┐
│ ☰ RO  Fleet / my-vps      ● 2/3 online  ◉ 1 running  ○ 1 offline   ⌘K  ● svc  me ▾│ top bar, 48 px
├───────────────┬───────────────────────────────────────────────────────────────┤
│ [+ Add worker]│ my-vps ● online · Claude Code ◌ idle   Terminal Activity Sessions…│
│               │ ┌────────────────────────────────────────────────┬──────────┐ │
│ WORKERS     3 │ │                                                │ Machine ▾│ │
│ ● my-vps   ◉ ⋯│ │              terminal                           │ Recent  ▾│ │
│ ● laptop   ◌ ⋯│ │                                                │       [»]│ │
│ ○ gpu-box    ⋯│ │                                                │          │ │
│ ───────────── │ └────────────────────────────────────────────────┴──────────┘ │
│ Install guide │                                                               │
│ «  collapse   │                                                               │
└───────────────┴───────────────────────────────────────────────────────────────┘
```

**Top bar** (48 px, full width, on every signed-in page). Fleet-wide only;
anything about one worker lives in the workspace header below it, so the
two never repeat each other.

- Left: the menu button (below 1024 px only), the product mark (link to
  `/`), and where you are: `Fleet` or `Fleet / my-vps`.
- **Fleet numbers**, from the shared `useWorkers` poll (no extra calls):
  `● 2/3 online · ◉ 1 running · ○ 1 offline`. Each number links to `/`
  with the matching filter (`?filter=online|offline`). "running" becomes
  "working" when B1 lands, using the §6.2 rule. A zero count is hidden,
  except online. This replaces the summary line on the fleet page; the
  fleet page keeps its filter and cards.
- **Service health dot** from `getSystemStatus`: green when every
  component is `ok`, amber when the context engine is unavailable, red
  when the database is. A popover lists the components and versions. It
  replaces "Service status" in the account menu. Polled every 30 s while
  the tab is visible.
- `⌘K` search (the existing worker switcher) and the account menu (email,
  Sign out).
- Below 1024 px: menu button, mark, one combined status dot (the worst of
  workers-offline and service health) with the numbers in its popover,
  and the account menu.

**Sidebar** (240 px, collapsible to 56 px), below the top bar:

- **+ Add worker**, the primary button, at the top.
- **Workers**, with a count: online first, then offline, each sorted by
  name. Each row: the worker's icon (§12), name, status and activity
  dots (§6.2); the current worker
  is highlighted. A `⋯` menu per row: Open terminal, Details, Copy ID,
  Rename (§12), Revoke (the same confirmation dialog as the Details tab).
- Footer: **Install guide** (`/install`) and the collapse button.
- **Collapsed** (56 px): the Add worker icon, status dots, tooltips with
  names. Toggle with the button or `⌘B`/`Ctrl-B`. The choice is kept in
  `localStorage` (a per-browser convenience; the page renders correctly
  without it, wrapped in try/catch). Default: expanded at ≥1280 px,
  collapsed from 1024 to 1279 px.
- **Below 1024 px:** no sidebar; the top bar's menu button opens it as a
  drawer (Radix Dialog, already in `@ro/ui`), which closes on navigation
  and on `Esc`.

**Only what works is shown.** No greyed-out "coming soon" entries in either
bar (`docs/product.md`, "Honesty is a feature" and "plugin sprawl"). Each
of these appears when its backend exists, and each kills one of the four
fears:

| Later item | Where | When | Fear |
|---|---|---|---|
| Approvals waiting (badge) | top bar; Approvals in the sidebar | Phase 4, supervised runs | break something I cannot undo |
| Runs in progress, budget used | top bar; Runs in the sidebar | Phase 4 | burn $300 overnight |
| Alerts: worker went offline, agent exited, disk full | top bar bell | after B4 (disk: P2) | wedged and I cannot tell |
| Workspaces (git view) | sidebar | Phase 3, P1 | come back and not know |
| Settings (account, later API tokens) | sidebar | when there is a setting | — |
| Worker update available | top bar | from v0.3.0 (U17) | — |

**Full width, every signed-in page** (revised 18 Oct at the owner's
request: "utilize more side space, width flexible, responsive"; D-034).
The top bar and the page area drop their `max-w-*` containers
(`max-w-7xl` in `app-shell.tsx` today) and use the full width with a
16 px gutter (24 px from 1024 px). Nothing about the layout assumes a
width:

- **Fleet grid:** `grid-template-columns: repeat(auto-fill, minmax(300px,
  1fr))`, so it is one column at 390 px, about four at 1440 px and more on
  a wide monitor, with no breakpoint list to keep up. Cards stretch to
  their column; their contents truncate, never overflow.
- **Workspace right rail:** `clamp(280px, 24vw, 420px)` wide when open, so
  it grows on a wide screen instead of leaving dead space beside the
  terminal, which takes the rest.
- **Reading widths stay narrow on purpose:** the empty fleet state, the
  fleet load-error state, the login, sign-up and connect cards, and the
  landing and `/install` text keep their `max-w-*`, because long lines are
  hard to read.
- Checked at 390, 768, 1024, 1440 and 1920 px: no horizontal scroll, no
  empty band wider than the gutter on either side of a signed-in page,
  except the reading-width pages and states listed above.

### 11.2 Worker workspace: the terminal gets the screen

- **One header row:** `← Fleet / my-vps ● online · Claude Code ◌ idle`
  on the left, the tabs on the right of the same row (they wrap under it
  below 768 px). Saves the separate tab row.
- **Terminal tab:** the terminal fills the remaining height
  (`100dvh` minus the header), at least 360 px, and refits on resize as
  today.
- **Right rail is collapsible:** a toggle in the header (`⌘.`), kept in
  `localStorage`. Open by default at ≥1440 px, closed from 1024 to 1439 px,
  absent below 1024 px (§5.3 still holds). Each rail section (Machine,
  Recent activity) is a collapsible section with its own header.
- **Focus mode:** a button next to fullscreen (and `⌘⇧F`) hides the
  top bar, the sidebar, the rail and the header, leaving only the terminal and a slim
  exit bar; `Esc` is passed to the terminal, so the exit is the button or
  the same shortcut, never `Esc`.
- **Details tab:** Machine facts open; Connection and Danger zone are
  collapsible sections, Danger zone closed by default.
- **Shortcuts never fire while the terminal has focus.** `Ctrl-B` is
  the tmux prefix, and every key typed there belongs to the agent. The
  buttons always work; the shortcuts work elsewhere on the page.
- Collapsible sections use one `@ro/ui` component (§11.3) so they look
  and behave the same everywhere: a chevron, the title, `aria-expanded`,
  keyboard toggle.

### 11.3 Modular UI code

Today `app/workers/[id]/page.tsx` is 781 lines, `app-shell.tsx` 389, and
`session-terminal.tsx` 508. `SessionTerminal` in that file is no longer
used by any page. `app-shell.tsx` and `fleet-dashboard.tsx` each poll
`listWorkers` every 5 s, so the fleet page makes the call twice.

Target layout:

```text
packages/ts/ui/src/            generic, no API knowledge
  sidebar.tsx                  Sidebar, SidebarItem, SidebarSection (collapsed state via props)
  collapsible.tsx              CollapsibleSection (Radix Collapsible)
  tabs.tsx                     Tabs bound to a value + onChange (Radix Tabs)
  key-value-list.tsx           the label/value grid used by Machine and Details
  data-table.tsx               simple table with header, rows, empty row
  empty-state.tsx, panel.tsx
apps/web/lib/
  time.ts                      the one time formatter (§11.4)
  hooks/use-visible-interval.ts   poll only while the tab is visible
  hooks/use-workers.ts         one shared listWorkers poll (React context in the shell)
  hooks/use-worker.ts          getWorker + listWorkerSessions for one workspace
  hooks/use-system-status.ts   getSystemStatus, 30 s, visible-only
  hooks/use-persisted-toggle.ts   localStorage boolean with a default
apps/web/app/components/
  shell/   app-shell.tsx, top-bar.tsx, fleet-stats.tsx, service-health.tsx, account-menu.tsx,
           worker-switcher.tsx, app-sidebar.tsx, worker-row-menu.tsx, mobile-drawer.tsx
  fleet/   fleet-dashboard.tsx, worker-card.tsx, fleet-empty.tsx
  workspace/  workspace-header.tsx, workspace-rail.tsx, offline-panel.tsx,
              terminal-tab.tsx, activity-tab.tsx, sessions-tab.tsx, details-tab.tsx, revoke-dialog.tsx
  terminal/   terminal-view.tsx, use-terminal-stream.ts
```

Rules:
- A `page.tsx` only reads params, picks the data hook and composes
  components; aim for under 150 lines. No file over ~300 lines.
- Data fetching lives in hooks under `lib/hooks`; components under
  `components/` take props and do not call `api` themselves (the revoke
  dialog takes an `onConfirm`).
- Anything with no knowledge of workers or the API goes to `@ro/ui`.
- Delete `SessionTerminal` and its discovery code once nothing imports it.
- Existing unit and Playwright tests keep passing; the refactor PR changes
  no behaviour and no pixels.

### 11.4 Fixes from the Phase 1 review (18 Oct)

1. **Narrow screens scroll sideways.** At 390 px the top bar is about
   500 px wide, and the workspace header shows a stray "·". The narrow top
   bar and the drawer in §11.1 fix it; check there is no horizontal scroll at
   390 px on every signed-in page.
2. **"1 agent working" while the card says idle.** The summary counts
   workers with a running session (`fleet-dashboard.tsx`), the card uses
   the §6.2 rule. Both must call the same `lib/status.ts` function; until
   B1 lands, the summary says "N running", not "working".
3. **Three time formats** ("14:55", "02:05 PM", "10/18/2026, 2:05:28 PM"),
   and Recent activity shows yesterday's exit as a bare time, out of order.
   One formatter in `lib/time.ts`: relative under an hour ("4s ago",
   "23 min ago"), the time today ("14:55"), "Yesterday 15:05", then
   "16 Oct 15:05"; the full timestamp in a `title` tooltip. 24-hour clock
   following the browser locale. Lists sorted newest first.

### 11.5 Tasks (Gemini or Codex), one PR each, in order

- [ ] U11 Modular refactor (§11.3): split files, shared `useWorkers`,
      `@ro/ui` primitives, delete `SessionTerminal`. No behaviour change.
      Done in slices, since the code grew a lot after 18 Oct (runs, files,
      context slot) and one PR would touch most of it:
  - [x] U11a: `SessionTerminal` and its discovery code deleted
        (`TerminalView` moved to `components/terminal/terminal-view.tsx`);
        `useVisibleInterval`; one shared `useWorkers` poll in the shell, so
        the fleet reads the workers once per 5 s instead of twice.
  - [ ] U11b: the remaining splits (`workers/[id]/page.tsx`,
        `terminal-tab.tsx`, `file-explorer.tsx`) and `@ro/ui` primitives,
        each with the screen it serves.
    - [x] U11b-1: `workers/[id]/page.tsx` 812 → 314 lines. Data in
          `lib/hooks`: `use-worker` (the 5 s poll, save, revoke, remove),
          `use-agent-commands`, `use-workspace-view` (D-078 restore and
          save), `use-workspace-layout` (rail, focus, Explorer, shortcuts),
          `use-file-drop-guard`; the account from `use-signed-in`. Pure
          `lib/workspace-header.ts` (header activity and agent label) and
          `explorerMode` in `lib/workspace-layout.ts`, both unit-tested.
          Components: `workspace-top`, `worker-dialogs`,
          `remove-worker-dialog` (takes `onConfirm`), `worker-load-states`.
          No behaviour change.
    - [x] U11b-2: `terminal-tab.tsx` 831 → 320 lines. Hooks
          `use-context-drop` (drop and paste into the context slot),
          `use-file-tabs` (open files, `#file=`, pane width),
          `use-keep-focus`, `use-agent-tab-actions`. Components
          `sensitive-file-dialog`, `delete-context-dialog`, `agent-dialogs`,
          `terminal-split`, `explorer-drawer`, `drop-overlay`.
          `namePastedFiles` and `hasPendingUpload` in `lib/context-slot.ts`,
          unit-tested. No behaviour change.
    - [x] U11b-3: `file-explorer.tsx` 768 → 218 lines. Components
          `file-tree` (the tree view and its keys), `file-tree-item`,
          `folder-menu`, `explorer-path-bar`, `explorer-notice`; hook
          `use-explorer-refresh` (on show, focus and agent idle; no
          polling). No behaviour change.
- [x] U12 Top bar (§11.1): breadcrumb, fleet numbers with filter links
      (the fleet page's summary line moves here), service health dot and
      popover, narrow-screen version. As built: 48 px; `Fleet / my-vps`
      with the worker in the ⌘K switcher. Each online worker's sessions
      are polled by the shell beside `listWorkers` (D-086), so "N running"
      and the cards agree on every page. The fleet's filter lives in
      `?filter=all|online|running|offline` (`lib/fleet-filter.ts`, beside
      `?tag=`) and gains a "running" button for the running link. The
      health dot polls every 30 s; its popover adds a Database row and the
      versions; "Service status" left the account menu, and so did the
      account button's always-green dot. The menu button waits for U13's
      sidebar (nothing to open yet); Add worker stays in the top bar until
      then. The fleet's cost line stays on the fleet page.
- [x] U13 Sidebar (§11.1): Add worker, workers list with `⋯` menus,
      collapse and `⌘B`, drawer below 1024 px, full-width page area.
      As built (#213): rows show the status dot, icon, name and a pulsing
      dot while an agent runs (the cards' rule); the ⋯ menu has Open
      terminal, Details, Copy ID, Rename and Revoke (`RevokeWorkerDialog`,
      shared with the Details tab). The top bar's Add Worker stays from
      1024 px (the tour and two suites use it) and goes below, where the
      drawer has one. The tour points at whichever Add Worker is on
      screen.
- [x] U14 Workspace space (§11.2): one-row header, full-height terminal,
      collapsible rail and sections, focus mode. The focus button sits in
      the header beside the rail toggle, not in the terminal's footer: the
      footer appears only once a status frame arrives. `⌘⇧F` toggles focus
      mode only from outside the terminal (the shortcut rule above wins), so
      in practice the exit is the bar's button. Focus mode ends, rather than
      pauses, when the live terminal goes. Also the workspace parts of U18
      (full width, rail `clamp(280px, 24vw, 420px)`).
- [x] U15 Review fixes (§11.4): no horizontal scroll at 390 px, one
      activity rule for summary and card, `lib/time.ts`. As built:
      `lib/time.ts` has `formatWhen` (the list form), `formatWhenPhrase`
      ("exited yesterday at 15:05"), `formatClock`, `formatFullTime` for
      tooltips, and `formatTimeAgo` for "last seen 2h ago" and "as of"
      phrases, which stay relative. The summary and the cards share
      `liveSessionOf`/`isAgentRunning` in `lib/status.ts`. The 390 px
      check already runs in each page's own suite (fleet, workspace,
      runs, review, approvals, files). The terminal footer's "last
      output" time is `formatClock` with seconds, the full time on hover.
- [ ] U16 Tests: Playwright at 1440 px and 390 px (no horizontal scroll,
      top-bar numbers match the cards and filter the fleet, sidebar
      collapse persists, a row's `⋯` revoke asks first, rail toggle, focus
      mode enter and exit); unit tests for `lib/time.ts` and
      `use-persisted-toggle`.
- [ ] U17 After v0.3.0 is released: "N workers out of date" in the top
      bar. Read `/downloads/LATEST` (same origin; nginx already serves it,
      `v0.2.1` today) once per page load, compare it with each
      `worker_version` as semver, link to the update command on
      `/install`. Hidden when the file is missing (self-hosted, dev) or
      every worker is current.
- [x] U18 Full width (§11.1, revised 18 Oct): drop `max-w-7xl` from the
      top bar and page area, the auto-fill fleet grid, the clamped rail
      width; keep reading widths narrow. Playwright at 390, 1440 and
      1920 px: no horizontal scroll, and at 1920 px the fleet grid spans
      the page (its right edge within 24 px of the viewport's). Can land
      before U12–U14; it touches only widths.

## 12. Rename, icons and random names (D-032)

Asked for by the owner on 18 Oct: "an option to rename workers, and give
them random names or icons". Backend and UI by Claude Code, at the owner's
request.

### 12.1 Data

| Column | Written by | Meaning |
|---|---|---|
| `workers.display_name` | the worker, on every connect | the host name or `RO_WORKER_DISPLAY_NAME`, as today |
| `workers.name` (new, nullable) | the owner; a random one at join | the name to show; wins over `display_name` |
| `workers.icon` (new, nullable) | the owner; a random one at join | `glyph:colour`, e.g. `rocket:violet` |

`UpsertWorker` writes `name` and `icon` only when it inserts the row, so a
hello or a re-join never touches them. A worker with no `name` shows its
host name; one with no `icon` shows the icon derived from its id (a stable
hash into both lists), so older workers need no backfill.

**Glyphs (24):** `server`, `laptop`, `monitor`, `cpu`, `hard-drive`,
`cloud`, `bot`, `rocket`, `zap`, `flame`, `leaf`, `mountain`, `sun`, `moon`,
`star`, `gem`, `anchor`, `compass`, `coffee`, `bird`, `cat`, `dog`, `fish`,
`turtle`. **Colours (8):** `red`, `orange`, `amber`, `emerald`, `teal`,
`sky`, `violet`, `pink`. The OpenAPI enums are the contract; the Go lists
are checked against them in a test, and the UI's glyph map is typed by
them, so a value missing on either side fails a build or a test.

**Random names** are `adjective-animal` (for example `brave-otter`), from
two fixed lists in Go of about 64 words each. They are not unique: a
collision is unlikely in one account and harmless, and a reroll fixes it.

### 12.2 API (additive)

`Worker` gains:

- `display_name`: the name to show (`name`, otherwise the host name). Its
  meaning for existing clients does not change: it is still what to show.
- `host_name`: what the machine reports.
- `name`: the dashboard name, or null.
- `icon`: `{glyph, color}` or null.

`PATCH /api/v1/workers/{id}` with a JSON object; a field left out is
unchanged, `null` clears it:

```json
{ "name": "build-box", "icon": { "glyph": "rocket", "color": "violet" } }
```

- `name`: trimmed; 1 to 64 characters; no control characters. An empty
  string after trimming is 400 (send `null` to clear).
- `icon`: both fields required, each from its enum.
- 200 with the updated `Worker`; 400 on a bad body; 404 for an unknown
  worker or another account's (D-009); 403 on a cross-origin request.
- Each change appends a ledger event: `worker.renamed` (payload:
  `account_id`, `name`, empty when cleared) and `worker.icon_changed`
  (payload: `account_id`, `icon`, empty when cleared). Changing a field
  to the value it already has appends nothing.

`ro workers` / `ro worker` keep printing `display_name`, now the name to
show.

### 12.3 UI

- **`WorkerAvatar`** (`apps/web/app/components/worker-avatar.tsx`; it is
  typed by the API's icon enums, so it is not an `@ro/ui` primitive, which
  only re-exports the glyphs): a rounded square with the Lucide glyph in
  the colour, sizes `sm` (sidebar, switcher, Details), `md` (cards,
  workspace header) and `lg` (the dialog's preview). Shown wherever a worker's name is: cards, the
  switcher, the workspace header, and the Phase 1.5 sidebar when it
  lands.
- **Rename dialog** (`Rename` on the card's menu and next to the name in
  the workspace header; also in Details): a name field with a 🎲 button
  that fills a random `adjective-animal` name (generated in the browser
  from the same lists as Go; the server does not need to make it), an
  icon grid (24 glyphs) and a colour row (8), a live preview, **Reset to
  host name** (sends `name: null`), and Save. Errors from the server show
  in the dialog.
- **Details** shows the host name next to the name.
- **Activity** shows the two new event types (§6.5).

### 12.4 Tasks

Backend (one PR):
- [x] R1 Migration `00005_worker_name_icon.sql`; `worker.Worker` gains
      `Name`, `Icon`; postgres and memory stores; `SetWorkerName` and
      `SetWorkerIcon` on `Tx`; store contract tests.
- [x] R2 Appearance lists, validation and random picks in
      `domain/worker`; a random name and icon at join; a test that the Go
      lists equal the OpenAPI enums.
- [x] R3 `Service.UpdateAppearance` (owner only, events) and
      `PATCH /api/v1/workers/{id}`; OpenAPI; `@ro/api-client`
      `updateWorker`; handler and service tests.

UI (one PR, after R3):
- [x] R4 `WorkerAvatar`; avatars on cards, switcher and
      header; the rename dialog; host name in Details; the two timeline
      lines; Playwright coverage for rename, reroll, icon and reset.


## 13. Tags and notes (D-034)

Asked for by the owner on 18 Oct: "apart from a name, a place for notes and
description or tags on the side, to remember, like the project". The owner
chose tags plus notes, on workers only. Backend by Claude Code; UI by
Gemini or Codex (D-017).

### 13.1 Data

| Column | Written by | Meaning |
|---|---|---|
| `workers.tags` (new, `text[] NOT NULL DEFAULT '{}'`) | the owner | short labels such as `acme-api`, `gpu`, `client/acme` |
| `workers.notes` (new, nullable `text`) | the owner | free text: what the machine is for, where things are |

Both belong to the owner, like `name` and `icon` (D-032): a hello or a
re-join never writes them, and a new worker starts with none.

**Tags** are normalised by the server: trimmed, lower-cased, each run of
spaces made one `-`. A tag is then 1 to 32 characters from `a-z`, `0-9`,
`-`, `_`, `.` and `/`, starting with a letter or digit. At most 12 per
worker; duplicates are dropped and the order given is kept (the first
tags are the ones a card shows). There is no tag table and no list of
allowed tags: the set in use is whatever the account's workers carry.

**Notes** are plain text, up to 4000 characters. `\r\n` becomes `\n`;
the whole is trimmed; any other control character than `\n` and `\t` is
refused. Notes are never rendered as Markdown or HTML. The first line
doubles as a short description on the card, so there is no separate
description field.

Notes are not a secret store. They are visible to anyone signed in to the
account and are not encrypted beyond the database, so the editor says
"Don't paste secrets here".

### 13.2 API (additive)

`Worker` gains:

- `tags`: `string[]`, always present, `[]` when none.
- `notes`: `string` or null.

`PATCH /api/v1/workers/{id}` (§12.2) takes two more fields, with the same
rules (left out is unchanged; null clears):

```json
{ "tags": ["acme-api", "gpu"], "notes": "Runs the Acme API agent.\nRepo in ~/src/acme." }
```

- `tags`: replaces the whole set; `[]` or null clears it. 400 when a tag
  is invalid after normalising, or there are more than 12.
- `notes`: empty after trimming, or null, clears them. 400 when longer
  than 4000 characters or holding a refused control character.
- Ledger events: `worker.tags_changed` (payload: `account_id`, `tags`)
  and `worker.notes_changed` (payload: `account_id`, `length`; the text
  itself stays out of the ledger). Setting a field to the value it has
  appends nothing.

There is no tag filter on `GET /api/v1/workers`: a fleet is a few dozen
workers at most, and the dashboard filters what it has.

`ro worker status` prints the tags and the first line of the notes.

### 13.3 UI (Gemini or Codex)

- **Card:** the first line of the notes as a muted one-line subtitle under
  the name (truncated), and up to 3 tag chips plus "+N". Clicking a chip
  filters the fleet by it.
- **Fleet filter:** a row of the tags in use (from the loaded workers,
  sorted, with counts) beside the status filter; one tag at a time,
  combined with the status filter, kept in the URL (`/?tag=acme-api`) so
  a filtered view can be bookmarked. Hidden when no worker has tags.
- **Workspace, right rail (§11.2):** a **Notes** section at the top, open
  by default. Read view: the tags as chips and the notes as plain text
  (`white-space: pre-wrap`, links not auto-made), or "Add notes and tags"
  when empty. **Edit** switches to a tag input (Enter or comma adds,
  Backspace on an empty input removes the last, suggestions from tags
  already in use) and a textarea with a character count, Save (also
  `⌘Enter`) and Cancel. The textarea has focus while editing, so its keys
  never reach the terminal. Server errors show inline.
- **Below 1024 px** (no rail): the same section at the top of Details.
  As built (N3), Details shows it on every width: the rail belongs to the
  Terminal tab, so a wide screen on Details would otherwise have no notes.
- **Activity:** "Tags changed: acme-api, gpu" and "Notes edited".
  **Deferred (N3):** the Activity tab is built from sessions and requests,
  and no API serves a worker's ledger events (renames are not shown either).
  These lines come with the worker timeline API, not from local guesses.
- The Phase 1.5 sidebar (§11.1) shows no tags for now: rows stay one line.

### 13.4 Tasks

Backend (one PR, Claude Code):
- [x] N1 Migration `00006_worker_tags_notes.sql`; `worker.Worker` gains
      `Tags`, `Notes`; normalising in `domain/worker`; postgres and
      memory stores; `SetWorkerTags`, `SetWorkerNotes` on `Tx`; store
      contract tests.
- [x] N2 `Service.Update` (was `UpdateAppearance`) takes tags and notes,
      with events; `PATCH` and `Worker` in OpenAPI and the handler;
      `@ro/api-client` types; `ro worker status`; handler and service tests.

UI (one PR after N2, Gemini or Codex):
- [x] N3 Card subtitle and chips; the fleet tag filter with `?tag=`; the
      rail's Notes section and its Details copy below 1024 px; ~~the two
      Activity lines~~ (deferred, see §13.3). Playwright: add tags and notes, see them on the
      card, filter by a chip, clear both, a 400 shown inline, and at
      390 px no horizontal scroll.
