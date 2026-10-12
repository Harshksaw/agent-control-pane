# Status

Last updated: 2026-10-11

## Where we are

- **Working on `main`:** worker registration, heartbeats and reconnect.
  Postgres has `workers`, `worker_sessions`, `events` and `terminal_sessions`.
  The worker protocol carries the session messages and feature negotiation.
- **Current goal:** Phase 1, a browser terminal for one agent session on the
  VPS. The whole journey, with diagrams, is in `docs/roadmap.md`.
- **Phase 1 progress:** Tasks 1–3 merged (PR #8, which carried PR #9). Task 4
  (PR #11) and Task 5 (PR #10) are open with CI green, waiting for review.
  Tasks 6, 8 and 9 are open as PRs #12, #13 and #14. Tasks 7 and 10–13 are
  not started; both wait on reviews (see next steps).

## Open work

| Branch / PR | What | State |
|---|---|---|
| PR #11 `phase1/task4-pty-tmux` | Task 4: `worker/pty`, pty sessions and tmux control. Also sets `TERM=xterm-256color` when unset; CI runners and systemd have none and tmux refuses to start without it | PR open, CI green, in review |
| PR #10 `phase1/task5-agent-adapter` | Task 5: `worker/agents`, adapter interface and the `claude-code` adapter | PR open, CI green, in review |
| PR #12 `phase1/task6-worker-connection` | Task 6: one outbound queue and writer on the worker connection, a router by message type, `connection.Hooks` per connection | PR open |
| PR #13 `phase1/task8-terminals-service` | Task 8: `controlplane/terminals` answers `SessionAnnounce`, creates rows with their events, records exit and input byte counts | PR open |
| PR #14 `phase1/task9-gateway-registry` | Task 9: gateway registry and outbound queue, one writer per connection, router to a `SessionHandler`; `WorkerGone` skips superseded connections | PR open |
| `ci/harden-workflow` | CI: workflow_dispatch, main concurrency, build checks | 1 commit, no PR yet |
| CI step for `lint:names` | One line in `.github/workflows/ci.yml` (`- run: task lint:names` after `task proto:lint`). Not pushed: the agent's GitHub token has no `workflow` scope | Owner to add, e.g. on `ci/harden-workflow` |

Branch cleanup: the old PR #1 branch is archived as tag
`archive/service-layer-python-hub`. These deletes are still pending and need
the owner to run them:

```text
git branch -D foundation/service-layer-and-test-isolation
git push origin --delete foundation/service-layer-and-test-isolation worktree-spec+remote-claude-session
```

## Next steps, in order

1. **Review and merge PRs #11 and #10** (Tasks 4 and 5).
2. **Tasks 7 and 10 next, both blocked on reviews.** Task 7 (worker session
   runtime) needs Tasks 4, 5 and 6 (#11, #10, #12). Task 10 (browser
   endpoint) needs Tasks 8 and 9 (#13, #14). Then Task 11 (browser).
   Order and dependencies: `docs/roadmap.md` §3.
3. **First test by hand on the VPS**, then Tasks 12 and 13.
4. **Deploy v0** to the VPS over Tailscale only (proposed, `docs/roadmap.md`
   §7; not yet a recorded decision).
5. **Accounts and worker joining** (D-009): email and password login, one-time
   join codes, worker secrets, ownership checks. Must ship before anyone else
   uses the system or anything is public.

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
- Codebase guide (folder map, how the programs connect, the new registry and
  worker writer explained): https://claude.ai/artifact/TAbLqhVdDh9msz31us6T8N
- Phase 1 build map: https://claude.ai/artifact/VzHic4JkcJVRbE3vJAV8zS
- Earlier build-state report: https://claude.ai/artifact/Fy1Q1pekzzQSibxDFcQJyg
