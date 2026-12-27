# Status

Last updated: 2026-12-21, machine load design open as #223 (D-090, proposed); U11b-5 (`DataTable` in `@ro/ui`, Sessions tab) open as #222; #220 and #221 all green; 2026-12-20, U11b-4 (`KeyValueList` in `@ro/ui`) open as #221; #220's Go check passed on the re-run (the flake); #219 merged (U11b-2), `9e5e78a` green; #220 updated from `main` and U11b-3 ticked; its first Go check failed on a flaky e2e test; 2026-12-19, U11b-3 (Explorer split) open as #220; #218 merged (U11b-1, worker page split), `68daa51` green; #219 (U11b-2) conflict with it resolved; 2026-12-18, U11b-2 (Terminal tab split) open as #219; 2026-12-17, #217 merged (Install CodeBurn, D-089, CodeBurn 0.9.29), `33ecd8d` live; local cleanup, the unpushed CodeBurn install branch found and green on `557564f`; 2026-12-03, #214, #215 and #216 merged, `786fec3` live; 2026-11-27, #212, #208, #207 and #213 merged, no PR open, branches cleaned; 2026-11-24, VS Code extension designed (D-088); 2026-11-22, #210 merged, #209 merged, #208 (U12) open, #207 green; #205 merged, H11 done (`ro-build` builds production) (the full running
history up to `ce78d19` is in `docs/context/archive/STATUS-to-2026-11-09.md`,
and day by day in `docs/context/log/`).

Keep this file short: the current state, what is open, what is next. History
goes in the log, reasons in `DECISIONS.md`.

## Where we are

- **Live:** `https://cockpit.harshsaw.ca` runs `main` at `33ecd8d`
  (#217; deployed 18 Dec 01:58Z by `ro-build`; every green commit on `main` deploys itself,
  D-040). Workers are offered **v0.7.0** (8 Nov). This VPS's own worker is
  v0.7.0; v0.8.0 ready to tag.
- **CI and releases:** on the VPS (D-036). `ro-ci` posts the five required
  checks; `ro-release` builds, signs, publishes and deploys `v*` tags. All
  five are green on `f821f3a`.
- **Merged 10 Nov:** #189 (Vector starts on this host; Postgres statistics
  from the control plane, D-079; deployed `2ecdde8`), #190 (Run UI design,
  D-080, D-081).
- **Merged 12 Nov:** #191 (pending-approvals route, `ro-worker runs`),
  #192 (runs list and New run, B2). Deployed `e0fd23e`.
- **Merged 12–13 Nov (owner):** #193 (review page, B3), #194 (traffic log
  reads no header, D-082), #195 (approvals inbox, B4), #196 (CI queue).
  Deployed `151cec1`.
- **Merged 14 Nov (owner):** #197 (README row for the app-log error
  alert), #198 (Run UI contract follow-ups: `Run.approval_counts`,
  `Run.worker_name`, `WorkerRuns.isolation`), #199 (host hardening design,
  `docs/superpowers/specs/2026-11-13-host-hardening-design.md`). Deployed
  `f821f3a`.
- **Merged 16 Nov:** #200 (first install checks the release signature,
  D-084; `5086c64`). v0.8.0 can now be tagged; its signed sums cover its
  `install.sh`.
- **Merged 20 Nov:** #202 (tags and notes UI, N3: card subtitle and
  chips, `?tag=` fleet filter, the Notes section in the rail and Details;
  `1a7b263`), #203 (U11a: `SessionTerminal` deleted, one shared
  `listWorkers` poll, `useVisibleInterval`; `1758bd3`), #204 (U15:
  `lib/time.ts`, one time format, "N running" by the cards' rule;
  `228f5f5`), #201 (production built by `ro-build`, D-083; `a17c554`).
  The owner ran `install.sh build-user` on 21 Nov (H11): `ro-build` builds
  production from now on.
- **Merged 21 Nov:** #205 (terminal footer's last-output time through
  `lib/time.ts`; `6414ec2`).
