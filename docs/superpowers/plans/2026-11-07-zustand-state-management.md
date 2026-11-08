# Zustand state management: inventory and first workspace slice

Owner's handoff: `docs/context/handoff/2026-11-07-zustand-state-management.md`.
The goal is shared client state where it has a clear owner and consumers, not a
rewrite of every React state variable. There are no intended product, API,
network or persistence changes.

## Inventory and disposition

| Area | State and owner | Consumers, lifetime and persistence | Disposition |
|---|---|---|---|
| Workspace agent tabs | `app/workers/[id]/page.tsx`, transitions in `lib/agent-tabs.ts` | Terminal, Sessions, Activity and rail; visit-lifetime selection/tracking/kept tabs. Dismissed request and Home-attribution IDs persist per worker. | **Migrate now.** One scoped Zustand store owns `AgentTabsState`; the existing pure reducer remains the transition authority. |
| Worker, sessions, account and loading | Workspace page | Server snapshots shared by the page; visible polling and latest-response sequencing; cookie auth. | Keep React/resource ownership. The control plane remains authoritative; do not copy snapshots into the UI store. |
| Home answers, terminal frames, restart tracking | Workspace page | Lifted to several page children; memory only. Frames follow live streams and reset on agent selection. | Keep lifted React state in this slice. Restart tracking is a possible later candidate only if a concrete consumer needs it. |
| Rail, Explorer and section preferences | `use-persisted-toggle.ts`, workspace layout | Browser preferences shared through existing same-tab and `storage` subscribers; SSR uses `null`. | Keep the existing hook and storage semantics. Moving them adds no benefit. |
| Workspace tab, file and auth return navigation | Router/search params and location helpers | URL drives the active workspace tab and return/code locations. | Keep in the URL; never duplicate in Zustand. |
| File tree and previews | `use-file-tree.ts`, TerminalTab and FilePreview | Server listings/content, expansion, navigation, confirmation and transient copy/highlight state. | Keep the resource hook and local UI. File contents and sensitive confirmations stay out of shared persisted state. PR #171 is changing preview/file tabs independently. |
| Context slot | `use-context-slot.ts` | Server file lists, visit-lifetime uploads, local `File` objects, progress, single-sender sequencing and abort controllers. | **Do not migrate.** Uploads must survive the same tab changes and retain cancellation/cleanup/privacy behavior. PR #180 changes this hook independently. |
| Terminal | `session-terminal.tsx` | xterm, WebSocket, reconnect, selection, copy notices and live status. | Keep live resources and local UI. Never store terminal bytes/input, sockets or xterm objects in Zustand or devtools. |
| Workspace forms/dialogs/notices | Feature components | One form, menu, dialog, row action or timed notice. | Keep component-local React state. |
| Fleet workers/sessions | `fleet-dashboard.tsx` | Server snapshots, visible polling, cards and filters. | Keep server data out of this slice. A shared worker-resource hook for fleet/shell deduplication is a separate follow-up. |
| Shell | `app-shell.tsx`, `system-status.tsx` | Worker switcher and account menus; server worker/health polling; Add Worker callback context. | Keep local UI, existing context and resource hooks. No new auth store. |
| Auth, setup, sign-up and connect | Page forms and `lib/auth.ts` | Fields and flow state last for the mount; server cookie/request state; URL carries return/code values. | Keep local/URL/server state. Never persist passwords, tokens, join codes or approval details. |

## Design

- Add Zustand under `apps/web`; do not add Redux or a server-state library.
- `lib/stores/agent-tabs-store.ts` is a typed vanilla store factory. Its actions
  delegate to `agentTabsReducer`, and focused selector hooks expose `tabs` and
  `dispatch` without creating selector objects on each render.
- `AgentTabsStoreProvider` is a client component scoped to the workspace. A
  worker-ID change creates a fresh store; cleanup resets its memory on worker
  change, logout and unmount. There is no module singleton and no server
  component reads it.
- Server and first client renders both start from `initialAgentTabs`. A mount
  effect then reads the existing worker keys before the first delayed poll.
  Reset does not delete browser preferences.
- Only `dismissed` and `byHome` use the existing
  `ro.workspace.dismissed.<worker>` and `ro.workspace.by-home.<worker>` keys and
  helpers. Malformed/blocked storage keeps its current fallback. No Zustand
  persist middleware or devtools is enabled, so no new values or action payloads
  are persisted or exposed.
- Polling, follow-up timers, latest-response handling, terminal selection frame
  resets, Home attribution and all command payloads remain in their current
  owners. `TerminalTab` props stay unchanged to avoid the live PR overlaps.

## Tasks

- [x] Inventory workspace, fleet, shell and auth state; review open PR overlaps and record the design.
- [x] Add the Zustand dependency, typed store factory, scoped client provider and selector hook.
- [x] Move agent-tab state to one store while retaining the reducer, commands, polling and storage keys.
- [x] Audit the remaining shared/local/resource state and defer migrations without a clear sharing benefit.
- [x] Preserve persistence and privacy; reset scoped memory on worker change and unmount without new persisted data.
- [x] Retain reducer/browser coverage and verify subscribers, worker isolation/reset, reload, malformed/blocked storage, SSR/hydration and client navigation.
- [x] Run web lint, typecheck, all unit tests, production build and affected browser suites; record exact results and remaining risks.

## Verification (2026-11-08)

Run in the `ui/zustand-workspace` worktree on the merged head:

- `pnpm typecheck`: clean.
- `pnpm lint` (`eslint . --max-warnings=0`): clean.
- `pnpm test`: 23 files, **325 tests passed** (two new store tests; the suite had 323 before).
- `pnpm build`: Next.js production build succeeds; all 9 routes generate.
- `apps/web/tests/test_agent_tabs_ui.py`: **ALL PLAYWRIGHT P8 AGENT TAB CHECKS PASSED**, including the new check 12 (client-side worker navigation replaces the store scope, returning does not resurrect selection, leaving the workspace resets memory, and no hydration errors).
- `apps/web/tests/test_workspace_ui.py`: all U7 fleet and workspace checks passed.
- `apps/web/tests/test_terminal_ui.py`, `test_file_browser_ui.py`, `test_home_ui.py`, `test_context_slot_ui.py`: all passed.

Remaining risks: the two persisted lists now rehydrate in a mount effect instead of the reducer initializer, so a client render can briefly show the pre-hydration state before the effect runs (server and first client render agree, which is the intended SSR behavior). No new data is persisted and no live resource enters the store.
