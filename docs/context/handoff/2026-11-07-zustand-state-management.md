# Implementation handoff: Zustand for the dashboard

**Requested by the owner:** adopt Zustand as the dashboard's shared client-state tool. Research and plan across `apps/web`; implement in small, reviewable changes. This document is a handoff, not an assertion that the migration is complete or that every React state variable belongs in Zustand.

## Start here

1. Read `AGENTS.md`, `docs/context/STATUS.md`, `docs/context/DECISIONS.md`, the newest `docs/context/log/` entry, and `docs/product.md`. Refresh the status of open PRs and branch from current `main` before coding; context-slot work has been changing concurrently.
2. Respect D-017: Codex or Gemini owns `apps/web`, `packages/ui`, and UI tests. API contracts, worker, server and protocol changes belong to Claude Code; record any needed changes as follow-up tasks.
3. The owner's library choice is **Zustand**. Install a version compatible with the repo's Next.js/React versions through the existing pnpm workspace and commit the lockfile. Do not introduce Redux. Consider a server-state library only as a separate, justified proposal, not as an automatic addition.
4. Follow the repository's branch, PR, review, session log and plan-checkbox rules. Do not push, merge, or deploy without the authorization applicable at that time.

## Current observations (verify against the latest main)

- `apps/web/app/workers/[id]/page.tsx` owns the agent-tab reducer, per-worker dismissal and Home attribution, session frames, restart tracking, workspace layout, file tree and context-slot hooks. `apps/web/lib/agent-tabs.ts` contains the existing reducer and substantial unit coverage.
- `apps/web/lib/hooks/use-persisted-toggle.ts` owns browser-persisted layout settings and handles inaccessible localStorage. The active workspace tab is represented in the URL. Preserve those ownership and persistence semantics.
- `use-context-slot.ts` controls upload queues and holds abort controllers; `use-file-tree.ts` handles folder listings. Terminal and upload lifecycles, local file objects, and cancellable resources need special care. Do not put terminal bytes, file contents, credentials, or live handles into persisted state or debugging output.
- Elsewhere, forms, short-lived dialogs, copy notices, and per-component interaction states mostly use React state. Survey them, but move only state with a clear shared owner or meaningful cross-component benefit.

## Desired result and boundaries

Produce an inventory of current client state throughout `apps/web` with owner, consumers, lifetime, persistence, and proposed disposition. Adopt Zustand for state that actually benefits from being shared; leave component-local state in React, URL state in the router, and the control plane as authority for server data. No visible product changes, new data persistence, extra network requests, or altered API behavior are intended. Preserve security and privacy boundaries, keyboard/focus behavior, responsive layout, and existing accessibility.

Recommended first vertical slice: workspace agent-tab state, reusing `agentTabsReducer` and its existing actions and semantics where practical. It is already centralized and has tests. If the inventory identifies a safer, more clearly shared slice, explain the choice in the PR. Migrate additional shared state only when its ownership and lifecycle are clear; do not rewrite the entire application simply to remove `useState` or `useReducer`.

## Implementation tasks

- [ ] **Inventory and design.** Map the relevant state across workspace, fleet, shell and auth screens. Distinguish local UI, route state, server data, persisted preferences and live resource ownership. Identify what will migrate now and what remains, with a short reason. Review live PRs for overlaps. Record the design decision and appropriate plan tasks in repo context under the project rules.
- [ ] **Store foundation.** Add Zustand under `apps/web`, a typed store factory, a scoped client provider and selector hooks where needed. For Next.js App Router, use isolated store instances rather than request-shared module singletons. Server components must not read or mutate client stores. Ensure initial server/client snapshots agree. Scope and reset state when worker identity changes and on unmount; do not leak data across accounts or workers. Avoid creating fresh selector objects on each snapshot; use focused selectors or `useShallow` where needed.
- [ ] **First state slice.** Move selected agent-tab shared state into the scoped store while preserving transitions, latest-poll handling, selection, close/dismiss, Home attribution and the current per-worker storage keys and behavior. Keep the existing pure reducer if it remains the best source of transition logic; do not duplicate the state in React and Zustand. Ensure storage failures and malformed saved values retain current behavior. Verify navigation between different worker IDs, including client-side navigation without a full page reload.
- [ ] **Across-app audit and follow-through.** Evaluate rail/explorer/focus/drawer settings, shared shell controls, folder tree and context slot. Migrate additional state only with a concrete sharing benefit and tests. Keep URL-driven navigation in the URL; keep server polling, overlap sequencing and auth handling intact. Do not migrate upload queues, abort controllers, terminal connections or xterm objects merely for consistency: any migration needs explicit lifecycle, cancellation, cleanup and privacy tests. Preserve uploads across the same tab changes as today and prevent cross-worker operations.
- [ ] **Persistence and privacy.** Preserve existing storage keys, fallback and hydration behavior. Persist only preferences already persisted by the app unless a separate decision authorizes more; do not persist workspace session content, terminal input, file data, credentials or transient upload resources. If enabling devtools, ensure sensitive values cannot be exposed, including through action payloads or snapshots. Reset account-scoped state on logout/account switch.
- [ ] **Tests.** Retain existing reducer and browser coverage; add meaningful tests for shared subscribers, per-worker/account isolation and reset, reload/localStorage compatibility and blocked storage, server render/hydration, and navigation/unmount cleanup. For each migrated asynchronous state or resource, test stale responses, overlapping requests and cancellation where applicable. Exercise terminal focus, agent tabs, context upload/cancel/paste, desktop and mobile layouts; avoid tests that simply repeat the implementation.
- [ ] **Verification and handoff.** Run web lint, typecheck, unit tests and production build, plus relevant existing Playwright browser suites (workspace, agent tabs, terminal, file browser, Home and context slot as affected). Run the repository's required CI checks for the final head. Report exact commands, results, migration scope, deferred state, risks and follow-up tasks. Update the plan checkbox and session context as required.

## Acceptance criteria

1. Zustand is an actual dependency used by at least one meaningful shared workspace state slice, with one authoritative owner for each migrated value.
2. Existing user behavior and per-worker persisted data remain compatible; worker navigation, logout/account changes, SSR and hydration cannot leak or retain another worker/account's state.
3. Terminal input and file contents are never added to store persistence or logging. Uploads, cancellation and focus behave as before.
4. Relevant existing tests and new behavior-focused isolation/lifecycle tests pass on the final PR head; all required checks are reported honestly.
5. The PR description explains the inventory, migrated and deferred state, why, and how the result was verified. Split independent follow-ups into separate concerns if necessary.

## Research references

- [Zustand: Setup with Next.js](https://zustand.docs.pmnd.rs/learn/guides/nextjs): per-request isolation, hydration, route lifecycle, and server component boundaries.
- [Zustand: Initialize state with props](https://zustand.docs.pmnd.rs/learn/guides/initialize-state-with-props): store factories and scoped providers.
- [Zustand: Prevent rerenders with useShallow](https://zustand.docs.pmnd.rs/learn/guides/prevent-rerenders-with-use-shallow): stable selector results.
- [Zustand: Persisting store data](https://zustand.docs.pmnd.rs/reference/integrations/persisting-store-data): storage and hydration choices.
- [Zustand: Testing](https://zustand.docs.pmnd.rs/learn/guides/testing): testing stores and consumers.
- [TanStack Query overview](https://tanstack.com/query/latest/docs/framework/react/overview): distinction between remote server state and client UI state; informational, not an instruction to add another dependency.