- **Merged 22 Nov (owner):** #206 (landing page, in-app install guide, README; `69648b0`).
- **Merged 22 Nov:** #209 (worker card telemetry: prompt cache hit rate, inline quota countdowns, supervised and update ready badges; `2998942`).
- **Merged 22 Nov:** #210 (onboarding tour: navbar guide button with compass icon, interactive on-screen tour with dynamic fleet/workspace steps; `5314860`).
- **Merged 27–28 Nov (owner's word):** #212 (the context slot test flake: the fake acks an index past anything sent; `4fe2ec5`), #208 (U12 top bar: fleet numbers, service health dot, D-086; conflict with #210's Tour button resolved, both kept; `94f778f`), #207 (automatic releases, D-085; `06b9a7f`), #213 (U13 sidebar: workers with ⋯ menus, collapse and ⌘B, drawer below 1024 px, shared `RevokeWorkerDialog`; `2bcc950`).
- **Merged 28 Nov – 3 Dec:** #214 (second context slot test race: wait for the upload's place after an abort; `2d5db43`, owner), #215 (Hallmark landing "Workbench" and UI polish, larger touch targets; `dfb8f4a`, owner; main went red on it), #216 (makes main green after #215: Prettier on four files, top bar fits at 390 px, 16 px gutter again, the workspace header stays one row from 1024 px so tabs no longer jump, sign-out test through the account menu; `786fec3`).
- **Merged 17 Dec (owner's word):** #217 (Install CodeBurn from the dashboard, D-089, CodeBurn 0.9.29; `33ecd8d`).
- **Open:** #220 (U11b-3: `file-explorer.tsx` 768 → 218 lines, into components and `use-explorer-refresh`; no behaviour change; 464 unit tests and the 19 browser suites pass locally; `main` merged in after #219 and U11b-3 ticked, re-verified: 466 unit tests and the 19 browser suites. The first ro-ci run failed Go on `TestEndAllAgentsSkipsABusySlot` (`go/internal/e2e/controls_test.go`). The PR touches no Go code, and the test passed 40 runs alone and three full-package runs under `-race` on the worker machine, so it is flaky on the VPS; it passed on the re-run at `d3dadff`. `ro-ci logs 6c2644a Go` on the VPS has the failing assertion) and #221 (U11b-4: `KeyValueList` and `KeyValue` in `@ro/ui`, used by the Details tab and the rail's Machine; `details-tab.tsx` 327 → 274; screenshots byte-identical to `main` apart from the live uptime; 466 unit tests and the 19 browser suites pass; the spec's U11b-4 sub-item is added after #220 merges), and #222 (U11b-5: `DataTable` in `@ro/ui`, used by the Sessions tab's table; screenshots byte-identical to `main` in light and dark; 466 unit tests and the two browser suites that read the table pass). #220 and #221 are green on all five checks. #224 (U11b-6: `Tabs` in `@ro/ui`, used by the workspace header; keeps today's `nav` with `aria-current`, not Radix's tab roles, so no behaviour change; tab bar screenshots byte-identical to `main` in light and dark; 466 unit tests and the five browser suites that use the tabs pass). #225 (U11b-7: `EmptyState` in `@ro/ui`, `card` and `dashed`, used by the fleet page's load error and empty filter; screenshots byte-identical to `main` in light and dark; 466 unit tests and the 19 browser suites pass. Other screens' empty states differ in detail (listed in the PR) and stay as they are; unifying them is a design call for the owner). #226 (U11b-8: `Panel` in `@ro/ui`, the Run page's local `Card` replaced; full-page screenshots byte-identical to `main` in light and dark; build, 466 unit tests and `test_run_review_ui.py` pass. The Install page's `Panel` stays: it is a server component and the `@ro/ui` barrel can't be imported there; a subpath export or `"use client"` in `@ro/ui` is the owner's call). Merged one after another from #220 to #226, the seven PRs merge cleanly (checked with `git merge-tree`). #223 (design only: machine load in the dashboard, D-090 proposed; step 11).
- **Better Stack:** alert "App errors above 5 per minute" (id 2988733744)
  on App log → Errors per minute; error, fatal and panic lines, held 2 min,
  email.
- **Monitoring:** Vector 0.61 runs on the VPS; host, control plane,
  Postgres (`ro_pg_*`), traffic and app log all reach Better Stack, and the
  Server dashboard's Postgres charts read `ro_pg_*`. **Owner:** re-run
  `sudo bash infra/monitoring/betterstack/install.sh` from `main` (root;
  drops `ro_monitor`, removes Vector's Postgres source), and again after
  #194.
- **CI queue:** #196 is live (the owner re-ran the CI installer 21 Nov).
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
  - **Supervised runs, backend and UI complete:** ACP executor with a
    worktree or the run user's clone, systemd scope per execution, the
    separate `ro-run` user (D-049), approvals (D-067), diffs pulled through
    and never stored (D-068.4), the runs API (`/api/v1/runs`, D-066), the
    run's sign-in (D-077), and the Run UI (B2–B4, PRs #191–#195, #198).
    **Off by default** (`RO_MANAGED_RUNS`, D-062). Claude Code and Codex only;
    OpenCode has no ACP adapter.
- **Not built:**
  - Tags and notes Activity lines ("Tags changed", "Notes edited"): need
    an API for a worker's ledger events (renames are not shown either).
  - Dashboard Phase 1.5: U11b, U16, U17.
  - Email verification and password reset (before sign-up is advertised).
  - The Home agent's delegation tools.
  - The `ro` CLI's `project`, `objective`, `workers`, `logs`, `approve`
    (listed, no handler).
  - The Python context engine (health endpoints only; not deployed, so the
    system status always reports it unavailable).

## Next steps, in order

0. **Owner, #207 merged (D-085):** re-run
   `sudo RO_HOST=cockpit.harshsaw.ca bash infra/ci/install.sh` and add the
   deploy key it prints on GitHub (Settings → Deploy keys, write access).
   Until then automatic tagging stays off; from then on worker changes
   release themselves.
1. **Owner: tag v0.8.0** on `main` (#200 is in; 35+ commits since v0.7.0, including the
   run's sign-in, remove worker, workspace memory). The tag push is refused
   to Claude Code here.
2. **Owner, after v0.8.0, on each worker that should run Claude
   supervised:** run `claude setup-token`, then paste the token into
   `ro-worker sign-in claude-code` as the worker's user (don't pipe one into
   the other; it hides the sign-in link). Update each worker once on its
   machine.
3. **Decided 10 Nov:** supervised runs on per worker first (D-080, in
   #190); Claude Code builds UI (D-081, in #190).
4. **Run UI** done (#191–#195, live); contract follow-ups merged (#198).
   Left: binary file sizes in the diff (needs a worker protocol field and
   a worker release).
5. **Host hardening** (see Known risks): approved 15 Nov (D-083, D-084);
   plan `docs/superpowers/plans/2026-11-15-host-hardening.md`. #200
   (signature) and #201 (`ro-build`) merged; H11 done 21 Nov (the owner ran
   `build-user`). Follow-up: make `/opt/remote-orchestrator` itself root's
   (`src/` stays `ubuntu`'s). Production Postgres keeps its `containers.md` plan and
   needs the owner's time.
6. Tags and notes UI (N3) merged (#202). Dashboard Phase 1.5: U11a
   (#203) and U15 (#204) merged; the terminal footer's time (#205) merged;
   U12 (top bar, #208) and U13 (sidebar, #213) merged. U11b-1 (worker
   page, #218) and U11b-2 (Terminal tab, #219) merged;
   U11b-3 (Explorer) open as #220; U11b's `@ro/ui` primitives started with U11b-4
   (`KeyValueList`, #221) U11b-5 (`DataTable`, #222) and U11b-6
   (`Tabs`, #224), U11b-7 (`EmptyState`, #225), U11b-8 (`Panel`, #226); next `sidebar`, then U16, U17.
7. Email verification and password reset.
8. **Worker problem reports** (proposed 22 Nov, D-087): workers tell the
   control plane what is going wrong on them, in fixed words with counts,
   never paths. Spec `docs/superpowers/specs/2026-11-22-worker-problem-reports-design.md`;
   waiting for the owner's answers in its §10 before PR 1.
9. **VS Code extension** (D-088, chosen 24 Nov): spec
   `docs/superpowers/specs/2026-11-24-vscode-extension-design.md`, six
   phases E1–E6 (E1–E4 need no server change). Waiting for the owner's
   answers in its §10 before E1.
10. **Install CodeBurn from the dashboard: #217 merged** (D-089, amends
    D-053; `33ecd8d`). CodeBurn pinned to 0.9.29 everywhere. The
    dashboard side is live; the button appears on a worker once it runs a
    release with this code (v0.8.0 or later, step 1). Until then the
    Usage section shows the command to run by hand, as before.
11. **Machine load in the dashboard** (asked 21 Dec, D-090 proposed): each
    worker's CPU, memory and storage, live in the Details tab, asked for
    only while that section is open (5 s polls; the worker reads `/proc`
    and `statfs` on request; numbers only, in memory). Spec
    `docs/superpowers/specs/2026-12-21-worker-load-design.md` in #223;
    waiting for the owner's answers in its §10 before PR 1.

## Owner actions still open

- Tag v0.8.0 (step 1; ships `ro-worker runs`). Re-run the Better Stack installer (drops `ro_monitor`).
- Context engine: the research report's decisions D1–D7.
- Replace the classic CI token with the fine-grained one (this repository
  only; Commit statuses read/write; Contents, Pull requests, Metadata read).
  Delete the old GitHub secrets, variables and `downloads` environment.
- Choose a time to move production's database into its own container
  (`infra/deploy/containers.md`, D-054, review F-20).
- CB1's repeat with a real `ro-run` here (needs root:
  `sudo ro-worker setup-run-user --worker-user <user>`), and the A0 probe
  re-run as `ro-run` (spends model quota).
- Install CodeBurn only on workers that should show Claude Code's plan
  windows (usage itself no longer needs it): from a worker's Usage section
  once it runs v0.8.0 or later (#217), or by hand before that.

## Known risks (checked 9 Nov)

- **`/opt/remote-orchestrator` is `ubuntu`'s.** Since 21 Nov `ro-build`
  builds production and `bin/` and `web/` are root's (H11), but the folder
  holding them is `ubuntu`'s, so `ubuntu` (passwordless sudo) could swap
  them. This VPS's own `ro-worker` and CodeBurn still run as `ubuntu`
  (review F-01).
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

- Browser suites bind fixed ports, so a local run on the VPS while ro-ci's
  TypeScript check runs fails one side with `EADDRINUSE` (failed #207 and
  #208 on 22 Nov). Pick free ports in each suite, or don't run them here
  while `ro-ci-check typescript` is running.

- Go: 12 doc-only stub packages nothing imports (`controlplane/approvals`,
  `leases`, `objectives`, `checkpoints`, `realtime`, `scheduler`,
  `worker/artifacts`, `worker/filesystem`, `domain/artifact`, `knowledge`,
  `objective`, `project`; plus the README-only `artifact/v1` proto); `problem()`
  defined five times with two error shapes (`api.go:564`,
  `terminals/stream.go:218` lack `code` and `Cache-Control`); stale comments
  (`worker/git/doc.go:6`, `domain/approval/policy.go:40`, `app.go:302`,
  `executor/acpclient.go:139`, the route list atop `api.go`); `cmd/ro` links
  the whole worker through `daemon.LoadConfig`.
- Web: `lib/auth.ts:104` fetches join codes by hand though
  `api.createJoinCode` exists; the Playwright suites are not part of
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
