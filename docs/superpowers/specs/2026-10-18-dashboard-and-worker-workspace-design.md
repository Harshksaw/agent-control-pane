# Dashboard and Worker Workspace — Design

Status: **proposed** (18 Oct 2026), at the owner's request ("revamp the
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

## 10. Out of scope

Multiple terminal sessions per worker (one tmux session per worker stays,
Phase 1 design). Sharing a worker with another account. Metrics history or
charts. Notifications. Mobile-first layouts beyond the narrow-screen rule in
§5.3.
