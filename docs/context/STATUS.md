# Status

Last updated: 2026-11-08 (**No open PRs. #183, #172 and #171 merged** on five green checks each, in that order, each brought up to date with `main` first: **#183** (Zustand for the workspace's agent-tab state, D-074) as `97fba4d`; **#172** (a plain shell terminal beside the agents, on unless the worker sets `RO_SHELL=off`; its decision renumbered **D-075**) as `bade9a6`, with its adoption test fixed to read both announces in any order (it failed about 1 run in 15; 0 in 50 after); **#171** (Markdown preview, and files open in tabs in a pane beside the terminal; renumbered **D-076**) as `e4ae686`. #171's merge with the context slot kept `main`'s drop, paste, sensitive-question listener, Insert and context strip whole inside the new split layout; context slot check 28 now closes the file with the pane's close button, since beside the terminal Esc is the agent's (D-076). All 12 browser suites passed on #171 before the push. **v0.7.0 released and deployed** (tag on `59a0663` at the owner's word, after its five checks were green): built for linux/darwin amd64/arm64, smoke-tested, signed, published, `LATEST` set, and deployed. Production then deployed the docs commit `1d90dc6` on green (automatic, D-040); `DEPLOYED_INFO` reads `ref=1d90dc6`, `worker_release=v0.7.0`. Workers now get C2 and the plain shell (#172 is a worker change): **update each worker once on its machine**. Earlier: **Context slot: C1-C8 on `main`, and #181 merged** as `fbf4a97` on five green checks. #181 (`context/c6-round9`) carried round 9's fixes onto #180's code: the worker's sensitive question could still be answered Add anyway after a click outside it, or on its text, a pause, then Tab, Tab, Space (checks 34d, 34e); after a cut upload the next file was refused as full (check 37); and a stored file under a name the worker cleaned was called full (check 37b). Each check was seen failing without its fix; suite 43/43, web unit 323/323. **#182 merged** as `46be333` on five green checks (Codex's `b696abc` from #180's review): Cancel during a dropped upload's recovery listing no longer hangs the upload queue; check 12b seen failing without it. **Open: #183** (`ui/zustand-workspace`, D-074): Zustand's first slice, the workspace's agent-tab state in one scoped store per worker, with the reducer still the transition authority and only the two existing persisted lists kept; web typecheck, lint, 328 unit tests, build and the affected browser suites pass. **Next:** **v0.7.0** (owner's tag) so workers get C2; update workers. Earlier today: C5 (#176) `7374836`; #177 (C3 timing tests) `29e6fb1`. **C6 (#175) merged by the owner at its round-7 head `6d529fd`** (`85638e6`). **C7 (#178, clipboard paste and panel polish) merged** as `f5c7b05` on five green checks. **C8 (#179, install guide, state-model notes, roadmap, and real-agent PDF trials) merged** as `5b5ad65` on five green checks. All three agents (Claude Code, Codex, and OpenCode) verified against `/tmp/pdf-trial/test.pdf`. **#180 (`context/c6-followup`) carries the C6 fixes onto `main`:** the worker's sensitive question asked mid-typing (each key restarts the settle, Tab held, a key after a click outside refocuses Don't add); a dropped connection says slot full when the refreshed list says so, without counting the upload's own part file or a file already listed. Checks 34-37, each seen failing without its fix; suite 40/40 on `main` + fixes. Also open: #171 (Markdown preview, split pane), #172 (plain shell terminal), both with merge conflicts. Earlier, 6 Nov: **Context slot: C1-C4 on `main`.** **C2 (#165) merged** as `f88462b` (third challenge PASS; plain merge on five green; one Go run flaked on C3's 150 ms timing tests under load and passed on `ro-ci run`). **C4 (#174) merged** as `8f4fd71`, **deployed**, and **the nginx site applied by the owner** 6 Nov 19:26 PST: a 2 MiB upload to the route now gets the control plane's 403 (not nginx's 413), other routes keep 1 MiB, and the access log holds no folder or name. **C6 (#175)**: rounds 1-3 NOT PASS (each a HIGH where Insert took the focus mid-prompt); round 3's fix narrows the rule to the + flow only (`a6979f3`, head `f38d680`); round 4 running. **Next:** C5 (end-to-end), with #165's two NITs (stale `FeatureContextSlot` comment; worker `maxRemoving` 2 vs C3's 4); harden C3's timing tests `TestABodyShorterThanDeclaredIsAnError` and `TestNoProgressEndsTheUpload` (flaked under load). Then C7 (paste a file into the terminal), C8 (docs), and v0.7.0 so workers get C2. Earlier: **Context slot (D-069): C4 was PR #174** (`context/c4-nginx`, head `1e2bf34`): the nginx location for the upload, and a fix the test found: Next's rewrite cut proxied bodies at 10 MB, now `51mb` (D-072). Through Next a refusal of a large body sometimes arrives as a connection reset; C6 must handle it (spec §4.6). **#174's challenge PASSED** (no HIGH; two MEDIUMs and four LOWs fixed in `a26fc5c`: nginx's access log no longer keeps the folder or file name; apply only after a deploy). **Owner, after #174 merges, once that commit is deployed and before C6 ships:** `sudo RO_HOST=cockpit.harshsaw.ca bash /opt/remote-orchestrator/deploy/install.sh tls` (the deployed copy; run before a deploy it reinstalls the old site). C2 is still #165 (owner merges or asks for a challenge). Next: C5 (end-to-end), which needs C2 on `main`. **C6 (browser) is PR #175** (`context/c6-browser`, head `658c819`, Claude Code under D-037): the Context section, picker, drag and drop, progress, Cancel, Insert (no Enter), Copy path, Delete, every state; `tests/test_context_slot_ui.py` 18 checks at 1280 and 390 px; **#175's first challenge: NOT PASS** (1 HIGH: Insert took the focus from the terminal mid-prompt; 3 MEDIUM; 8 LOW), all fixed in `3cb2366` with checks 19-23; second round running. Branches cleaned 6 Nov: only open PRs' branches and `main` remain. **Better Stack is on (D-070, D-071):** #169 (`6408c70`) and #170 (`6d71b6f`) merged at the owner's word on five green checks, deployed 6 Nov 13:32 PST. The owner approved the server setup; done as root: `/etc/remote-orchestrator/betterstack.env` written (0600 root), `RO_ERROR_DSN` and `RO_WEB_ERROR_DSN` set (backups `*.bak-betterstack`), `install.sh` run (heartbeat timer, backup drop-in, `ro_monitor` role, `RO_METRICS_ADDR`), control plane restarted: "error reporting is on", `/metrics` serving. **Vector is not installed yet** (owner's step, apt.vector.dev), so traffic, app-log, host and Postgres data do not flow and no chart is verified; then re-run `install.sh`. All five heartbeats unpaused and up; **#173 merged** (`8ac496b`, at the owner's word on five green checks): the timer runs as the fixed user `ro-heartbeat`, since `DynamicUser` could not reach D-Bus on this host, and `install.sh` was re-run. Status page "Run Control status" (270655) shows Cockpit site, Worker installer, Control plane. SSL-expiry alert needs a paid plan, left off; no per-application new-error email exists, an App-log error alert will be added once data flows. Account objects are listed in the 6 Nov log. Earlier: **production** runs `main` (deployed automatically on each green commit) and has been on **v0.6.0** since 3 Nov 15:46 PST, tagged by the owner on `e46f4cf`; it is the worker release production offers. **Workers get W-8, #122's worker fixes, the native usage reader and Home only once updated.** **Owner's next:** update each worker once on its machine (run the install command again), install CodeBurn only on workers where you want Claude Code's plan windows (usage itself no longer needs it), replace the classic CI token with the fine-grained one, and choose a time for production's own Postgres (`infra/deploy/containers.md`, D-054). **The native usage reader is done on `main`** (D-058, amends D-053; spec `docs/superpowers/specs/2026-10-30-native-usage-reader-design.md`): N0 #125, N1 #126 (Claude Code parser), N2 #127 (Codex parser and its plan windows), N3 #129 (OpenCode through `opencode stats`), N4 #130 (scanner), N5a #131 (`cost_incomplete`, `quota_as_of` through protocol and API), N5b #133 (wired into `ro-worker`: `RO_USAGE_READER=auto|native|codeburn`, default `auto`; price table in `native/price.go`), N6 #134 (e2e with fixture homes, installer, `docs/install.md`). Checked on this VPS: Claude Code's figures and cost match CodeBurn's, plan windows identical, 3.2 s against CodeBurn's 5.8 s. **N7 (usage UI) merged in #135** (`5990d84`, head `a3b3395`, built by Claude Code at the owner's word, D-037): the caption names the reader, `$1.00+` and a sentence for an incomplete cost, "as of" for Codex's file-read windows, reader-aware "no plan limits"; **challenge PASS** on `462958c`, its seven LOWs fixed in `1b9db85`, all five checks green on `a3b3395`; merged at the owner's word, pinned to that head. **The native usage reader is done, UI included.** **Claude's next: the Home agent** (D-046; spec `docs/superpowers/specs/2026-10-24-home-agent-design.md`): **H0 merged in #136** (`b12be3d`, at the owner's go-ahead: Claude Code, Codex and OpenCode all load the Home tools and brief per launch; Codex's brief key is `developer_instructions`, OpenCode's launch is `--standalone` with `OPENCODE_CONFIG_CONTENT`; `docs/research/2026-10-30-home-agent-h0-spike.md`); **H1 (protocol) merged in #137** (`3a6f5cc`: `SessionRole`, `HomeCommand` 19, `HomeCommandResult` 18, feature `home_agent` listed by neither side yet); **H2a (the Home slot on the worker) merged in #139** (`5a570fa`: `ro-home` with `@ro_role home` in the projects root, the exemption, `HomeLauncher` for all three agents, Codex with its update check off); **H2b (the Home tools) merged in #140** (`8a28360`, head `0a12fb0`: `ro-worker mcp --state-dir` on the MCP Go SDK v1.8.0, the Home socket with its three checks, `list_projects`/`list_agents` on the worker, `open_agent`/`end_agent`/`request_status` as `HomeCommand`, `home_agent` in the hello; **Linux only for now**, macOS a follow-up); **H3 (control plane) merged in #141** (`771a9b1`, head `ff646b6`: `terminal_sessions.role`, migration 00008, D-059; the gateway lists `home_agent`; Home commands through `Commands` with the owner's allow/deny held 5 minutes); **H4 (API) merged in #142** (`8b40156`, head `fc85167`: `role: "home"` on start with `home_exists`, `POST /terminal-requests/{id}/allow` and `/deny` with `not_awaiting`, `slot: "home"`, `requested_by` and `end_reason`, `home_agent` on the worker, OpenAPI and `@ro/api-client`); **H5 (browser) merged in #143** (`77b7970`, head `2a65335`, Claude Code under D-037: the Home tab pinned first, "Start Home" with its dialog where `home_agent`, the end-request banner with End it/Keep on every tab, "by Home" on tabs and Activity from requests this browser saw, Home exempt from folder-in-use; Playwright `tests/test_home_ui.py` at 1280 and 390 px); **H6 (end-to-end) merged in #144** (`8e2bb8e`, head `56b6bb2`: `go/internal/e2e/home_test.go`, a scripted MCP client runs the Home tools' server as its child against the real control plane and worker: list, open, end denied, allowed and expired, with the ledger; test hooks `daemon.Config.HomeWorker` and `app.Config.TerminalClock`); **H7 (docs) merged in #145** (`1ee13c5`, head `2feb020`: "The Home agent" in `docs/install.md`; deployed 1 Nov 14:25 PST). **The Home agent v1 is done on `main`.** **Claude's next: the credential boundary** (#41-2, F-01; D-049; spec `docs/superpowers/specs/2026-10-25-credential-boundary-design.md`, CB1–CB7): **CB2 merged in #146** (`5f41c52`, head `e6e526f`: `ro-worker setup-run-user` creates `ro-run`/`ro-runs`, the runs root `2770` and `/etc/sudoers.d/ro-run-<worker user>`; the root installer runs it from a copy root checked; checked in a Debian 12 container). **CB3 merged in #147** (`aa40af8`, head `613d259`; the executor runs agents as `ro-run` with `Dispatch.Isolation = run_user`: the run user's own clone of a seeded branch, an allowlisted environment passed by name through `sudo --preserve-env`, fetch back with `upload-pack` as `ro-run`, the self-check `runuser.Check`/`executor.ProbeRunUser`, hello feature `isolation_run_user`; real-`ro-run` tests passed in a Debian 12 container with systemd). **CB4 merged in #148** (`9114759`, by the owner, fast-forward, before Python, Protocol and Generated code had finished; `ro-ci run` re-ran them for `main`: `ISOLATION_RUN_USER = 3`; the gateway sends a run-user dispatch only to a worker listing `isolation_run_user`, `Registry.RunUser`; `execution.ChooseIsolation` prefers the run user and never gives a real agent the host). **CB5 merged in #149** (`351ed23`, head `7a0254a`, at the owner's word on five green checks; deployed 2 Nov 09:05 PST: `PR_SET_DUMPABLE` 0 in the worker and `join`; host isolation refused for real agents and never reported verified, `termination_note`). **The run user's backstop fix merged in #150** (`8b34ca1`, head `846c6ff`, at the owner's word on five green checks; deployed 2 Nov 09:56 PST; found 1 Nov: `RuntimeMaxSec` killed the worker-owned `sudo` but not `ro-run`'s processes; now a transient user timer `<prefix><id>-kill` writes the scope's `cgroup.kill` at `RuntimeMaxSec` + `TimeoutStopSec`, and `ProbeRunUser` requires `cgroup.kill`; `TestRealRunUserBackstopEndIsReported` passes as the real `ro-run` in the container). **CB6 (production host) merged in #152** (`64b63f7`, D-061; deployed 2 Nov 21:04 PST): `ro-control-plane`, `ro-web` and `ro-backup` as system users in none of `sudo`/`docker`/`adm`, sandboxed units, backups as the read-only role `ro_backup` over TCP with `pg_dump` 17, the superuser's password rotated root-only, env files `0600 root`; a VPS worker through the root installer. **The owner moved the services on 3 Nov at 15:45 PST** with `install.sh users` (undo: `users-undo`): `ro-control-plane`, `ro-web` and `ro-backup` each run as their own user, two backups were written to `/var/backups/remote-orchestrator` as `ro-backup`, the v0.6.0 deploy straight after passed its checks, and neither service has logged an error since. Not checked: a dump's contents (the directory is closed to `ubuntu`); `pg_restore --list` as root would confirm. **CB7 (docs) is on `main`** (2 Nov, docs-only, D-012): "What this does not protect you from" in `docs/architecture/failure-model.md` rewritten for the run user (what it keeps out; the network, world-readable files and other runs it does not; interactive and Home tabs as no boundary; host isolation for tests only; host stops never verified; the kill-timer gap; the production host's build user), and `docs/install.md` says the same in short and how to remove the run user. **The credential boundary's work is merged;** left is CB1's real-`ro-run` repeat, which needs the owner's go-ahead for root on the VPS. **Claude's next: A4 on the worker** (started 2 Nov, plan `docs/superpowers/plans/2026-10-15-supervised-runs.md`, A4a and A4b; D-062: supervised runs off on workers unless `RO_MANAGED_RUNS=on` until A0 and A7): **A4a merged in #153** (`3be24c8`, head `073ffdc`, at the owner's word on five green checks, after `main` was merged in to settle a `failure-model.md` conflict: another instance's refusal retried every 2 s for a minute, then on the backoff; every other refusal but `REASON_UNAUTHORIZED` retried every 10 s instead of exiting). **A4b merged in #154** (`5fbcdba`, head `9679636`, at the owner's word on five green checks after `main` was merged in: `go/internal/worker/runbridge`, executor `Forget`/`Replay`/typed refusals, `RO_MANAGED_RUNS` and `RO_EXECUTIONS_DIR` in the daemon, `StopRevoked` on exit 3; four challenge rounds, PASS on `3101a6f`, D-063 and D-064 decided on the way; the control plane's side, acking an identical repeated end, is in plan A8). **A4 is done on `main`.** **A8 (the runs service) is in PR #155** (`runs/a8-runs-service`, head `8098a3b`, `main` merged in; built by the A4 session's builder, opened by agentic-control-plane-04 after that session hit its usage limit; no API routes, that is A9). **Merged 3 Nov 06:31Z** (`4c66383`) before its challenge ran; gaps the PR body omits (no run-user e2e, the restart e2e covers only the relayed end, `lost` timed from acceptance) are added to the challenge brief. **A9 (#156), A7 (#157) and A10 (#158) merged 3 Nov** (`b2e5cb0`, `c4b474a`, `0406e53`): the runs API (D-066), approvals (D-067), diff pull-through. **#158 merged at `b89efaa` with its challenge's two HIGHs unfixed:** (H1) the end-of-run snapshot's `git add` in the run user's clone runs the agent's clean filter as `ro-run` outside its stopped scope; (H2) one large text file makes a diff take 4.5-7 GB. Not reachable in production while supervised runs stay off (D-062, `RO_MANAGED_RUNS` unset everywhere). **Follow-up in PR #159** (`runs/a10-fixes`, head `92d136f`; D-068 recorded; **challenge PASS**, every #158 finding holds, but two new MEDIUMs on resource bounds (the global budget lets one account block every account's diffs; the memory limit is per git process) fixed at **`97c039c`** (budget sized per diff and two per account; one worker-wide limit of two diff gits under 1 GiB each; the diff moved to an empty worker-owned git dir with the source's objects as alternates, so no source `info/attributes`, config or replace refs are read); third challenge PASS on the new design, **two MEDIUMs left open** — their fixes were never pushed to the PR: a minimum read rate and a per-account byte share for the diff budget, and files over 64 MiB left out of the patch and listed as omitted, so a run that adds or deletes a huge file stays reviewable): no snapshot (only committed work comes back; the agent is told to commit), 1 MiB big-file threshold and one git pass, replace refs and `info/attributes` neutralised, git's env from an allowlist, a global diff byte budget and write deadline, the LOW test gaps. **Merged 3 Nov as `82796d9`** (head `e787eaf` for branch protection, all five checks green on it), with the two MEDIUMs the third challenge left unfixed. **`RO_MANAGED_RUNS` must stay off everywhere (D-062) until they land.** **The follow-up is PR #161** (`runs/a10-diff-fairness`, head `f437b62`; challenge brief `docs/context/handoff/2026-11-04-a10b-challenge.md`): each account holds at most its share of the diff budget (`AccountShare`, default Budget/3, the budget now 96 MiB; beyond the share only while no other account holds any) and a minimum read rate (`IdleRead`, default 15 s: a stalled stream gives its slot and bytes back instead of hanging on to the whole timeout); and the added or deleted files over a new 64 MiB `git.OmitThreshold` are listed — path, size, direction, at most 16 — beside the unchanged patch bytes, through additive protocol field `DiffSummary.omitted = 9`, the jsonb store, `Execution.diff.omitted` and the OpenAPI. Then keyset paging instead of reading whole lists. **Its challenge is handed to Kimi K3 Pro** at the owner's word: brief `docs/context/handoff/2026-11-02-a8-challenge.md`, report as a comment on #155; Claude Code fixes the findings, then the owner merges. Flaky once each on this VPS, not tied to #154: `TestAgentInItsScopeHasNoSessionBus`, `TestKilledWorkerScopeEndsAtTheBackstopAndIsRecordedSilently` (systemd backstop timing). Follow-ups the builder found, for later tasks: the protocol has no event kind for the executor's `mode_changed` and `cancel_requested` (sent kindless; two additive oneof fields); ACP `usage_update` has no token counts (matters for D1); `REASON_LINGERING_UNAVAILABLE` is never produced (D-062 builds no executor without containment); `Held.LastSeq` may be unsynced; `TestAgentInItsScopeHasNoSessionBus` flaked once in a full parallel run. `daemon.TestRunRefusesAnUnknownAdapter` failed on this VPS (not in CI): it named its tmux session `ro-main`, the owner's real session here; fixed in #153. **Remove a worker (D-060, approved 2 Nov: soft delete, refuse while a run has not ended, offline only): R1–R3 and R5 merged in #151** (`c210fb9`, head `5cb64d1`, at the owner's word on five green checks; deployed 2 Nov 16:04 PST with migration 00009 applied to production; `spec/remove-worker`, spec `docs/superpowers/specs/2026-11-02-remove-worker-design.md`): `workers.removed_at` (migration 00009, state-model amended), `DELETE /api/v1/workers/{id}` (204, 404, 409 `worker_online` / `executions_unended`), owner-scoped reads skip a removed worker, `Join` restores it, `Open` refuses it; OpenAPI and `@ro/api-client` `removeWorker`; e2e with the real worker. **Task for Gemini or Codex under D-017, but handed to Kimi K3 Pro at the owner's word (D-065, brief `docs/context/handoff/2026-11-02-kimi-r4-remove-worker.md`; #151 has merged, build against it now):** on the worker page's Details tab, a **Remove this worker** button below Revoke (`remove-worker-button`), enabled only while offline, with the confirmation dialog `remove-confirm-dialog` / `confirm-remove-button`; on 204 or 404 go to the fleet; say what `worker_online` and `executions_unended` mean; Playwright at desktop and phone widths (spec §7). **Owner:** CB1's repeat with a real `ro-run` here needs root (after a release: `sudo ro-worker setup-run-user --worker-user <user>`). Workers get Home only from the next release (v0.6.0), Linux only. Follow-up, handed to Kimi K3 Pro at the owner's word (D-065, brief `docs/context/handoff/2026-11-02-kimi-terminal-copy-test.md`): `apps/web/tests/test_terminal_ui.py` times out waiting for `terminal-copy-button` on `main` too (seen 1 Nov on `8b40156`). The Home agent on macOS is **not** given to Kimi: it needs a Mac to verify on; the owner said skip it until there is one. W-8 (D-057; spec `docs/superpowers/specs/2026-10-30-worker-controls-design.md`): W-8a–W-8e merged in #121 (`140d42a`); #121's four LOWs closed in **#122** (`53edd84`: LOW-1 to LOW-3 fixed, LOW-4 decided by the owner as (a), stop nothing already downloading, recorded under D-057); **W-8f (panel) and W-8g (docs) merged in #132** (`477746b`, by the owner on five green checks, before a challenger verdict was posted; `main` had been merged in at `810d8a0` to clear a stale `buf breaking` failure). **W-8 is done on `main`**. **#160 (workspace UX improvements) merged** (`ce815e8`: terminal resize sync via `ResizeObserver` + `requestAnimationFrame`, touch link taps, subtle scrollbars, and `pruneFolderCache` bounds).)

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
  V4.1, read-only, by the playbook; committed in `73398ec`). The baseline is green and auth is
  clean. The worst findings:
  - **F-01 (host):** `ubuntu` runs every service and the agent, and is in
    `sudo` (passwordless), `docker` and `adm`.
  - **F-02:** the runs tables were unapproved. Now approved, D-021.
  - **F-04:** a gateway WaitGroup race. Fixed, #50 merged.
  - **F-20:** dev compose and production share one Postgres container.
