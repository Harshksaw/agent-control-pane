# Workspace memory: tab names and the last view, on every device

Date: 2026-11-09. Asked for by the owner on 9 Nov: the workspace should
remember the chosen tab and project, and a tab's heading should name the
project, be editable, and then name the agent. The owner chose "all my
devices" (stored by the control plane, not the browser) and chose Claude Code
to build it (D-037). Decision: D-078.

## 1. What the owner sees

**Tab heading.** Each agent tab shows its name first and the agent after it,
muted:

| Tab | Heading | Tooltip |
|---|---|---|
| Not renamed, folder known | **website** · Codex | Codex in /home/me/projects/website |
| Renamed | **Auth refactor** · Codex | Auth refactor: Codex in /home/me/projects/website |
| Folder unknown | **Codex** | Codex |
| Home | **Home** · Claude Code | unchanged |

Below `sm` a tab shows only its name, as now; the header already names the
selected tab's agent. A pending, refused or ended tab keeps its state icons.

**Renaming.** "Rename tab" in the selected tab's menu, or a double-click on
any tab, turns the name into a text field in place. Enter or leaving the
field saves; Esc cancels; an empty name goes back to the project's name. At
most 60 characters. The Home tab is not renamed (it stays "Home").

**What is remembered, per worker.** The selected agent tab, and the selected
panel (Terminal, Activity, Sessions, Details). Opening a worker, from any
device, comes back to both. The project is the selected tab's folder, so it
comes back with the tab. If the remembered tab no longer exists, the first
tab is selected, as today. An open page is not moved by another device: the
choice applies at the next load. The last choice wins.

## 2. Data (state-model amendment, for approval)

Two owner columns on `workers`, never written by the worker, like `name`
and `icon` (D-032):

- `view_tab text NULL`: the tmux name of the last selected tab (`ro-main`,
  `ro-home`, an extra slot's name). Null means "not set".
- `view_panel text NULL`: `terminal`, `activity`, `sessions` or `details`.

One owner column on `terminal_sessions`, never written by the worker:

- `title text NULL`: the tab's name, 1–60 characters, no control
  characters. Null means "use the folder's name". When a row replaces
  another in the same slot (restart, change of agent or folder), the new
  row takes the old row's title in the same transaction, so a name survives
  a restart. A new start in a slot whose last row ended does not inherit it.

No new table. A worker has one owning account, so its view is the account's
view of it.

## 3. API

- `PATCH /api/v1/sessions/{id}` with `{"title": "…" | null}`: owner only;
  200 with the TerminalSession; 400 for a blank, too-long or control-character
  title; 404 for no such session or another account's. Works on a live or
  ended session. The ledger records `terminal.renamed` with the title's
  length, not its text (as for the worker's notes).
- `PUT /api/v1/workers/{id}/view` with `{"tab": "ro-main" | null, "panel":
  "terminal" | … | null}`: owner only; 204; 400 for an unknown panel or a tab
  name that is not a tmux name the worker could have. Not recorded in the
  ledger: it is a preference, written often.
- `TerminalSession.title` (nullable) and `Worker.view` (`{tab, panel}`, both
  nullable) in the responses. OpenAPI and `@ro/api-client` updated.

## 4. Browser

- `tabLabel` becomes the name (title, else folder, else agent) plus the
  agent; the strip renders the agent muted. The agent menu gains "Rename
  tab" (`agent-menu-rename`); the tab's field is `agent-tab-rename-input`;
  the name and agent are `agent-tab-name` and `agent-tab-agent`.
- A rename is shown at once and sent; if refused, the old name comes back
  with the reason.
- The selected tab and panel are sent with `PUT …/view`, at most once a
  second, only when they change. On load, `Worker.view` picks the tab after
  the first poll and the panel when the URL names none; the URL's `?tab=`
  still wins.

## 5. Tests

- Go: store contract for the three columns and the title carried on replace;
  handlers for both routes (ownership, validation, 404, the ledger event's
  payload without the text).
- Web unit: the view restore and save rules (`lib/workspace-view.ts`).
- Playwright at 1280 and 390 px: rename by menu and by double-click, Esc,
  empty resets, the name after reload; select a tab and a panel, reload,
  both come back; a second browser context (another device) opens on the
  same tab. Suite: `apps/web/tests/test_workspace_memory_ui.py`.

## 6. Ruled out

- Browser-only storage: the owner wants the same names on every device.
- A new preferences table: a worker has one owner, so columns suffice.
- Moving other devices' open pages live: surprising, and needs a push channel.
