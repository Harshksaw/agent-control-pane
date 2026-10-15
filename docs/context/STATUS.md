# Status

Last updated: 2026-10-14 (night)

## Where we are

- **Working on `main`:** worker registration, heartbeats and reconnect, and
  now the whole Phase 1 terminal, including the browser tab. The worker runs the agent
  in tmux and keeps the session across reconnects (Task 7); the control plane
  serves `/api/v1/sessions/:id/stream` and session discovery, and bridges
  browser viewers to the worker through the gateway (Task 10). The dashboard
  renders the terminal with reconnect and resync (Task 11, PR #19).
- **Current goal:** finish Phase 1 (the hand test), then accounts and worker
  joining (D-009), then the owner's domain (D-014). The whole journey, with diagrams, is in `docs/roadmap.md`.
- **Phase 1 progress:** Tasks 1–11 merged (PRs #8–#14, #17, #18, #19, and
  the review fixes in #20),
  checked end to end on this VPS in headless Chromium. Tasks 12 and 13 follow
  the first manual test.

## Open work

| Branch / PR | What | State |
|---|---|---|
| ~~PR #23~~ merged 14 Oct `auth/task3-crypto` | Auth Task 3: argon2id passwords, `rols_`/`rowk_` tokens, join codes, token masking in logs | Merged; review follow-up is PR #32 |
| PR #32 `auth/redaction-followup` | #23 follow-up: mask tokens in any logged value (headers, URLs, structs, `[]byte`, glued text); refuse password hashes with a salt under 8 or key under 16 bytes; rehash on any parameter change | Base `main`; independent of the stack. CI green; CodeRabbit's one finding (a panicking `MarshalJSON` could crash logging) fixed |
| PR #34 `auth/task12-e2e` (draft) | Auth Task 12 and Phase 1 Task 13: end-to-end tests in `go/internal/e2e` (real control plane via new `app.NewStack` on the memory store, real worker with the fake terminal): setup → join → stream → isolation → revoke; keystrokes/output; reconnect; tab opened while the worker is away | Stacked on #29; 20/20 runs under `-race`. Merge after #28/#29 |
| PR #35 `web/bind-loopback` | Dashboard binds `127.0.0.1` by default (`RO_WEB_HOST`): `next dev/start` bound every interface and port 3000 is open in this VPS's firewall, which would publish the API (no login on `main` yet) | Base `main`; small, merge soon |
| PR #33 `test/flaky-superseded` | Fix the race in gateway test `TestSupersededConnectionDoesNotReportWorkerGone` (test only) | Base `main`; 300/300 runs pass |
| PR #24 `auth/task4-accounts-service` (draft) | Auth Task 4: setup, login, logout, resolve, rate limit, admin create/reset | Review fixed 14 Oct (incl. the blocker), CI green. Ready for the owner |
| PR #25 `auth/task5-http-auth` (draft) | Auth Task 5: session on every API route, origin check, auth routes, OpenAPI, TS client | Stacked on #24. Review fixed 14 Oct: open streams close on logout/expiry/reset (1008 "signed out"); X-Forwarded-For limit documented (Caddy must front Next). CI green. **Merge with #31**: alone it leaves the dashboard with 401s and no sign-in page |
| PR #26 `auth/task6-ownership` (draft) | Auth Task 6: reads and the stream see only the caller's workers; foreign, unclaimed or unknown is 404 | Stacked on #25; #25 merged in 14 Oct. Unjoined workers become invisible until Tasks 7–9 let them join |
| PR #27 `auth/task7-join-codes` (draft) | Auth Task 7: join codes, the join exchange, revoke (disconnects the worker); limiter moved to `platform/ratelimit` | Stacked on #26. Review fixed 14 Oct: limiter counts before checking; re-join closes the old connection; forwarded host checked; IPv6 keyed by /64 |
| PR #28 `auth/task8-gateway-auth` (draft) | Auth Task 8: 401 before the upgrade without a live worker secret; hello must match it (`REASON_UNAUTHORIZED`) | Stacked on #27. Review fixed 14 Oct: a revoke before the hello still closes the connection; touch race is 401. **Merge with #29** |
| PR #29 `auth/task9-worker-join` (draft) | Auth Task 9: `ro-worker join`, `credential.json`, exit 3 on a revoked secret, state-dir lock | Stacked on #28. Review fixed 14 Oct: unauthorized hello exits 3; remote plain-http join needs `--allow-http` |
| PR #30 `auth/task11-ro-login` (draft) | Auth Task 11: `ro login` / `ro logout`, token in `cli.json` sent only to its server | Based on #25 (not the 6–9 stack); can merge right after #25. Review fixed 14 Oct, incl. the blocker (login timed out at the password prompt) |
| PR #31 `auth/task10-web-pages` (draft) | Auth Task 10: setup, login, sign out, add worker (pages by Gemini) | Based on #25 (merged in, not rebased); `lib/auth.ts` uses `@ro/api-client`. **Merge with #25.** `createJoinCode` calls the route directly until #27 adds it to the client (UI follow-up for Gemini/Codex, D-017). Playwright UI test not rerun: port 3199 held by a stale `next-server` (PID 1357152, from 12 Oct) the agent was not allowed to stop |
| `ci/harden-workflow` | CI: workflow_dispatch, main concurrency, build checks | 1 commit, local only (not pushed), no PR |
| CI steps for `lint:names` and `Install tmux` | `.github/workflows/ci.yml`. Not pushed: the agent's GitHub token has no `workflow` scope | Owner to add, e.g. on `ci/harden-workflow` |

Merged branches still to delete (13 Oct; the agent's delete was blocked by
the permission classifier, so the owner runs it): `auth/task1-schema-gate`,
`auth/task2-tables-store`, `phase1/task11-review-fixes`, locally and on
GitHub.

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

**Review of the open auth PRs (14 Oct):** findings in
`docs/context/log/2026-10-14.md`. **All backend findings are fixed** and
pushed (14 Oct, night), each branch merged into the next (#24 → #25 → #26
→ #27 → #28 → #29; #25 → #30); the #23 follow-up is PR #32. CI green on
#24 and #25; #26–#30 get CI when retargeted to `main`. Merge order is
unchanged. Still open for Gemini/Codex (D-017): the UI items in the log
(401 mid-session → `/login`, which a stream closed with 1008 now also
needs; the auth UI test's mock; `/login` → `/setup`). Gemini's Radix plan
(`ui/radix-primitives`) should pin `lucide-react` 1.56.0 and drop the
`minimumReleaseAgeExclude` it added.

## Next steps, in order

**Deploy plan proposed (14 Oct):** `docs/superpowers/plans/2026-10-14-deploy-on-domain.md`.
nginx instead of Caddy (nginx already serves five `*.harshsaw.ca` sites on
80/443), and nginx sends `/api/` straight to the control plane. **Owner to
choose P1–P6** there (host name, proxy, routing, database, worker, port
3000). Starts after the auth stack merges.

1. **First test by hand on the VPS**, privately over an SSH tunnel (no
   Tailscale needed; there is no login until D-009 ships, so nothing may
   listen publicly). Machine prep is done (12 Oct): tmux 3.4,
   Node 22.23 (rolldown's arm64 binding needs >=22.12), corepack fixed,
   scratch workspace at `~/ro-workspace`. Bind everything to `127.0.0.1`,
   tunnel the web port (`ssh -L 3000:127.0.0.1:3000 …`), set
   `RO_WEB_ORIGINS=http://localhost:3000` and `RO_WORKSPACE_DIR=~/ro-workspace`, and build the
   web app with the right `RO_CONTROL_PLANE_URL`: the rewrite target is fixed
   at `next build`. Port 8080 is taken on this VPS by another stack
   (`acp-hub-1`), so pick another `RO_CONTROL_PLANE_ADDR`. Then Tasks 12
   and 13. Task 13 runs the worker with `daemon.RunWithBackend` and the fake
   in `worker/session/sessiontest`, and should cover a tab that opens while
   the worker is still announcing.
2. **Auth plan approved** (D-015, 12 Oct). Tasks 1 and 2 merged (PRs #21,
   #22); Task 3 in review (PR #23); Tasks 4 and 5 done as draft PRs #24
   and #25, stacked. Tasks 6–9 are draft PRs #26–#29, each stacked on the
   one before; Task 11 is draft PR #30 on #25. Task 10 is draft PR #31
   on #25. Left: Task 12 (end to end, needs all).
   **Merging:** the owner asked (13 Oct) to keep committing and merging, but
   the agent's `gh pr merge` is blocked by the permission classifier ("merge
   without review"), so the owner merges, in order: #23, #24, then #25 with
   #31, then #30, #26, #27, then #28 with #29. Retarget each next PR to `main` as
   its base merges.
   **For the domain deploy (D-014):** the reverse proxy must send both
   `/api/v1/*` and `/worker/v1/*` to the control plane; workers dial
   `wss://<domain>/worker/v1/connect`. The join command the dashboard shows
   is `ro-worker join --server https://<domain> --code …`.
   Do the Phase 1 manual test before #25 merges: after it, the dashboard
   needs Task 10's sign-in pages.
   Task 10 (web pages) runs in parallel with Gemini against a mock.
3. **Build accounts and worker joining** (D-009), Tasks 1–12 of
   `docs/superpowers/plans/2026-10-12-accounts-and-worker-joining.md`. Then
   deploy on the owner's domain. Nothing is public before this merges.
4. **Worker state-dir lock.** Two `ro-worker` processes with one identity
   replace each other's connection about every 0.4 s, forever (seen 12 Oct).
   A lock on `RO_WORKER_STATE_DIR` would make the second refuse to start.
   Folded into Task 9 of the auth plan (`ro-worker join` writes there too).
5. **Flaky gateway tests** (Task 9 code, seen during Task 10): under heavy
   parallel load `TestSupersededConnectionDoesNotReportWorkerGone` failed
   once on unchanged `main`, and `TestReplacedConnectionCannotForwardOrReceive`
   once. Both are timing-sensitive; worth a separate look.

Risks found ahead (browser WebSocket through the Next.js proxy and origin
check, no login until D-009, Claude Code's first sign-in): `docs/roadmap.md` §6.

## Product integration backlog (after the current delivery sequence)

The open-source assessment is in
`docs/research/2026-10-13-open-source-fit.md`; the staged order and acceptance
gates are in `docs/roadmap.md` §8 (D-016). Native Codex terminal support, an
ACP compatibility spike, then managed-run state/recovery design and a first
supervised run with worktrees, Moby and a diff review surface are worth
planning. River is conditional on durable dispatch; gVisor/VM isolation,
OPA and additional providers have explicit later triggers. No libraries
were installed, prototypes run, schemas approved or implementation tasks
marked complete by this review. The Phase 1 hand test and auth remain next.

For the agent that plans this phase:
`docs/research/2026-10-13-managed-run-planning-brief.md` (reading order,
what ACP does and does not cover, corrections to the outside proposal, the
questions the plan must answer, and the documents it should produce).

Working rule (from the owner): doc-only changes go straight to `main`; PRs are
for real code changes. Status, roadmap and log updates go to
`main` too, never into code PRs (D-012).

Local Postgres for the store contract tests: `task infra:up`, then
`RO_TEST_DATABASE_URL=postgres://ro:ro_dev_password@127.0.0.1:5432/remote_orchestrator_test?sslmode=disable`.

## Status page

In the repo: `docs/roadmap.md` (Mermaid diagrams, renders on GitHub).

Visual pages, private to the owner:
- Auth plan (D-009: the three locks, flows, tables, choices A1–A5):
  https://claude.ai/artifact/F3EUWbGo69m72bfFUNFpUh
- Today's focus (12 Oct: Task 11, the hand-test checklist, drift found):
  https://claude.ai/artifact/4gaKtCPXX8jzfzmGhLA3S5
- Codebase guide (folder map, how the programs connect, the new registry and
  worker writer explained): https://claude.ai/artifact/TAbLqhVdDh9msz31us6T8N
- Phase 1 build map: https://claude.ai/artifact/VzHic4JkcJVRbE3vJAV8zS
- Earlier build-state report: https://claude.ai/artifact/Fy1Q1pekzzQSibxDFcQJyg