- **Incident, 17 Oct 15:49Z:** a review sub-agent ran `task infra:up`,
  which recreated `remote-orchestrator-postgres-1`, the container that
  hosts `ro_prod`.
  - `ro_prod` came through intact (same volume, migrations 1–3).
  - The container lost its `--restart unless-stopped` policy and now
    belongs to a compose project in `/tmp/opencode/ro-fresh`.
  - Restart policy restored to `unless-stopped` (17 Oct, without a
    restart). The container still belongs to the `/tmp` compose project,
    until production gets its own Postgres (F-20).
- **Branches (18 Oct):** the repository root is on `worker/rename-and-icons`
  (merged) and holds another session's uncommitted web edits (an "Add worker"
  button on the fleet page, `worker-card.tsx`, `test_workspace_ui.py`); they
  belong to Gemini or Codex. Open PRs: #69 (worker self-update), #70 (deploy from CI). #62–#68 merged
  18 Oct. Two local branches were pushed on 17 Oct:
  - **#48** `runs/land-a2-a5`: A2–A6, **merged 17 Oct** (`dc66229`), with
    fixes for CodeRabbit's five threads (`4a5138b`).
  - **#49** `runs/a6-stop-hardening`: two #47 fixes plus a `--kill-who`
    retry for systemd before 252. **Merged 17 Oct** (`84e912b`).
  - **#50** `fix/gateway-drain-race`: F-04, **merged 17 Oct** (`ee6b342`).
