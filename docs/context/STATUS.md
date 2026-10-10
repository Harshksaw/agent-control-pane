# Status

Last updated: 2026-10-10 (evening)

## Where we are

- **Working:** worker registration, heartbeats, and reconnect. Postgres has
  three tables: `workers`, `worker_sessions`, `events`.
- **Current goal:** Phase 1, a browser terminal for one agent session on the
  VPS. The design and the 11-task plan are written; see `AGENTS.md` for
  their paths.
- **Phase 1 progress:** Task 1 (state model and id prefix) is done. Tasks
  2–11 are not started.

## Open work

| Branch / PR | What | State |
|---|---|---|
| PR #5 `phase1/terminal-session-rename` | Rename to `TerminalSession` / `tsess_`, `agent_type`, state model split | Merged |
| PR #6 `docs/agent-context` | `AGENTS.md`, `CLAUDE.md`, `docs/context/` | Merged |
| commit `02cbadb` on `phase1/terminal-session-rename` | `naming.md` and the naming guards (D-007) | Not merged; needs its own PR |
| `ci/harden-workflow` | CI: workflow_dispatch, main concurrency, build checks | 1 commit, no PR yet |
| CI step for `lint:names` | One line in `.github/workflows/ci.yml` (`- run: task lint:names` after `task proto:lint`). Not pushed: the agent's GitHub token has no `workflow` scope | Owner to add, e.g. on `ci/harden-workflow` |
| `docs/wiring-and-auth-decisions` | D-008, D-009, D-010 | New |

Branch cleanup: the old PR #1 branch is archived as tag
`archive/service-layer-python-hub`. These deletes are still pending and need
the owner to run them:

```text
git branch -D foundation/service-layer-and-test-isolation
git push origin --delete foundation/service-layer-and-test-isolation worktree-spec+remote-claude-session
```

## Next steps, in order

1. **Write the wiring design into the spec and plan** (D-008): the handshake,
   the connection registry, one outbound queue per connection on both sides,
   the message routers, the `features` list in the welcome, the `terminals`
   package, and the failure table. Fix Tasks 3, 6, 7, 8 and 9 to match, and
   add an end-to-end test task.
2. **Task 2:** migration `00002` for `terminal_sessions`, with store methods in
   the Postgres and memory stores and contract tests.
3. **Tasks 3–11**, following the updated plan. At the end, Claude Code runs on
   the VPS and appears in a browser tab (single-user, over Tailscale).
4. **Accounts and worker joining** (D-009): email and password login, one-time
   join codes, worker secrets, ownership checks. Must ship before anyone else
   uses the system.

Not merged yet: the naming guard work (`naming.md`, `ids.Known()`,
`TestMigrationIDPrefixesAreKnown`, `task lint:names`) is commit `02cbadb` on
`phase1/terminal-session-rename`. It landed after PR #5 had already been
merged, so it needs its own PR.

## Status page

A visual build-state report:
https://claude.ai/artifact/Fy1Q1pekzzQSibxDFcQJyg (private to the owner).
