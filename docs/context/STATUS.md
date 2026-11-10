# Status

Last updated: 2026-11-09, after #188 (rewritten short; the full running
history up to `ce78d19` is in `docs/context/archive/STATUS-to-2026-11-09.md`,
and day by day in `docs/context/log/`).

Keep this file short: the current state, what is open, what is next. History
goes in the log, reasons in `DECISIONS.md`.

## Where we are

- **Live:** `https://cockpit.harshsaw.ca` runs `main` at `ce78d19`
  (deployed 9 Nov 19:50Z; every green commit on `main` deploys itself,
  D-040). Workers are offered **v0.7.0** (8 Nov). This VPS's own worker is
  v0.7.0.
- **CI and releases:** on the VPS (D-036). `ro-ci` posts the five required
  checks; `ro-release` builds, signs, publishes and deploys `v*` tags. All
  five are green on `ce78d19`.
- **Open PRs: none.** #184–#188 merged 9 Nov: Remove this worker (R4, #184,
  #186), the run's sign-in (A0b, D-077, #185, #187), workspace memory
  (D-078, #188).
- **Built and on `main`:**
  - The browser terminal (tmux on the worker, reconnect, snapshot), accounts,
    open sign-up, browser connect, join codes.
  - Agents: Claude Code, Codex, OpenCode, and a plain shell (D-075); several
    at once, one per folder, in tabs (D-035); the Home agent v1 with its MCP
    tools (D-046, Linux only).
  - The workspace: read-only file browser (D-047), Markdown pane (D-076), the
    context slot `.ro-context/` (D-069), worker controls and self-update
    (D-056, D-057), AI usage per worker (D-058), rename, icons, remove (D-060),
    tab names and the last view on every device (D-078).
  - **Supervised runs, backend complete (A0–A10):** ACP executor with a
    worktree or the run user's clone, systemd scope per execution, the
    separate `ro-run` user (D-049), approvals (D-067), diffs pulled through
    and never stored (D-068.4), the runs API (`/api/v1/runs`, D-066), and the
    run's sign-in (D-077). **Off by default** (`RO_MANAGED_RUNS`, D-062).
    Claude Code and Codex only; OpenCode has no ACP adapter.
- **Not built:**
  - **The Run UI.** The web app calls none of the runs or approvals
    endpoints, so the dashboard can't start a run, answer an approval or
    show a diff. This is the product's core screen (`docs/product.md`).
  - Tags and notes UI (dashboard spec §13 N3; the API exists).
  - Dashboard Phase 1.5 except U14 and U18 (U11–U13, U15–U17).
  - Email verification and password reset (before sign-up is advertised).
  - The Home agent's delegation tools.
  - The `ro` CLI's `project`, `objective`, `workers`, `logs`, `approve`
    (listed, no handler).
  - The Python context engine (health endpoints only; not deployed, so the
    system status always reports it unavailable).

## Next steps, in order

1. **Owner: tag v0.8.0** on `main` (34 commits since v0.7.0, including the
   run's sign-in, remove worker, workspace memory). The tag push is refused
   to Claude Code here.
2. **Owner, after v0.8.0, on each worker that should run Claude
   supervised:** run `claude setup-token`, then paste the token into
   `ro-worker sign-in claude-code` as the worker's user (don't pipe one into
   the other; it hides the sign-in link). Update each worker once on its
   machine.
3. **Owner decides: turn supervised runs on by default?** D-062 said the
   default flips when A0 and A7 are done; both are. The later condition "A0b
   released" was added in STATUS without a decision. Record the answer as a
   decision (on, or on per worker first).
4. **Run UI** (plan `2026-10-15-supervised-runs.md` B2–B4; Claude Code under
   D-037): runs list and New run, the review page (task, outcome, stop
   reason, wall clock, usage, approvals, timeline, diff; "five seconds to
   understand"), approvals inbox. Needs a short design first.
5. **Host hardening** (see Known risks): deploy builds off `ubuntu`,
   a signed first install, production Postgres in its own container.
6. Tags and notes UI (N3), the rest of Dashboard Phase 1.5.
7. Email verification and password reset.

## Owner actions still open

- Tag v0.8.0 (step 1) and the decision in step 3.
- Replace the classic CI token with the fine-grained one (this repository
  only; Commit statuses read/write; Contents, Pull requests, Metadata read).
  Delete the old GitHub secrets, variables and `downloads` environment.
- Choose a time to move production's database into its own container
  (`infra/deploy/containers.md`, D-054, review F-20).
- CB1's repeat with a real `ro-run` here (needs root:
  `sudo ro-worker setup-run-user --worker-user <user>`), and the A0 probe
  re-run as `ro-run` (spends model quota).
- Install CodeBurn only on workers that should show Claude Code's plan
  windows (usage itself no longer needs it).
- Local leftovers from 9 Nov's PRs, all merged: local branches
  `runs/a0b-followup`, `runs/a0b-followup-wt`, `runs/a0b-sign-in`,
  `ui/remove-worker` and four `worktree-agent-*`; worktrees `~/acp-a0bf`,
  `~/acp-r4` and four under `.claude/worktrees/`; remote branches
  `runs/a0b-followup`, `runs/a0b-sign-in`, `ui/remove-worker`,
  `ui/remove-worker-followup`, `ui/workspace-memory`. Deleting them needs
  the owner's word.

## Questions for the owner

- **Who builds UI?** D-037 suspended D-017 ("Claude Code builds UI until the
  owner hands it back"); D-065 says D-017 "stands generally"; D-076 and
  D-078 then had Claude Code build UI again. A one-line decision would settle
  it before the Run UI starts.

## Known risks (checked 9 Nov)

- **`ubuntu` builds production.** `infra/deploy/install.sh` builds the Go
  binaries and runs `pnpm install` as `ubuntu` (passwordless sudo, docker),
  and `/opt/remote-orchestrator/bin` is owned by `ubuntu`, so the sandboxed
  service users (D-061, applied 3 Nov) run binaries `ubuntu` can replace;
  `migrate` runs one as root. This VPS's own `ro-worker` and CodeBurn also
  run as `ubuntu` (review F-01).
- **First install is checksum-only.** `scripts/install.sh` checks
  `SHA256SUMS` but not its signature, and its root branch runs the
  downloaded `ro-worker` as root. Self-update does check the signature.
- **Release signing key** is passed in the environment to `go run` of the
  tag's own code (`infra/ci/ro-release-build:85`); safe only because a tag
  must be on `main` with five green checks.
- **CI runs every open PR's code** on the production host, with no author
  filter (`go/internal/ci/github.go:122`); the repository is private, so
  this is limited to collaborators. `ro-ci-run` can reach loopback Postgres.
- **Production Postgres shares a container** with old dev databases, in a
  compose project from `/tmp` (F-20).
- **Supervised runs** fetch the ACP adapters with `npx -y` at run time
  (version pinned, no integrity hash); scopes have no memory, CPU or task
  limit (wall clock is the only hard limit, D-025).
- **The generated-code check** (`git diff --exit-code`) misses newly
  created generated files.
- **Single instance:** the gateway registry, connect requests, usage and
  update reports live in the control plane's memory; a restart loses pending
  connects.

## Cleanup backlog (code; small, for the next code PR in each area)

- Go: 12 doc-only stub packages nothing imports (`controlplane/approvals`,
  `leases`, `objectives`, `checkpoints`, `realtime`, `scheduler`,
  `worker/artifacts`, `worker/filesystem`, `domain/artifact`, `knowledge`,
  `objective`, `project`; plus the README-only `artifact/v1` proto); `problem()`
  defined five times with two error shapes (`api.go:564`,
  `terminals/stream.go:218` lack `code` and `Cache-Control`); stale comments
  (`worker/git/doc.go:6`, `domain/approval/policy.go:40`, `app.go:302`,
  `executor/acpclient.go:139`, the route list atop `api.go`); `cmd/ro` links
  the whole worker through `daemon.LoadConfig`.
- Web: `SessionTerminal`/`useSession` in `app/session-terminal.tsx` are
  unused; `lib/auth.ts:104` fetches join codes by hand though
  `api.createJoinCode` exists; `/` polls `listWorkers` twice and every
  worker's sessions on each poll; the Playwright suites are not part of
  `task test`.
- Names: the OpenAPI title and the root `package.json` still say "Remote
  Orchestrator".

## Local development

Postgres for the store contract tests: `task infra:up` (the `ro-dev`
container on **:5440**; :5432 is production's, never recreate it, D-054),
then `RO_TEST_DATABASE_URL=postgres://ro:ro_dev_password@127.0.0.1:5440/remote_orchestrator_test?sslmode=disable`.

Working rule (from the owner): doc-only changes go straight to `main`; PRs
are for real code changes. STATUS, roadmap and log updates go to `main`,
never into code PRs (D-012).

## Status pages

In the repo: `docs/roadmap.md` (Mermaid diagrams, renders on GitHub).

Visual pages, private to the owner (older snapshots):
- Auth plan (D-009): https://claude.ai/artifact/F3EUWbGo69m72bfFUNFpUh
- Codebase guide: https://claude.ai/artifact/TAbLqhVdDh9msz31us6T8N
- Phase 1 build map: https://claude.ai/artifact/VzHic4JkcJVRbE3vJAV8zS
