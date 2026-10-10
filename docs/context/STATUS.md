# Status

Last updated: 2026-10-10 (evening)

## Where we are

- **Working:** worker registration, heartbeats, and reconnect. Postgres has
  three tables: `workers`, `worker_sessions`, `events`.
- **Current goal:** Phase 1, a browser terminal for one agent session on the
  VPS. The design and the 11-task plan are written; see `AGENTS.md` for
  their paths.
- **Phase 1 progress:** Task 1 (state model and id prefix) is done. The plan
  was revised on 2026-10-10 to 13 tasks (D-008). Tasks 2–13 are not started.

## Open work

| Branch / PR | What | State |
|---|---|---|
| PR #5 `phase1/terminal-session-rename` | Rename to `TerminalSession` / `tsess_`, `agent_type`, state model split | Merged |
| PR #6 `docs/agent-context` | `AGENTS.md`, `CLAUDE.md`, `docs/context/` | Merged |
| commit `02cbadb` on `phase1/terminal-session-rename` | `naming.md` and the naming guards (D-007) | Not merged; needs its own PR |
| `ci/harden-workflow` | CI: workflow_dispatch, main concurrency, build checks | 1 commit, no PR yet |
| CI step for `lint:names` | One line in `.github/workflows/ci.yml` (`- run: task lint:names` after `task proto:lint`). Not pushed: the agent's GitHub token has no `workflow` scope | Owner to add, e.g. on `ci/harden-workflow` |
| PR #7 `docs/wiring-and-auth-decisions` | D-008, D-009, D-010 | Merged |

Branch cleanup: the old PR #1 branch is archived as tag
`archive/service-layer-python-hub`. These deletes are still pending and need
the owner to run them:

```text
git branch -D foundation/service-layer-and-test-isolation
git push origin --delete foundation/service-layer-and-test-isolation worktree-spec+remote-claude-session
```

## Next steps, in order

1. **Task 2:** migration `00002` for `terminal_sessions` (with `agent_type`),
   store methods including `ListTerminalSessions` in the Postgres and memory
   stores, and contract tests. Fold in the unmerged naming commit `02cbadb`
   (`naming.md`, `ids.Known()`, `TestMigrationIDPrefixesAreKnown`,
   `task lint:names`) on the same branch. Open the PR once Task 2 is solid.
2. **Tasks 3–13** of the revised plan. Task 9 (gateway registry, queue and
   router) and Task 13 (end-to-end across a reconnect) are new. At the end,
   Claude Code runs on the VPS and appears in a browser tab (single-user, over
   Tailscale).
3. **Accounts and worker joining** (D-009): email and password login, one-time
   join codes, worker secrets, ownership checks. Must ship before anyone else
   uses the system.

Working rule (from the owner): doc-only changes go straight to `main`; PRs are
for real code changes.

## Status page

A visual build-state report:
https://claude.ai/artifact/Fy1Q1pekzzQSibxDFcQJyg (private to the owner).
