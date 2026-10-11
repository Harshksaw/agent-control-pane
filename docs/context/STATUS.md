# Status

Last updated: 2026-10-11

## Where we are

- **Working:** worker registration, heartbeats, and reconnect. Postgres has
  `workers`, `worker_sessions` and `events`; `terminal_sessions` is added by
  the open Task 2 PR.
- **Current goal:** Phase 1, a browser terminal for one agent session on the
  VPS. The design and the 11-task plan are written; see `AGENTS.md` for
  their paths.
- **Phase 1 progress:** Task 1 is done. Task 2 (the `terminal_sessions`
  table) is done on branch `phase1/task2-terminal-sessions`, in review.
  Task 3 (session messages, `WorkerWelcome.features`,
  `workerws.FeatureTerminalSessions`) is done on branch
  `phase1/task3-session-messages`, stacked on Task 2, PR open. The plan has
  13 tasks (D-008); Tasks 4–13 are not started.
- **Task 4** (PTY and tmux, `go/internal/worker/pty`) is done on branch
  `phase1/task4-pty-tmux`, PR #11 open. Its CI step (install tmux) is an owner
  action, see below.

## Open work

| Branch / PR | What | State |
|---|---|---|
| PR #5 `phase1/terminal-session-rename` | Rename to `TerminalSession` / `tsess_`, `agent_type`, state model split | Merged |
| PR #6 `docs/agent-context` | `AGENTS.md`, `CLAUDE.md`, `docs/context/` | Merged |
| `phase1/task2-terminal-sessions` | Task 2 (`terminal_sessions` table, store methods, contract tests) plus the naming guards (D-007) | PR open, in review |
| PR #9 `phase1/task3-session-messages` | Task 3 (session messages in worker protocol v1, `features` on the welcome, cross-language fixtures). Base is the Task 2 branch | PR open, in review; retarget to `main` after Task 2 merges |
| `ci/harden-workflow` | CI: workflow_dispatch, main concurrency, build checks | 1 commit, no PR yet |
| CI step for `lint:names` | One line in `.github/workflows/ci.yml` (`- run: task lint:names` after `task proto:lint`). Not pushed: the agent's GitHub token has no `workflow` scope | Owner to add, e.g. on `ci/harden-workflow` |
| PR #11 `phase1/task4-pty-tmux` | Task 4 (`pty.Start`, `pty.Session`, `pty.Tmux`, creack/pty dependency) | PR open, in review |
| CI step for tmux (Task 4) | `Install tmux` step in the `go` job of `.github/workflows/ci.yml`, before `task test:go`. YAML is in the Task 4 PR description. Not pushed: no `workflow` scope. Without it the tmux tests skip in CI | Owner to add |
| PR #7 `docs/wiring-and-auth-decisions` | D-008, D-009, D-010 | Merged |

Branch cleanup: the old PR #1 branch is archived as tag
`archive/service-layer-python-hub`. These deletes are still pending and need
the owner to run them:

```text
git branch -D foundation/service-layer-and-test-isolation
git push origin --delete foundation/service-layer-and-test-isolation worktree-spec+remote-claude-session
```

## Next steps, in order

1. **Review and merge the Task 2 PR.** It also carries the naming guards
   (`naming.md`, `ids.Known()`, `TestMigrationIDPrefixesAreKnown`,
   `task lint:names`) that missed PR #5.
2. **Review and merge the Task 3 PR** after Task 2 (it stacks on it).
3. **Tasks 4–13** of the revised plan. Task 4 (PTY and tmux) and Task 5
   (agent adapter) do not depend on each other. Task 9 (gateway registry, queue and
   router) and Task 13 (end-to-end across a reconnect) are new. At the end,
   Claude Code runs on the VPS and appears in a browser tab (single-user, over
   Tailscale).
4. **Accounts and worker joining** (D-009): email and password login, one-time
   join codes, worker secrets, ownership checks. Must ship before anyone else
   uses the system.

Working rule (from the owner): doc-only changes go straight to `main`; PRs are
for real code changes.

## Status page

A visual build-state report:
https://claude.ai/artifact/Fy1Q1pekzzQSibxDFcQJyg (private to the owner).
