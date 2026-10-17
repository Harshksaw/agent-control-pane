# Status

Last updated: 2026-10-16 (evening: review of the open PRs, #46 mode fix, worktree cleanup)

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
- **Branches (checked 16 Oct):** PRs #39–#47 are open, including five
  draft supervised-run PRs. `main` is checked out in `.worktrees/main-docs`;
  the repository root is `ui/radix-primitives`, 90 commits behind
  `origin/main` with two unique documentation commits and uncommitted UI
  work. `runs/a8-service` also has unfinished work and two unpushed commits.
- **Fresh checks on `origin/main` at `a489d3d` (16 Oct):** the full Go
  suite with `-race -count=1`, PostgreSQL store contracts against the test
  database, all 58 TypeScript tests, frontend type checks, and all 12 Python
  tests passed. Several Go and Python packages remain explicit placeholders;
  passing import/health tests do not make supervised runs or the context
  engine's planned features ready. The live terminal hand test remains.
- **Current goal:** the Phase 1 hand test, then deploy on the domain
  (D-014), then supervised runs (roadmap §8, D-016).

## Open work

| PR / branch | What | State |
|---|---|---|
| PR #39 `deploy/infra-files` | nginx site, systemd units, backup timer, env templates, `check.sh` for the D-014 deploy | For review; app and TLS stages installed on 15 Oct after P1–P6 were settled (D-019). Owner setup and worker enrollment remain. High-effort review's 5 findings fixed |
| PR #40 `spike/acp-compatibility` | ACP compatibility spike (roadmap §8 item 2): both Go SDKs × 11 mock scenarios (22/22 pass), real Claude/Codex adapters handshake-only (no quota spent) | For review. CodeRabbit's last thread fixed (unverified cleanup shown as such). Finding: neither SDK guarantees the agent's process tree is gone. Recommendation: Caelis SDK + a cgroup per execution. Real-prompt checks need the owner's go-ahead (plan task A0) |
| PR #41 `design/supervised-runs` | Supervised runs, for approval: state-model proposal (AgentRun, Execution, ApprovalRequest), new `failure-model.md`, design spec, task plan | For review. Revised after a high-effort review (fencing, worker death, approvals, replay, tamper-evidence), then for CodeRabbit: a per-process `instance_id` fences a copied state directory (F12), and a restarted worker records backstop timeouts as `limit_reached`. Owner decides spec §13 (D-0xx-a…h), allows plan task A0 (spends quota), and enables lingering on this VPS. Its red Go check is the race #42 fixes |
| PR #42 `fix/announce-gap-offline` | A tab opened while its worker announces was told "worker offline" (the e2e failure on #41). The bridge now counts announces in flight; such a tab waits | **Reviewed 16 Oct: ready.** Merge blocked only because the branch is behind `main` (doc commits). Owner updates the branch and merges; the agent's auto mode refused to |
| Draft PRs #43–#47 | Supervised runs: A2 domain, A3 store/migration, A4 protocol/fencing, A5 executor, A6 stopping | Open and unmerged. Stacked on `design/supervised-runs`, A2 or A5; none of this functionality is on `main`. Reviewed 16 Oct (#43–#46; findings in log 2026-10-16). **#46's mode-pin bug is fixed** (`69fb016`). **#47 must merge `runs/a5-executor` in**: without that fix, A6 stops every run whose agent starts outside the pinned mode |
| `runs/a8-service` (local worktree) | Supervised-run control-plane service and routes | No open PR at audit time. Two unpushed commits, one modified tracked file and six untracked files; preserve the unfinished work |
| `ci/release-packages` (local, D-020) | Release workflow: build every platform on a `v*` tag, smoke-test `install.sh`, publish to `cockpit.harshsaw.ca/downloads`. The server side (nginx `/downloads/`, the `ro-release` upload account) and the GitHub secrets, variables and `downloads` environment are set up | Push refused: the token lacks `workflow` scope. Owner runs `gh auth refresh -h github.com -s workflow` |
| `ci/harden-workflow` (local) | CI: workflow_dispatch, main concurrency, build checks; plus the `lint:names` and tmux CI steps | Owner to push (token scope) |
| `ui/radix-primitives` (Gemini, local, uncommitted) | Radix/Lucide in `@ro/ui` | Gemini's. Pin `lucide-react` 1.56.0 and drop its `minimumReleaseAgeExclude`. The stray `af98849` STATUS commit on it is the owner's call |

Old agent worktrees: `.claude/worktrees/agent-a297f0fe5e3b8cc04`, `task6` and
`task8` still hold 21, 27 and 31 staged changes (Go deletions and reversions,
heads already on `main`). They were left untouched; the owner decides.

Worktrees (16 Oct evening): `announce-gap` and the `/tmp` buildcheck were
removed, and the merged branch `terminals/announce-gap` was deleted. Eight
more are clean, with every commit on GitHub or on a local branch (`a2-domain`,
`a4-protocol`, `a5-executor`, `acp-spike`, `deploy`, `design`, `main-docs`,
`release`). The owner asked to remove them; the agent's auto mode refused,
so the owner runs `git worktree remove` for them. Keep `a8-service`
(uncommitted work). Folder names are stale: `a2-domain` holds A3 and
`a5-executor` holds A6.

**Review order (one at a time):** #42, then #40, then #39 (fix its doc
conflict), then decide #41. Leave #43–#47 until #41 is approved, then fix
their findings in stack order: #43 → #45, #44 → #46 → #47.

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
   - The script is now `infra/deploy/install.sh` on #39
     (`RO_HOST=… install.sh app|tls|worker CODE|update`).
3. **Supervised runs:** review #41 (state model, failure model, spec, plan)
   and #40 (spike). Approve or change spec §13, allow A0, then Milestone A.
4. **UI follow-ups for Gemini/Codex (D-017):** a 401 or a stream closed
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
marked complete by this review. Since then: the Codex terminal adapter merged (#36, 15 Oct); the spike and
the design are in progress (Open work above).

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
