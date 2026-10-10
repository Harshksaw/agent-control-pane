# Status

Last updated: 2026-10-10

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
| `phase1/terminal-session-rename`, PR #5 | `csess_` → `tsess_`, `ClaudeSession` → `TerminalSession`, adds `agent_type`, splits the state model into persisted and approved, adds `naming.md` and the naming guards (D-007) | Open, ready to review |
| `ci/harden-workflow` | CI: workflow_dispatch, main concurrency, build checks | 1 commit, no PR yet |
| CI step for `lint:names` | One line in `.github/workflows/ci.yml` (`- run: task lint:names` after `task proto:lint`). Not pushed: the agent's GitHub token has no `workflow` scope | Owner to add, e.g. on `ci/harden-workflow` |
| `docs/agent-context` | This shared context (`AGENTS.md`, `docs/context/`) | New |

Branch cleanup: the old PR #1 branch is archived as tag
`archive/service-layer-python-hub`. These deletes are still pending and need
the owner to run them:

```text
git branch -D foundation/service-layer-and-test-isolation
git push origin --delete foundation/service-layer-and-test-isolation worktree-spec+remote-claude-session
```

## Next steps, in order

1. **Merge PR #5.** The rename has to land before any session table exists.
2. **Design the session handshake and routing** (see D-005 in
   `DECISIONS.md`). The plan doesn't yet say how the worker learns its
   session id, how the control plane reaches a connected worker, where
   incoming worker messages go, or how the browser finds the session id.
   Update the spec and the plan before writing code.
3. **Task 2:** migration `00002` for `terminal_sessions`, with store methods in
   the Postgres and memory stores and contract tests.
4. Tasks 3–11, following the plan.

## Status page

A visual build-state report:
https://claude.ai/artifact/Fy1Q1pekzzQSibxDFcQJyg (private to the owner).