- **Fresh checks on `origin/main` at `a489d3d` (16 Oct):** the full Go
  suite with `-race -count=1`, PostgreSQL store contracts against the test
  database, all 58 TypeScript tests, frontend type checks, and all 12 Python
  tests passed. Several Go and Python packages remain explicit placeholders;
  passing import/health tests do not make supervised runs or the context
  engine's planned features ready. The live terminal hand test remains.
- **Current goal (17 Oct, D-029):** the hosted service first. Open
  sign-up, and connecting a worker by approving it in the browser
  (`docs/superpowers/specs/2026-10-17-open-signup-and-browser-connect-design.md`,
  tasks S1–S4 for Claude Code, §6 for the web). Then the hand test on
  production, then supervised runs (roadmap §8, D-016).

- **Merged 16 Oct: PR #39**, production deployment files, including nginx
  validation rollback, worker startup/restart checks and DNS-zone discovery.
  Independent review and all required CI checks passed; no live deployment
  was run as part of the merge.

## Open work

| PR / branch | What | State |
|---|---|---|
| D-029 S1–S3 | #53, #54, #55 **merged 18 Oct** (`6825d2f`, `4587e35`, `017d9c9`), with CodeRabbit's findings fixed: a non-refunded cap on sign-up attempts, an approval bound to the machine that asked (the poll joins it; the code never leaves the server), `replaces` on the approval data, and an undecodable poll answer failing at once. `main` at `22382a6` is green in CI and locally | Done |
| #57 `test/e2e-signup-connect` | E2E: sign up → join with no code → approve → online → stream | **Merged 18 Oct** (`3a2efe7`) |
| #58 `ci/release-workflow` | Release on a `v*` tag on `main`: build 4 platforms, smoke-test, rsync as `ro-release`. Pre-releases leave `install.sh` and `LATEST` alone. Replaces `ci/release-packages` | **Merged 18 Oct** (`e0ab059`) |
| D-029 web pages | Claude Code: `/connect` (#59) and `/signup` (#60). **Gemini or Codex:** empty-dashboard command, `/install` guide, Task 12 activity indicator and auth polish in **#63** (`ui/signup-connect`) | **Merged 18 Oct** (`fe025f0`) |
| #61 `release/root-handoff` | `install.sh` run as root creates `ro-agent` (no sudo) and runs the worker as that user; a re-run stops and restarts a running worker | **Merged 18 Oct** (`a4b13c9`), released as **v0.2.1** |
| #62 `worker/opencode-and-installer-tui` | OpenCode as a third agent (terminal-only, D-030) and installer menus via `ro-worker ui` (charmbracelet/huh). The `/install` page now lists OpenCode (fixed in #64) | **Merged 18 Oct** (`4d28353`). **Next: cut v0.3.0** so the menus and OpenCode reach users |
| Dashboard and worker workspace | Spec `docs/superpowers/specs/2026-10-18-dashboard-and-worker-workspace-design.md`. Phase 1 UI (U1–U7) by Gemini/Codex in **#64** (`ui/fleet-and-workspace`). Claude Code fixed CodeRabbit's 11 threads before merge, at the owner's request (`0f75ee1`): error states on the fleet and workspace pages, the terminal surviving a failed sessions poll, the header's exited state, `?next=` after a 401, `/install` copy, and UI tests that restore `.next/routes-manifest.json`. Phase 2 API B1–B4 is Claude Code's. Phase 3 (workspace git view, host vitals, rename) waits for the owner | **Merged 18 Oct** (`316a7b7`); Phase 1 done, **B1+B2 next** |
| Worker rename, icons, random names (D-032) | Owner's request: rename from the dashboard (the dashboard name wins over the host name), a curated icon + colour per worker, a random `adjective-animal` name and icon at join. Spec §12, tasks R1–R4; Claude Code does backend and UI | **#65** `worker/rename-and-icons` (R1–R3: migration 00005, store, random name and icon at join, `PATCH /api/v1/workers/{id}`, api-client) and **#66** `ui/worker-rename-icons` (R4: avatars, rename dialog) **merged 18 Oct** (`bfac4f6`, `0ea42de`). Production needs `db:migrate` (00005) with the next deploy. U11 can start from `main` |
| #67 `worker/installer-theme` | `ro-worker ui` theme and coloured agent status in `install.sh` | **Merged 18 Oct** (`5f99e14`); in **v0.3.0** |
| Automatic updates (D-033) | Owner's request: production deploys from CI over SSH after a release, releases are signed, workers update themselves to the control plane's version. Spec `docs/superpowers/specs/2026-10-18-automatic-updates-design.md`, tasks D1–D4, S1–S2, W1–W5 (Claude Code); U17 (Gemini or Codex) | **#69** and **#70** **merged 18 Oct** (`ef6af0c`, `49094b6`). **The SSH deploy from CI is retired by D-036 before it was set up** (no `ro-deploy` user, key or `production` environment exists; none should be made). `ro-deploy` itself stays and is called locally. Production still runs `9a184f5` (17 Oct), without migration 00005: the owner deploys v0.3.0 by hand (install `/usr/local/sbin/ro-deploy` from `main`, write `/etc/remote-orchestrator/deploy.env` with `RO_HOST`, `sudo ro-deploy v0.3.0`). The signing key moves to the VPS (D-036 §2.3). Then W4. Workers on v0.3.0 or older need one manual re-run |
| Parallel agents on a worker (D-035) | Owner's request, step one towards orchestrating agents: choose the folder an agent runs in (any folder under `RO_PROJECTS_DIR`), and run several agents at once in browser tabs, one per folder. Spec `docs/superpowers/specs/2026-10-18-parallel-agents-design.md` | **Backend P1–P7 merged 19 Oct** (#75–#81). **P8 (UI) merged 27 Oct** (#101, Claude Code under D-037). Production's control plane and web have it (`43df7b4`), but workers are still offered **v0.3.0**, so parallel terminals reach workers only with the next release (after the D-036 cut-over). Follow-up D-051 (`start_request_id`) in progress |
| Dashboard Phase 1.5 (D-031) | Status top bar + management sidebar, bigger workspace, collapsible panels, modular UI code, and three review fixes (narrow-screen overflow, "working" count vs card, time formats). Spec §11, tasks U11–U18 (U17 waits for v0.3.0). **U18 added 18 Oct (D-034):** full width on every signed-in page (no `max-w-7xl`), an auto-fill fleet grid (`minmax(300px, 1fr)`), the rail `clamp(280px, 24vw, 420px)`; it touches only widths and can land first | **U14 merged (#97)** (Claude Code under D-037, after two challenges). The rest not started; U11 (refactor) was meant to come first, so #97 moves only the workspace pieces it changes into `components/workspace/` |
| Credential boundary (#41-2, F-01) | Spec `docs/superpowers/specs/2026-10-25-credential-boundary-design.md` (proposal): a separate run user `ro-run` entered by a sudoers line limited to it, a `--no-local` clone under `RO_RUNS_DIR`, an allowlist environment, `ISOLATION_RUN_USER`; Part B: production services under their own users. **New finding S3 (25 Oct, open):** a same-user agent can move itself into another leaf cgroup of the worker user and survive a scope stop the executor reports as verified; a different user cannot (S4) | **Approved 25 Oct (D-049), run user only.** CB1 mostly done with `nobody` (S5–S10: pipes through sudo, clone and fetch back, and a trap: the worker must never run git inside the clone). Left in CB1: a real `ro-run` (needs root), OAuth refresh on a copied sign-in. CB2 (installer, `ro-worker setup-run-user`) merged in #146 (1 Nov). CB3 (executor) merged in #147; CB4 merged in #148; CB5 merged in #149 (2 Nov). The run user's backstop fix (a kill timer writing `cgroup.kill`) merged in #150 (2 Nov). CB6 merged in #152 (2 Nov), applied by the owner 3 Nov; CB7 on `main` (`b1a803b`) |
| Monitoring (D-048) | Uptime Kuma 2.5.7 + Netdata on the VPS, localhost only, via SSH tunnel; `infra/monitoring/README.md` | **Installed 25 Oct**, four monitors UP. **Owner:** add the backup-ping drop-in (the permission check refused it) and an alert channel |
| CI, releases and deploys on the VPS (D-036) | Owner's request: "move away from GitHub Actions … do all in house on the VPS". **Both workflows disabled 18 Oct.** `ro-ci` polls GitHub and posts the five checks as commit statuses (the commit's code runs as `ro-ci-run`, tests on their own Postgres); `ro-release` builds, signs, publishes and deploys `v*` tags. Spec `docs/superpowers/specs/2026-10-18-in-house-ci-design.md`, tasks C1–C5 | **#73**, **#74**, **#82**, **#83**, **#84** **merged 19 Oct** (C1–C4, flaky e2e fix, C5 part 1: workflow files deleted, `lint:names` in the Go check, `deploy-access` removed, `infra/ci/README.md`, AGENTS.md CI section). **Waiting on the owner:** the fine-grained token (this repository only; Commit statuses read/write; Contents, Pull requests, Metadata read), then `sudo RO_HOST=cockpit.harshsaw.ca bash infra/ci/install.sh` from an up-to-date checkout of `main`; it prints the new signing key's public half. Then C5 part 2 (Claude Code): that key into `keys.go`; protection's checks to any source once `ro-ci` posts. The owner also deletes the GitHub secrets, variables and `downloads` environment, and `ro-release`'s old SSH key (#84's description). **Until then: checks by hand on the VPS, admin merge; no release tag** **D-040 (22 Oct, #89 merged):** every commit on `main` whose five checks are green deploys too (`ro-release` asks, root's `ro-deploy` takes a full commit; tags still release; workers are offered the latest published release via `worker_release`). **#91** (D-041) hardens it: bounded steps with rollback on time-out, `retry` with backoff, `main`-only fetch, `install.sh` takes the deploy lock, result file written by rename. **Install only after #91 merges,** with the first-install checklist in `infra/ci/README.md`; also remove the stale D-033 `ro-deploy` user (commands in #91). Off switch: `RO_DEPLOY_MAIN=off` in `/etc/remote-orchestrator/deploy.env` |
| Worker tags and notes (D-034) | Owner's request: "a place for notes and description or tags on the side, to remember, like the project". Tags (normalised, at most 12) and plain-text notes (at most 4000 characters) on workers only; the notes' first line is the card's subtitle. Spec §13, tasks N1–N3 | **#71** `worker/tags-notes` (N1–N2: migration 00006, store, `Service.Update`, `PATCH` and `Worker` fields, OpenAPI, `@ro/api-client`, `ro worker status`) **merged 19 Oct**. **N3 (UI) for Gemini or Codex:** card subtitle and chips, the `?tag=` fleet filter, the rail's Notes section (Details below 1024 px), two Activity lines. Production needs migration 00006 with the next deploy |
| #72 `ui/dashboard-visibility-blue-accents` | Dashboard visibility, text contrast, and blue accents (RO logo, active filters/tabs, instructions, idle states, landing diagram) | **Merged 19 Oct**. All 88 vitest tests, typecheck, lint, Next.js build, and Playwright suites pass |
| Open review findings, A2–A6 | Listed in log 2026-10-16 (#43–#46) and 2026-10-17 (#47) | **A3 fixed in #85** (merged 21 Oct, `ce2a6bd`; D-038). **Terminals `send`/`refused` race fixed in #86** (merged 21 Oct, `cc92c8e`). Queue (D-037, one PR at a time): executor flake (T3, in progress) `TestCancelEndsACooperativeTurn` + A5/A6 lifecycle (ended executions keep a file, goroutine and scope; a scope that fails to start reports verified; `Stop` on a recovering execution); A2 (symlinks not resolved by the worktree check, path-less reads, `Admit` gap bound, `Accepted` without the instance); agent environment (`SSH_AUTH_SOCK`, `GH_TOKEN`, user bus); A4 backoff. Follow-ups from #87's challenge, for A4/A8: an ended execution the control plane answers `unknown` on reconnect stays held forever on the worker (same leak class); the control plane must treat `ErrRecovering` from Stop as accepted, keep the cancel pending (re-sent on hello) and expect a `worker_restarted` end; it sends `end_recorded` only per D-039. Follow-up nit from #86's challenge: the terminal limit check reads `live` from the store before the lock, so a create announced in between can let one extra agent through (the worker still refuses with `REASON_LIMIT`) |
| `#41` follow-ups | Spec §13 is approved and recorded as D-021–D-028 (17 Oct); `state-model.md` is marked approved. Two CodeRabbit threads were open at merge: a recovery report claims `verified` without a confirmed stop (F5), and nothing keeps the agent from the host's `gh` token (`~/.config/gh/hosts.yml` is readable by `ubuntu`, which runs `ro-worker`) | The credential boundary is designed before real-agent runs (A0). The review rated #41-1 (F5) fixed on the runs branch |
| File browser (D-047) | Spec `docs/superpowers/specs/2026-10-24-file-browser-design.md`, tasks F1–F6 | **F1–F4 merged** (#98, #102, #100, #105; F4 merged 29 Oct 00:15Z, `887f295`). **F5 in #109** (challenge PASS; LOW-1/3/4 and NIT-4 fixed at `702cdc3`); **#105's follow-ups in #108**. **Next: F6 (docs).** F5 follow-ups: idle-refresh e2e, the stale-listing guard test, preview closing on tab switch. Earlier: **#98** `proto/file-browser` (F1): first challenge FAIL (2 MEDIUM: UTF-8 request paths, incomplete multi-part contract; 8 LOW), all fixed at `e457a9d` (`has_upstream`, `workerws.MaxFilesPartBytes`, four new fixtures); second challenge running. **#100** `controlplane/file-browser` (F3: relay, routes, OpenAPI, `listFiles`/`readFile`): all checks and four mutation checks pass at `8c6a7ad`; adding `has_upstream` and a UTF-8 `checkPath`, then its challenge. F2 (worker) builder running on `worker/file-browser` |
| #99 `fix/projects-utf8` | A folder name that is not UTF-8 under `RO_PROJECTS_DIR` made `ProjectsReport` unencodable, so the worker dropped its connection on every connect (since D-035 P2). Skips and refuses such paths, makes refusal details UTF-8, and both writers now drop an unencodable frame (`workerws.ErrUnencodable`) instead of closing the connection | **Merged 26 Oct** |
| `runs/a8-service` (local) | Supervised-run control-plane service and routes | WIP commit `b5585ce` holds the uncommitted work (16 Oct). Not pushed (GitHub has `2f114c3`); no PR. **On rebase (after #85, D-038):** `GetAgentRunUnscoped`/`GetExecutionUnscoped` in its deadline loop, `ListExecutionEvents` in `Get`, the account on every other read, and its `ListAccountApprovalRequests` must not treat `""` as every account |
| `ci/release-packages` (local, D-020) | Release workflow: build every platform on a `v*` tag, smoke-test `install.sh`, publish to `cockpit.harshsaw.ca/downloads`. The server side (nginx `/downloads/`, the `ro-release` upload account) and the GitHub secrets, variables and `downloads` environment are set up | Push refused: the token lacks `workflow` scope. Owner runs `gh auth refresh -h github.com -s workflow` |
| `ci/harden-workflow` (local) | CI: workflow_dispatch, main concurrency, build checks; plus the `lint:names` and tmux CI steps | Owner to push (token scope) |
| `ui/radix-primitives` / #56 `ui/radix-beautify` | Radix/Lucide in `@ro/ui` and the dashboard restyle | **#56 merged 18 Oct** (`22382a6`), with CodeRabbit's 9 threads fixed. The stale local `ui/radix-primitives` branch and its stash are superseded and can be deleted |
| #92 `ui/terminal-copy-links` | Browser terminal: Ctrl+C with a selection / Ctrl+Shift+C copy (Cmd+C on a Mac), Ctrl+V pastes, URLs and OSC 8 links open on Ctrl/Cmd+click (OSC 8 asks first, http(s) only), Shift/Option+drag selects past mouse reporting. Challenger failed the first push (click-to-open on drag-select, OSC 8 spoofing), passed `2559a0f` | **Merged 23 Oct** (`205b412`). Follow-ups: let OSC 8 through tmux (`terminal-features hyperlinks` in `go/internal/worker/pty/tmux.go`); a way to open links on touch screens |

**Worktrees (23 Oct):** only the main checkout, on `main`, plus the
builder agents' own worktrees under `.claude/worktrees/` while they run.
The others were removed (no force; all were clean). Codex's uncommitted
Cockpit/responsive edits from the root checkout are archived in
`~/worktree-archive/2026-10-23/` (patch, untracked brand files, spec and
plan) and in `stash@{0}`; the responsive part was already on `main`
(`ui/mobile-responsive`), and the rest was older than `main` (it lacked
#92).

**Branches and worktrees (30 Oct):** all 18 extra worktrees removed (each clean
and merged; challenge reports for #106 and #109 copied to the untracked
`backups/challenge-reports/`) and 34 merged local branches deleted with
`git branch -d`. The superseded branches listed on 23 Oct are gone locally.
- Open PRs: #140 (H2b, the Home tools), #138 (CI runs the dashboard's browser tests, D-059; another session's). #121–#137 merged 30 Oct; #139 (H2a) merged 31 Oct (`5a570fa`).
- Deleted 30 Oct at the owner's word, each checked to be in `main` with its PR merged: `spec/native-usage-quota-as-of` (#128) and `usage/native-n1-claude`, `-n2-codex`, `-n3-opencode`, `-n4-scan`, `-n5a-fields`, `-n5b-wiring`, `-n6-e2e` (#126, #127, #129–#131, #133, #134), on GitHub and locally. #132's `worker/controls-w8-panel` deleted too, after it merged. `usage/native-n7-ui` (#135) deleted too, after it merged. On GitHub besides `main`: only `runs/a8-service` (WIP, kept).
- Kept: `runs/a8-service` (WIP, see Open work).
- Deleted 30 Oct at the owner's word, each bundled first in
  `~/worktree-archive/2026-10-30/` (they were local branches in
  `~/agentic-control-plane`, one commit each, none on `main`):
  `fix/real-test-inconclusive` (3-line ACP experiment test fix),
  `ci/cd-hardening-design` (plan doc, superseded by D-040/D-041),
  `release/github-publish-design` (Codex's dual-destination release design;
  D-020 rules out GitHub Releases for now).
- Unique work, owner to decide: `stash@{1}` (Gemini's fleet Add worker button; `main` has one).
- Merged heads on GitHub up to #125: none left. Deleted 30 Oct at the owner's
  go-ahead, each checked to be in `main` with its PR merged into `main`: 33
  branches (#85–#125's heads). Also deleted at the owner's word:
  `ui/dashboard-visibility-blue-accents`, whose one unmerged commit
  (`55f6805`) was the first draft of the Run Control brand spec that `main`
  holds in a later form (`2519118`); bundled first in
  `~/worktree-archive/2026-10-30/`. On GitHub besides `main`: only
  `runs/a8-service` (WIP), kept.

## Next steps, in order

Agreed with the owner on 23 Oct (Claude Code's and Codex's lists merged).

**Started 3 Nov at the owner's word (D-069):** the context slot, adding a file
from the workspace to a project's `.ro-context/` so its agents can read it
(`docs/superpowers/specs/2026-11-03-context-slot-design.md`, tasks C1–C8, one PR
each). **C1 (protocol) is in PR #162** (`context/c1-protocol`), challenge running;
the owner merges. C2 (the worker) follows from the new `main`. Feature
`context_slot` is listed by neither side until C2 and C3. **Wait — D-069
(progress 4 Nov):** #161, the slot's prerequisite, sat with two red checks
(Go, Python `test:infra`). Now investigated (log `2026-11-04.md`): the Go
one was its test's margin (40 ms between parts at 60 ms pacing and a
100 ms `IdleRead`), fixed on the branch in `6d3b9e0` (parts 50 ms,
window 300 ms; 3× green under `-race` with four CPU saturators); the
Python one (`test_a_deploy_that_could_not_start_is_asked_for_again`, try 2
deployed where try 3 is expected) failed **only** in that one loaded check —
23 local runs and 10 as `ro-ci-run` on this VPS all passed, so no code
change without a reproduction; the candidate is the `ro-release-build`
answer-drive pairing a result written for try *n* with try *n+1*'s
request, and the fix (a per-try serial in the request and the result)
goes to a follow-up if it recurs. **Update 4 Nov, later:** the owner merged #161, #163, #162 (C1) and #164. The challenge of #161 and #164 came back **FAIL** (two HIGHs: a huge file cost a run its diff), on code in `main`; fixed in **PR #166** (`runs/a10-huge-blobs`, D-068.3). **C2 is in PR #165** (`context/c2-worker`): its first challenge FAILed on three MEDIUMs, now fixed; the second round PASSed, its two LOWs worth fixing are fixed, and its other LOWs and NITs stay listed on the PR for the owner to merge past or not. **#166's challenge FAILed** (seven HIGHs, on its report on the PR): leaving huge files out of the patch can hide other changes. **The owner chose to fail closed (D-068.4):** the exclusion is gone, the patch is always git's own bytes, and a branch too large for its git has no diff, with the list of huge files beside the error. Rebuilt on #166; its second challenge at `df89581` FAILed on three MEDIUMs with the design holding, fixed at `71a43f7`; **third challenge PASS there**, no HIGH or MEDIUM. Its LOWs worth fixing are fixed at `7be82eb`, which has not been challenged itself, and #166 is the owner's to merge on five green checks. The red Go check it hit is a flake also on `main`, fixed in its own PR, `test/liveness-after-welcome`. None of this is reachable in production while `RO_MANAGED_RUNS` stays off and no control plane lists `context_slot`; keep it off until #166 passes. **C3 merged in #168** (`fccc7ce`, head `892463d`). Its challenge at `10a69e6` FAILed only on a Prettier error that turned the TypeScript check red, with nothing in the relay, ownership, names or ledger above LOW; that and the LOWs worth fixing are fixed at `5f3805a`, which has not been challenged itself. **For C5:** over a user-space shaper an upload lagged keystrokes about 2 s at 64 KiB/s and 12 s at 10 KiB/s, and at 5 KiB/s the worker's connection ended at 30 s, dropping its terminals (cause inferred); measure it on a real shaped link. Its gateway lists `context_slot` on every welcome, so **merge it only after #166 has merged and #165 is decided:** that merge is what turns the slot on for a worker that lists it. **Merged 5 Nov at the owner's word**, each pinned to a head with five green checks after `main` was merged in: #166 as `5d10327`, #167 as `b7b0206`, #168 (C3) as `fccc7ce`, deployed 13:20 PST (#168's fixes at `5f3805a` merged without a challenge of their own, as the owner chose). **Next:** the owner's decision on #165 (merging it turns the context slot on for a worker that lists it); then C4, whose nginx location must also keep `name=` and `directory=` out of the access log (found building C3: `ro.conf` sets no `access_log`, so the default log would record names, against D-069's "never logged"; the file browser's `path=` has the same exposure today).

**Reordered 24 Oct (D-047), at the owner's choice:** after steps 2–4, first
**P8** (tabs and the "+ Agent" project picker; builder started 24 Oct on
`ui/parallel-agent-tabs`), then the **file browser** F1–F6
(`docs/superpowers/specs/2026-10-24-file-browser-design.md`), then the
**Home agent v1** (D-046: a Home tab running the owner's agent in the
projects root, with `ro-worker mcp` tools to list projects and agents, open
an agent and end one; spec
`docs/superpowers/specs/2026-10-24-home-agent-design.md`, tasks H0–H7; H0
is a spike that spends model quota and needs the owner's go-ahead). Then steps 5–8 below as before; the
Home agent's delegation tools wait for them. The owner's worker runs as
`ro-agent`, so its projects must sit under `/home/ro-agent` or in
`RO_PROJECTS_DIR` readable by that user.
Production runs `main` at `43df7b4` (deployed 27 Oct, 19:21 PDT); workers are offered v0.3.0.

**P8 follow-up (Claude Code, API contract; designed 27 Oct as D-051; **#106**, challenge PASS at `b7bcecc`, owner merges):** expose the wire's
`SessionAnnounce.start_request_id` as an additive `start_request_id` on
`TerminalSession` in the public OpenAPI, so the web matches a start to its
session exactly instead of by agent and folder (a folder reached through a
symlink, or one typed with `~/`, doesn't match today; #101's challenge, 25 Oct).
The worker's home folder isn't in the API either; `start_request_id` makes
that unnecessary.

0. **Done 23 Oct:** the root checkout is on `main`; Codex's edits are
   archived. D-041 and D-042 moved to `main` (as D-043 had), so #91 and #94
   no longer conflict in `DECISIONS.md`; `main` was merged into both, and the five
   checks passed by hand on the new heads, #91 `f3b6a1b` and #94 `4028305`
   (throwaway Postgres on :5441/:5442). D-044 records Run
   Control, with Codex's spec and plan.
1. **Done 24 Oct (night):** the owner admin-merged #94, #91, #93, #95 and #96
   (`main` at `e10376d`). Each was checked by hand on its own head; the merged
   state has not been checked as a whole, and `ro-ci` is not installed yet.
2. **Owner: install the VPS CI (C5 part 1):** the fine-grained token, then
   `sudo RO_HOST=cockpit.harshsaw.ca bash infra/ci/install.sh` from an
   up-to-date `main`, with the first-install checklist in
   `infra/ci/README.md`. **Done 27 Oct:** the stale D-033 `ro-deploy` user and the container on :5434 are removed (commands
   in #91). #91 is merged, so this can go ahead.
3. **C5 part 2: done 29 Oct.** #110 (the VPS key, two install fixes);
   protection's checks come from any source. `install.sh` re-run from
   `main@78dd1b8`. Left for the owner: replace the classic token; delete
   the GitHub secrets, variables and `downloads` environment.
4. **Automatic deploys work** (`888c4d2` at 10:40 and `78dd1b8` at 11:37 on
   29 Oct). **v0.4.0 tagged** on `d05bba4`. **v0.5.0 is next**, on
   `11dc3da` (the owner; Claude Code's push is refused), so workers get the
   update panel (D-056) and AI usage (D-053).
5. **The agent's environment (Claude Code): #96 `fix/agent-env-credentials` merged 24 Oct** (head `eaf1520`; D-045 recorded on `main`; first challenge PASS with two MEDIUMs, fixed; second challenge PASS on `129b58c`, every fix killed by a test in CI's clean env; `eaf1520` adds `DOCKER_AUTH_CONFIG` from CodeRabbit): strip
   `SSH_AUTH_SOCK`, forge tokens and the user bus from supervised
   executions (A5-4). Then the credential-boundary design (#41-2: files
   such as `~/.config/gh/hosts.yml`, a separate user, review F-01) before
   any real-agent run (A0).
6. **Reconnect and backoff (A4):** A4-1 and A4-2, the worker's reconnect
   side (review F-22), and #87's follow-ups (an execution answered
   `unknown` stays held; `ErrRecovering` from Stop).
7. **Supervised-run service and routes:** rebase `runs/a8-service` (see
   Open work for what changes after D-038), then A7/A8.
8. **Run UI:** start a run, approvals, diff review, budget, and the
   five-second completion review (`docs/product.md`).
9. **In parallel with 5–7, UI only:** parallel-agent UI (P8, **merged 27 Oct, #101**),
   tags and notes (N3), dashboard Phase 1.5 (U11–U18), and the native usage
   reader's UI, N7 (D-058; see the top of this file). **U14 (workspace
   space) in #97** `ui/u14-workspace-space`, by Claude Code (D-037), owner's
   request 24 Oct: one-row header, full-height terminal, collapsible rail,
   focus mode, collapsible Details. **Merged** (`ffd4708`; `d0b05da` merges `main` and resolves the `app-shell.tsx` conflict with #95): first challenge FAIL (focus mode came back after a reconnect; ⌘K guard untested), fixed in `be62191`; second challenge PASS; `57ffbdd` closes its LOW (shortcut test keys one at a time). Follow-up: check on a real phone whether the soft keyboard hides the terminal's bottom rows. #95 also edits
   `app-shell.tsx`; whichever merges second needs a small rebase.
10. **In parallel with 5–7: the Run Control rebrand** (D-044): **#95**
    `ui/run-control-brand` **merged 24 Oct** (head `f82eda6`; `f82eda6` fixes two CodeRabbit plan-doc threads). Second
    challenge PASS on `70ca7d8` (the "end-to-end" stream claim, "nothing sits
    between", tests for the header label and mark, icon drift test, padlock
    emoji all fixed; mutations fail as they should); `53a5601` is a one-line
    copy fix after it (scrollback stays in tmux), web lint, tests, build and
    auth UI test green. Follow-up outside `apps/web`: "Remote Orchestrator"
    in `install.sh` output, systemd unit descriptions and the OpenAPI title;
    `/install` overflows by 206 px at 375 px (already so on `main`).
11. **Email verification and password reset** before sign-up is advertised
    (spec C1).

Also open: production Postgres still shares the dev compose container
(F-20); `ro-worker` on this VPS runs as `ubuntu`, which has passwordless
sudo (F-01). Smaller UI follow-ups: a 401 or a stream closed with 1008
should go to `/login`; the setup form's token placeholder; `/login` →
`/setup` while setup is open; OSC 8 links on touch screens.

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
