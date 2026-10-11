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
  Task 6 (worker connection: one writer, router, hooks) is in PR. Tasks 7–13
  are not started.

## Open work

| Branch / PR | What | State |
|---|---|---|
| PR #11 `phase1/task4-pty-tmux` | Task 4: `worker/pty`, pty sessions and tmux control. Also sets `TERM=xterm-256color` when unset; CI runners and systemd have none and tmux refuses to start without it | PR open, CI green, in review |
| PR #10 `phase1/task5-agent-adapter` | Task 5: `worker/agents`, adapter interface and the `claude-code` adapter | PR open, CI green, in review |
| `phase1/task6-worker-connection` | Task 6: one outbound queue and writer on the worker connection, a router by message type, `connection.Hooks` per connection | PR open |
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
2. **Tasks 6–11 in two tracks**, each task its own branch and PR:
   worker side 6 → 7, control-plane side 8 → 9 → 10, then 11 (browser).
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
for real code changes.

## Status page

In the repo: `docs/roadmap.md` (Mermaid diagrams, renders on GitHub).

Visual pages, private to the owner:
- Phase 1 build map: https://claude.ai/artifact/VzHic4JkcJVRbE3vJAV8zS
- Earlier build-state report: https://claude.ai/artifact/Fy1Q1pekzzQSibxDFcQJyg
