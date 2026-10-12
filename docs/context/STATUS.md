# Status

Last updated: 2026-10-11

## Where we are

- **Working on `main`:** worker registration, heartbeats and reconnect.
  Postgres has `workers`, `worker_sessions`, `events` and `terminal_sessions`.
  The worker protocol carries the session messages and feature negotiation.
  The Phase 1 building blocks are in: pty and tmux control, the agent
  adapter, the worker's single writer and router, the terminals service and
  the gateway registry. Nothing wires them together yet (Tasks 7 and 10).
- **Current goal:** Phase 1, a browser terminal for one agent session on the
  VPS. The whole journey, with diagrams, is in `docs/roadmap.md`.
- **Phase 1 progress:** Tasks 1–6, 8 and 9 merged (PRs #8–#14). Tasks 7 and
  10–13 are not started; Tasks 7 and 10 are unblocked.

## Open work

| Branch / PR | What | State |
|---|---|---|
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

1. **Tasks 7 and 10, in parallel.** Both are unblocked now that #10–#14 are
   merged. Then Task 11 (browser). Order and dependencies:
   `docs/roadmap.md` §3. Carry these review follow-ups:
   - Task 7: call `pty.Session.Wait` exactly once for every `Start`, on pty
     EOF and on `Close`. `Close` alone leaves a zombie process (CodeRabbit on
     #11).
   - Task 10: `terminals.RecordInput` does not check that the session exists
     or is live. Fine while the bridge only records input for sessions it
     resolved with `WorkerOf`; add the check if that changes (CodeRabbit on
     #13).
   - Owner: the CI `Install tmux` step (YAML in Task 4 Step 9 of the plan).
     The runner image has tmux today (the tmux tests ran and failed there on
     the missing `TERM`), so the step only guards against the image dropping
     it and the tests skipping silently.
2. **First test by hand on the VPS**, then Tasks 12 and 13.
3. **Deploy v0** to the VPS over Tailscale only (proposed, `docs/roadmap.md`
   §7; not yet a recorded decision).
4. **Accounts and worker joining** (D-009): email and password login, one-time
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
