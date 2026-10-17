# Status

Last updated: 2026-10-17 (DeepSeek review; supervised runs approved as D-021–D-028; F-04 fixed on a branch; production Postgres incident)

## Where we are

- **On `main`:** the whole Phase 1 terminal (tmux on the worker, the browser
  tab, reconnect), **and all of auth (D-009)**: setup, login and logout, a
  session on every API route, ownership, join codes, worker credentials on
  the gateway, `ro-worker join`, `ro login`/`logout`, and the dashboard's
  sign-in and Add worker pages (Gemini). End-to-end tests cover auth and the
  terminal (`go/internal/e2e`, auth Task 12 and Phase 1 Task 13). **Codex**
  runs as a second terminal agent (`RO_AGENT=codex`, #36).
- **Merged 15 Oct:** #24–#38. Tasks 7–9 had been merged into already-merged
  stack branches and so missed `main`. #37 landed them; checked with
  `git merge-base --is-ancestor`.
- **Merged 16–17 Oct:** #39 (deploy files), #40 (ACP spike), #41
  (supervised-runs design) and #42 (announce-gap fix) into `main`.
  **#43–#47 (A2–A6) merged too, but not into `main`:**
  - #43, #44 and #46 went into `design/supervised-runs` after #41 had
    already merged it.
  - #45 went into `runs/a2-domain` after #43 had merged it.
  - #47 went into `runs/a5-executor`.

  It is the same trap as auth Tasks 7–9 (#37). **Before merging a stacked
  PR, check its base is `main`.**
- **Review, 17 Oct:** `docs/reviews/2026-10-17-deepseek-review.md` (DeepSeek
  V4.1, read-only, by the playbook; uncommitted in the repository root, for
  the owner to commit). The baseline is green and auth is
  clean. The worst findings:
  - **F-01 (host):** `ubuntu` runs every service and the agent, and is in
    `sudo` (passwordless), `docker` and `adm`.
  - **F-02:** the runs tables were unapproved. Now approved, D-021.
  - **F-04:** a gateway WaitGroup race. Fixed on a branch.
  - **F-20:** dev compose and production share one Postgres container.
- **Incident, 17 Oct 15:49Z:** a review sub-agent ran `task infra:up`,
  which recreated `remote-orchestrator-postgres-1`, the container that
  hosts `ro_prod`.
  - `ro_prod` came through intact (same volume, migrations 1–3).
  - The container lost its `--restart unless-stopped` policy and now
    belongs to a compose project in `/tmp/opencode/ro-fresh`.
  - **Owner runs:** `docker update --restart unless-stopped
    remote-orchestrator-postgres-1` (the agent's auto mode refused).
- **Branches (17 Oct):** the repository root is on `main`, with untracked
  UI files and `backups/`. There are no open PRs. Two local branches are
  ready to push (the owner pushes; the agent's auto mode refuses):
  - `runs/land-a2-a5` (`6f872e8`): merges A2–A6 and `main`.
  - `runs/a6-stop-hardening` (`813e118`): two #47 fixes on top of it.

  PR descriptions are in `.worktrees/land-runs-PR.md` and
  `.worktrees/stop-hardening-PR.md`.
- **Fresh checks on `origin/main` at `a489d3d` (16 Oct):** the full Go
  suite with `-race -count=1`, PostgreSQL store contracts against the test
  database, all 58 TypeScript tests, frontend type checks, and all 12 Python
  tests passed. Several Go and Python packages remain explicit placeholders;
  passing import/health tests do not make supervised runs or the context
  engine's planned features ready. The live terminal hand test remains.
- **Current goal:** the Phase 1 hand test, then deploy on the domain
  (D-014), then supervised runs (roadmap §8, D-016).

- **Merged 16 Oct: PR #39**, production deployment files, including nginx
  validation rollback, worker startup/restart checks and DNS-zone discovery.
  Independent review and all required CI checks passed; no live deployment
  was run as part of the merge.

## Open work

| PR / branch | What | State |
|---|---|---|
| `runs/land-a2-a5` (local, `6f872e8`) | Lands A2–A6 (#43–#47) on `main`. Merges only, all clean | **Owner pushes and opens the PR to `main`.** No longer blocked by the table rule: the tables were approved 17 Oct (D-021). Still inert until A7/A8 wire the worker's reconnect side (review F-22). Before A6 was added: full Go suite `-race` with Postgres (41 contract cases, 0 skipped), lint and `task generate` clean. With A6: worker suite `-race -count=2`, real systemd scope tests not skipped |
| `runs/a6-stop-hardening` (local, `813e118`) | Two #47 review fixes: a scope stop also kills and counts processes tagged with the execution's id (a process can move itself out of the scope's cgroup), and falls back to `cgroup.kill` when `systemctl kill` fails, logging why | **Owner pushes; PR against the landing branch,** then retarget to `main`. Both new tests fail on the old `Stop` and pass now |
| `fix/gateway-drain-race` (local, `36c48fe`) | Review F-04: the gateway counted a connection after the upgrade, so `conns.Add` could race `Drain`'s `Wait`. It now counts before the upgrade, under a mutex, and returns 503 once draining | **Owner pushes; PR to `main`.** The new test failed 20 of 20 runs on the old code and caught the race once. The gateway package passes `-race -count=150`; full suite and lint clean |
| Open review findings, A2–A6 | Listed in log 2026-10-16 (#43–#46) and 2026-10-17 (#47) | To fix after landing. Worst open ones: approvals attributable to another account (A3); execution/approval reads not scoped by account (A3); symlinks not resolved by the worktree check (A2); a torn event-buffer write can reuse sent seqs (A5); ended executions keep a file and a goroutine (A5); the agent inherits `SSH_AUTH_SOCK`, `GH_TOKEN` and the user bus (A5/A6) |
| `#41` follow-ups | Spec §13 is approved and recorded as D-021–D-028 (17 Oct); `state-model.md` is marked approved. Two CodeRabbit threads were open at merge: a recovery report claims `verified` without a confirmed stop (F5), and nothing keeps the agent from the host's `gh` token (`~/.config/gh/hosts.yml` is readable by `ubuntu`, which runs `ro-worker`) | The credential boundary is designed before real-agent runs (A0). The review rated #41-1 (F5) fixed on the runs branch |
| `runs/a8-service` (local) | Supervised-run control-plane service and routes | WIP commit `b5585ce` holds the uncommitted work (16 Oct). Not pushed (GitHub has `2f114c3`); no PR |
| `ci/release-packages` (local, D-020) | Release workflow: build every platform on a `v*` tag, smoke-test `install.sh`, publish to `cockpit.harshsaw.ca/downloads`. The server side (nginx `/downloads/`, the `ro-release` upload account) and the GitHub secrets, variables and `downloads` environment are set up | Push refused: the token lacks `workflow` scope. Owner runs `gh auth refresh -h github.com -s workflow` |
| `ci/harden-workflow` (local) | CI: workflow_dispatch, main concurrency, build checks; plus the `lint:names` and tmux CI steps | Owner to push (token scope) |
| `ui/radix-primitives` (Gemini, local, uncommitted) | Radix/Lucide in `@ro/ui` | Gemini's. Pin `lucide-react` 1.56.0 and drop its `minimumReleaseAgeExclude`. The stray `af98849` STATUS commit on it is the owner's call |

**Worktrees (17 Oct):**
- All the old ones are gone. The three `.claude/worktrees`
  (agent-a297…, task6, task8) were saved first as patches in
  `~/worktree-archive/2026-10-16/`. Each holds a `.staged.patch` and a
  `.HEAD`, and each patch applies cleanly to its commit.
- `.worktrees/land` holds the two branches above. `.worktrees/docs` is used
  for docs on `main`.

**Branches to delete:**
- **Now:** `deploy/infra-files`, `spike/acp-compatibility` and
  `fix/announce-gap-offline`. Their contents are on `main`.
- **After the landing PR merges:** `design/supervised-runs`,
  `runs/a2-domain`, `runs/a3-store`, `runs/a4-protocol`, `runs/a5-executor`
  and `runs/a6-stopping`.
- **Ask the owner first:** `dev`, an old `main` commit created on 16 Oct.

**Order:** push and merge the landing PR into `main`. Retarget the
stop-hardening PR to `main` and merge it. Fix the remaining A2–A6 findings
one PR at a time. Then A7/A8.

## Next steps, in order

1. **Phase 1 hand test on the VPS** (owner), now with login: SSH tunnel to
   `127.0.0.1:3000` (the dashboard binds loopback, #35), set up the first
   account, Add worker, `ro-worker join`, open the terminal. Port 8080 is
   taken here (`acp-hub-1`). Checklist: Phase 1 plan "Manual verification"
   and the auth plan's list.
2. **Deploy (D-014, D-019), in progress at `cockpit.harshsaw.ca`:**
   - **Done 15 Oct:** the app stage is installed from `main`, with #39's
     files, under `/opt/remote-orchestrator`.
     - The control plane (127.0.0.1:8180) and the dashboard
       (127.0.0.1:3000) run as systemd units.
     - The database is `ro_prod` in the existing Postgres container, which
       now has `--restart unless-stopped`. Migrations 1–3 are applied.
     - The nightly backup timer is on; the first dump is written.
   - **Done 15 Oct, later:** DNS fixed in IONOS. The `tls` stage got a
     Let's Encrypt certificate (renewal dry run passes), installed the
     nginx site and closed port 3000. **https://cockpit.harshsaw.ca is
     live**; headless Chrome renders `/setup`.
   - **Waiting on the owner:** `/setup` (token in `journalctl -u
     ro-control-plane`), then Add worker, then the `worker` stage.
   - **Production is behind:** it runs `b7561d8` (started 15 Oct), without
     #39's final installer fixes or #42. Update it with
     `RO_HOST=cockpit.harshsaw.ca infra/deploy/install.sh update`; that
     restarts the live services.
   - The VPS is ready for managed runs (checked 17 Oct):
     - cgroup v2, with `cpu memory pids` delegated to the user.
     - Lingering is on.
     - `systemd-run --user --scope` works, and stopping a scope kills a
       `setsid` child.
     - Three failed test scopes make `systemctl --user` show "degraded";
       `systemctl --user reset-failed` clears them.
3. **Supervised runs:** land A2–A6 (Open work) and fix their findings.
   Spec §13 is approved (D-021–D-028). Allow A0 (spends quota) only after
   the credential boundary is designed.
4. **Before the deploy's `worker` stage (review F-01):** run `ro-worker`,
   and so the agent, as a dedicated user outside `sudo`, `docker` and
   `adm`. Today an agent prompt runs with `ubuntu`'s passwordless sudo.
   Separate production Postgres from the dev compose stack (F-20).
5. **UI follow-ups for Gemini/Codex (D-017):** a 401 or a stream closed
   with 1008 "signed out" should go to `/login`; the setup form's token
   placeholder says `7Q4M-2XRA`, but the real token is 32 hex characters; `/login` → `/setup` while
   setup is open; the auth UI test's mock to match the API; Phase 1 Task 12
   (the activity dot).

Risks found ahead: `docs/roadmap.md` §6.

## Product integration backlog (after the current delivery sequence)

The open-source assessment is in
`docs/research/2026-10-13-open-source-fit.md`; the staged order and acceptance
gates are in `docs/roadmap.md` §8 (D-016). Native Codex terminal support, an
ACP compatibility spike, then managed-run state/recovery design and a first
supervised run with worktrees, Moby and a diff review surface are worth
planning. River is conditional on durable dispatch; gVisor/VM isolation,
OPA and additional providers have explicit later triggers. No libraries
were installed, prototypes run, schemas approved or implementation tasks
marked complete by this review. Since then: the Codex terminal adapter merged (#36, 15 Oct); the spike (#40)
and the design (#41) merged 16 Oct; A2–A6 are being landed (Open work above).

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
