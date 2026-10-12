# Status

Last updated: 2026-10-12

## Where we are

- **Working on `main`:** worker registration, heartbeats and reconnect, and
  now the whole Phase 1 pipe except the browser tab. The worker runs the agent
  in tmux and keeps the session across reconnects (Task 7); the control plane
  serves `/api/v1/sessions/:id/stream` and session discovery, and bridges
  browser viewers to the worker through the gateway (Task 10).
- **Current goal:** Phase 1, a browser terminal for one agent session on the
  VPS. The whole journey, with diagrams, is in `docs/roadmap.md`.
- **Phase 1 progress:** Tasks 1–10 merged (PRs #8–#14, #17, #18). Task 11 is
  next and unblocked; Tasks 12 and 13 follow the first manual test.

## Open work

| Branch / PR | What | State |
|---|---|---|
| `ci/harden-workflow` | CI: workflow_dispatch, main concurrency, build checks | 1 commit, local only (not pushed), no PR |
| CI steps for `lint:names` and `Install tmux` | `.github/workflows/ci.yml`. Not pushed: the agent's GitHub token has no `workflow` scope | Owner to add, e.g. on `ci/harden-workflow` |

Branch cleanup (needs the owner): the old PR #1 branch is archived as tag
`archive/service-layer-python-hub`. The merged `phase1/task*` branches, the
closed `copilot/fix-review-comment-4243517105`, and these are still on the
remote:

```text
git branch -D foundation/service-layer-and-test-isolation
git push origin --delete foundation/service-layer-and-test-isolation worktree-spec+remote-claude-session
```

## Next steps, in order

1. **Task 11, the browser terminal** (`terminal-wire.ts`,
   `session-terminal.tsx`). The TS codec must match the Go frame format byte
   for byte; read the Go-written fixtures in
   `tests/contract/fixtures/terminal/v1/*.bin`. Notes from PR #18:
   - The tab's first frame must be a resize (5 bytes: `0x02`, cols, rows as
     big-endian uint16, both non-zero).
   - Output frames carry an 8-byte big-endian seq; a gap means resync.
   - A status with `lastOutputUnixMs == 0` means no output yet.
2. **First test by hand on the VPS.** Set `RO_WEB_ORIGINS` to the dashboard's
   Tailscale `host:port`, `RO_WORKSPACE_DIR`, and install tmux. Then Tasks 12
   and 13. Task 13 runs the worker with `daemon.RunWithBackend` and the fake
   in `worker/session/sessiontest`, and should cover a tab that opens while
   the worker is still announcing.
3. **Deploy v0** to the VPS over Tailscale only (proposed, `docs/roadmap.md`
   §7; not yet a recorded decision).
4. **Accounts and worker joining** (D-009): email and password login, one-time
   join codes, worker secrets, ownership checks. Must ship before anyone else
   uses the system or anything is public.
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
