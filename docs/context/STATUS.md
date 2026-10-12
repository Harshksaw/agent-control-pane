# Status

Last updated: 2026-10-12

## Where we are

- **Working on `main`:** worker registration, heartbeats and reconnect, and
  now the whole Phase 1 terminal, including the browser tab. The worker runs the agent
  in tmux and keeps the session across reconnects (Task 7); the control plane
  serves `/api/v1/sessions/:id/stream` and session discovery, and bridges
  browser viewers to the worker through the gateway (Task 10). The dashboard
  renders the terminal with reconnect and resync (Task 11, PR #19).
- **Current goal:** Phase 1, a browser terminal for one agent session on the
  VPS. The whole journey, with diagrams, is in `docs/roadmap.md`.
- **Phase 1 progress:** Tasks 1–11 merged (PRs #8–#14, #17, #18, #19),
  checked end to end on this VPS in headless Chromium. Tasks 12 and 13 follow
  the first manual test.

## Open work

| Branch / PR | What | State |
|---|---|---|
| `ci/harden-workflow` | CI: workflow_dispatch, main concurrency, build checks | 1 commit, local only (not pushed), no PR |
| CI steps for `lint:names` and `Install tmux` | `.github/workflows/ci.yml`. Not pushed: the agent's GitHub token has no `workflow` scope | Owner to add, e.g. on `ci/harden-workflow` |

Branch cleanup completed on 12 Oct at the owner's request: deleted 15 local
and 15 remote branches. Only `main` remains on GitHub; local branches are
`main` and the unfinished `ci/harden-workflow`. The historical foundation
work remains preserved by the local and remote tag
`archive/service-layer-python-hub`.

All six old linked worktrees were preserved and detached at their existing
commits. Tasks 4, 6, and 8 still contain staged changes to 21, 27, and 31
paths, including Go code deletions and reversions. Their staged and working
files were verified unchanged; inspect them separately before removing any
worktree.

## Next steps, in order

1. **First test by hand on the VPS.** Machine prep is done (12 Oct): tmux 3.4,
   Node 22.23 (rolldown's arm64 binding needs >=22.12), corepack fixed,
   Tailscale installed, scratch workspace at `~/ro-workspace`. Left: the owner
   runs `sudo tailscale up`; then set `RO_WEB_ORIGINS` to the dashboard's
   Tailscale `host:port` and `RO_WORKSPACE_DIR=~/ro-workspace`, and build the
   web app with the right `RO_CONTROL_PLANE_URL`: the rewrite target is fixed
   at `next build`. Port 8080 is taken on this VPS by another stack
   (`acp-hub-1`), so pick another `RO_CONTROL_PLANE_ADDR`. Then Tasks 12
   and 13. Task 13 runs the worker with `daemon.RunWithBackend` and the fake
   in `worker/session/sessiontest`, and should cover a tab that opens while
   the worker is still announcing.
2. **Deploy v0** to the VPS over Tailscale only (proposed, `docs/roadmap.md`
   §7; not yet a recorded decision).
3. **Accounts and worker joining** (D-009): email and password login, one-time
   join codes, worker secrets, ownership checks. Must ship before anyone else
   uses the system or anything is public.
4. **Worker state-dir lock.** Two `ro-worker` processes with one identity
   replace each other's connection about every 0.4 s, forever (seen 12 Oct).
   A lock on `RO_WORKER_STATE_DIR` would make the second refuse to start.
5. **Flaky gateway tests** (Task 9 code, seen during Task 10): under heavy
   parallel load `TestSupersededConnectionDoesNotReportWorkerGone` failed
   once on unchanged `main`, and `TestReplacedConnectionCannotForwardOrReceive`
   once. Both are timing-sensitive; worth a separate look.

Risks found ahead (browser WebSocket through the Next.js proxy and origin
check, no login until D-009, Claude Code's first sign-in): `docs/roadmap.md` §6.

Working rule (from the owner): doc-only changes go straight to `main`; PRs are
for real code changes. Status, roadmap and log updates go to
`main` too, never into code PRs (D-012).

Local Postgres for the store contract tests: `task infra:up`, then
`RO_TEST_DATABASE_URL=postgres://ro:ro_dev_password@127.0.0.1:5432/remote_orchestrator_test?sslmode=disable`.

## Status page

In the repo: `docs/roadmap.md` (Mermaid diagrams, renders on GitHub).

Visual pages, private to the owner:
- Today's focus (12 Oct: Task 11, the hand-test checklist, drift found):
  https://claude.ai/artifact/4gaKtCPXX8jzfzmGhLA3S5
- Codebase guide (folder map, how the programs connect, the new registry and
  worker writer explained): https://claude.ai/artifact/TAbLqhVdDh9msz31us6T8N
- Phase 1 build map: https://claude.ai/artifact/VzHic4JkcJVRbE3vJAV8zS
- Earlier build-state report: https://claude.ai/artifact/Fy1Q1pekzzQSibxDFcQJyg
