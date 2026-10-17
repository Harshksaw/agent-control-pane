# Phase 6 notes — CI and developer experience

Reviewer: DeepSeek (read-only). Date: 2026-10-17.
Scope: `.github/workflows/ci.yml`, `Taskfile.yml`, `README.md`, branch hygiene.

Severity: **Critical / High / Medium / Low** (playbook §Phase 8).
Confidence: **Verified** (reproduced) / **Reasoned** (read only).

## Deviation disclosure (read this first)

While following the README quick start in a throwaway clone I ran
`task infra:up`. That task is `docker compose up -d --wait`, and the repo's
compose Postgres container **also holds the production database**:
`docker exec remote-orchestrator-postgres-1 psql -U ro -lqt` lists both
`remote_orchestrator` (dev) and `ro_prod` (production). Compose reported
`Container remote-orchestrator-postgres-1 Recreated`, i.e. the production
Postgres container was restarted at 2026-10-17T15:49:59Z.

- I did **not** connect to `ro_prod` (only `psql -l` to list database names).
- Immediately after, production was healthy again (read-only checks):
  `curl -s http://127.0.0.1:8180/health` → `{"status":"ok"}` and
  `/ready` → `{"status":"ready","checks":{"database":"ok"}}`.
- This is called out here rather than hidden. It is also structural evidence
  for Phase 5: the dev compose stack and production share one container, so
  any `task infra:up` / `infra:down` a developer runs can bounce production.
  I list it as a finding below (F-6-07 context) and flagged it to the owner.

No other service was touched; no other tracked file was changed.

## CI enforcement matrix (AGENTS.md hard rules vs `.github/workflows/ci.yml`)

| AGENTS.md check | Enforced in CI? | Where |
|---|---|---|
| Only the control plane talks to Postgres (linters) | **Yes** | `ci.yml:66` `task lint:go` (depguard `go/.golangci.yml:34,55`), `ci.yml:100` `task lint:python` (`python/pyproject.toml:55-58`) |
| Protobuf additive only — `buf breaking` vs `main` | **Partly** | `ci.yml:122-124`, `pull_request` only; skipped on push to `main` |
| Generated code must not drift (`task generate` + `git diff --exit-code`) | **Yes** | `ci.yml:144-147` |
| Go tests under the race detector | **Yes** | `ci.yml:67` `task test:go` → `go test -race ./...` (`Taskfile.yml:138`) |
| Go/web/Python lint + `proto:lint` | **Yes** | `ci.yml:66,84,100,118` |
| Agent-neutral names (`task lint:names`) | **No** | covered by `task lint` (`Taskfile.yml:155,157-167`) but CI decomposes lint and never calls it |
| Terminal bytes unchanged / input never persisted | **No automated check** | review/design rule only (`AGENTS.md:60-61`) |
| No table without state-model approval | **No automated check** | process rule only |

## Findings

### F-6-01 · Medium · Verified · ci
**Where:** `.github/workflows/ci.yml:66-67,84-85,100-101,118`; `Taskfile.yml:153-167`
**What:** the `lint:names` hard-rule check is not run by CI, so a retired name
(`csess`, `ClaudeSession`, `claude_session`) can be merged.
**How it fails:** add `sessionInput`/`ClaudeSession` anywhere outside `docs/`,
`Taskfile.yml` or `*_pb2.py`, open a PR → all five CI jobs stay green;
`task lint:names` (`Taskfile.yml:163-167`) would exit 1 but is only in the
local umbrella `lint` task, which CI never calls.
**Evidence:** `grep -n "lint:names" .github/workflows/ci.yml` → no match. The
umbrella is `lint: deps: [lint:go, lint:web, lint:python, proto:lint,
lint:names]` (`Taskfile.yml:155`); CI instead calls the four sub-tasks
directly. Confirms the playbook's "known gap".
**Fix direction:** add `- run: task lint:names` to one CI job (the Go job is a
natural home). Owner: Claude Code.

### F-6-02 · Medium · Reasoned · ci
**Where:** `.github/workflows/ci.yml:69-85,87-101`; compare `ci/harden-workflow` `ci.yml:69,88,105`
**What:** CI never runs a production build (`task build:web`, `task
build:python`, `task build:go`). A web/python build break passes CI.
**How it fails:** a Next.js production-build-only failure (server-component
import, `next build` type rules) or a `uv build` packaging failure merges
green on `main`; the merge is only found at deploy time.
**Evidence:** the `web` job is `pnpm install` → `task lint:web` → `task
test:web` (`ci.yml:83-85`); `python` ends at `task test:python`
(`ci.yml:99-101`); no `build:` task appears anywhere in `ci.yml`. The fix
exists but only on the unpushed branch `ci/harden-workflow`
(`git show ci/harden-workflow:.github/workflows/ci.yml | grep build:` →
`task build:go` :69, `task build:web` :88, `task build:python` :105).
**Fix direction:** land the build steps from `ci/harden-workflow`. Owner:
Claude Code.

### F-6-03 · Medium · Verified · ci (supply chain)
**Where:** `.github/workflows/ci.yml:53-55`
**What:** `golangci-lint` is installed by piping `install.sh` fetched from
`.../golangci/golangci-lint/**HEAD**/install.sh` — a mutable branch head, not
a fixed revision — and the downloaded binary is not checksum-verified.
**How it fails:** whoever can push to the upstream `install.sh` on `HEAD`
(rather than the pinned `v2.14.0` release) executes arbitrary code in CI with
the workflow's token; a silently changed release tarball is likewise trusted.
Only the *version* is pinned (`v2.14.0`), not the script or the artifact.
**Evidence:** `ci.yml:54-55`:
`curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/HEAD/install.sh | sh -s -- -b "$(go env GOPATH)/bin" v2.14.0`.
**Fix direction:** pin the install script to a tag/SHA, or install the
release tarball by pinned URL + checksum, or use a pinned third-party action
by SHA. Owner: Claude Code.

### F-6-04 · Medium · Verified · ci (supply chain)
**Where:** `.github/workflows/ci.yml:42,43,47,74,75,79,92,107,111,114,130,131,134,135,139`
**What:** every action is referenced by a mutable major tag, not a full
commit SHA: `actions/checkout@v4`, `actions/setup-go@v5`,
`actions/setup-node@v4`, `pnpm/action-setup@v4`, `astral-sh/setup-uv@v5`,
`go-task/setup-task@v1`, `bufbuild/buf-setup-action@v1`.
**How it fails:** a tag can be moved by the action's owner (or a compromised
maintainer); the moved tag then runs in this repo's CI. Tag pinning is the
documented weaker mode (GitHub's own hardening guide recommends full SHAs).
**Evidence:** the lines above; `grep -nE "uses:.*@" .github/workflows/ci.yml`
shows no `@<40-hex>` reference.
**Fix direction:** pin to commit SHAs (with a comment naming the version) and
add Dependabot to bump them. Owner: Claude Code.

### F-6-05 · Medium · Verified · ci-dx (silent test skip)
**Where:** `go/internal/worker/pty/tmux_test.go:21`,
`go/internal/worker/session/session_test.go:432`; no tmux step in
`.github/workflows/ci.yml` or `Taskfile.yml`
**What:** tmux-backed tests skip themselves when `tmux` is missing, and CI
installs no tmux and asserts nothing about it — so a runner without tmux
yields a green CI that never exercised the tmux/PTY path.
**How it fails:** on a runner image without tmux, `go test -race ./...`
prints `--- SKIP: TestCaptureReturnsPaneContents` etc. and exits 0; a
regression in `pty/tmux.go` coverage never shows up.
**Evidence:** reproduced on this machine with tmux removed from `PATH`
(`PATH=/tmp/opencode/nobin $(command -v go) test -count=1 -v
./internal/worker/pty/`) → all tmux tests report `SKIP`; `pty/tmux.go:26`
already does `exec.LookPath("tmux")`. `grep -rn tmux .github Taskfile.yml` →
no matches.
**Fix direction:** add an explicit `sudo apt-get install -y tmux` step (or a
`_need:tmux`/assert) so the skips cannot happen silently. Owner: Claude Code.
Note this is **not** on `ci/harden-workflow` (see F-6-08).

### F-6-06 · Medium · Verified · dx
**Where:** `README.md:108-124` (Requirements / Quick start);
`Taskfile.yml:15-44` (`_need:*`)
**What:** `task`, `buf` and `golangci-lint` are expected on `PATH`, but a Go
install places them in `$(go env GOPATH)/bin`, which is off `PATH` here and
is never mentioned in the README.
**How it fails:** a fresh contributor follows the README literally →
`task setup` → `zsh: command not found: task`. `task setup`'s preconditions
(`_need:go/uv/pnpm/docker`) do not cover `task` itself, `buf` or
`golangci-lint`, so the failure is a bare shell error and the fix
(`export PATH="$PATH:$(go env GOPATH)/bin"`) is undocumented.
**Evidence:** on this machine, with the default `PATH`, `which task buf
golangci-lint` → not found; the binaries exist in `$(go env GOPATH)/bin`
(`/home/ubuntu/go/bin/{task,buf,golangci-lint}`). After prepending that dir,
`task --version` → `3.54.0` and `task setup` succeeded end-to-end in a fresh
clone (`/tmp/opencode/ro-fresh`).
**Fix direction:** one README line ("if `task` is not found, add `$(go env
GOPATH)/bin` to PATH") and/or a `task doctor` that prints the expected
tools/versions. Owner: Claude Code.

### F-6-07 · Medium · Verified · dx
**Where:** `README.md:118-133`; `.env.example` (`RO_CONTROL_PLANE_ADDR=127.0.0.1:8080`,
`RO_WEB_PORT=3000`); `Taskfile.yml:72-104`
**What:** the documented default ports collide with services already running
on this machine, and the README gives no override guidance.
**How it fails:** `task dev` (or `task dev:control-plane`) binds
`127.0.0.1:8080`, which is held by another stack (`acp-hub-1`,
`127.0.0.1:8080->8080/tcp`), and `task dev:web` binds `127.0.0.1:3000`, held
by the **production** dashboard (`next-server`, pid 4163017). The developer
gets an `address already in use` from one process and, worse, a browser on
`:3000` shows production thinking it is their dev instance. Nothing in the
Quick start warns to change ports; only `.env.example` comments hint at the
variables.
**Evidence:** `docker ps --format '{{.Names}} {{.Ports}}'` → `acp-hub-1
127.0.0.1:8080->8080/tcp`; `ss -ltnp | grep -E ':(8080|3000)\b'` →
`127.0.0.1:3000 ... next-server`, `127.0.0.1:8080 LISTEN`.
Related structural risk (Phase 5): `task infra:up`/`infra:down` operate on
the same Postgres container that serves `ro_prod` (see Deviation disclosure).
**Fix direction:** document the port overrides in the Quick start (and a
non-production default set), and separate the production Postgres from the
compose dev container. Owner: Claude Code (deploy/DX).

### F-6-08 · Low · Verified · ci-docs (record is wrong)
**Where:** `docs/context/STATUS.md` (`ci/harden-workflow (local)` row) and
`docs/reviews/2026-10-16-deepseek-review-playbook.md:564-565`
**What:** both say the local branch `ci/harden-workflow` "plus the
`lint:names` and tmux CI steps". The branch does **not** contain either.
**How it fails:** the owner may push the branch believing it closes the
`lint:names`/tmux gaps, but CI stays exactly as incomplete. This is why the
playbook's "known gap" text cannot be copied forward as fixed.
**Evidence:** `git show --stat ci/harden-workflow` → only
`.github/workflows/ci.yml | 5 +++++, 1 deletion`; the commit is
`de620c0` adding `workflow_dispatch`, the concurrency guard, and the three
`build:` steps. `git show ci/harden-workflow:.github/workflows/ci.yml | grep
-n "lint:names\|tmux"` → no matches.
**Fix direction:** correct STATUS.md/playbook wording, and actually add the
`lint:names` and tmux steps (F-6-01, F-6-05). Owner: Claude Code.

### F-6-09 · Low · Verified · dx
**Where:** `Taskfile.yml` (whole file); `infra/deploy/check.sh` exists but is
unreferenced
**What:** developer tasks the playbook calls out do not exist.
**How it fails:** no one-command e2e (`task test:go` runs everything), no
flake-hunt/repeat task, and no local deploy check even though
`infra/deploy/check.sh` is written to be safe to run locally.
**Evidence:** `task --list` (35 tasks) shows no `test:e2e`, `test:flake`/`repeat`,
`deploy:check`, `doctor`, or local `ci` mirror; `grep -rn "check.sh"
Taskfile.yml README.md` → no matches while `infra/deploy/check.sh` exists.
**Fix direction:** add `test:e2e`, `test:flake` (`go test -race -count=20
./internal/controlplane/terminals/...` etc.), and `deploy:check`
(`infra/deploy/check.sh`). Owner: Claude Code.

### F-6-10 · Low · Verified · ci
**Where:** `.github/workflows/ci.yml:119-124`
**What:** `buf breaking` only runs for `pull_request`; a direct push to
`main` (the repo's documented practice for docs/status commits, and possible
for any maintainer) is not wire-checked.
**How it fails:** a proto field renumber/removal pushed straight to `main`
passes the `proto` job (which only runs `proto:lint`) and only surfaces
against the next PR's comparison.
**Evidence:** both the fetch and the `task proto:breaking` step carry
`if: github.event_name == 'pull_request'` (`ci.yml:120,123`); the `on:`
triggers include `push: main` (`ci.yml:10-11`), so pushes run the job without
the breaking step.
**Fix direction:** run `proto:breaking` on push to `main` too (against the
previous commit/merge-base). Owner: Claude Code.

### F-6-11 · Low · Reasoned · ci
**Where:** `.github/workflows/ci.yml:18-20`, and no `timeout-minutes` in any job
**What:** no job sets `timeout-minutes` (GitHub default 360), and
`cancel-in-progress: true` applies to `main` as well as PRs.
**How it fails:** a hung WebSocket/terminal test can occupy a runner up to six
hours; and when two merges land quickly, the newer `main` run cancels the
older one, so a `main` commit can end with no completed checks.
**Evidence:** `grep -n timeout-minutes ci.yml` → none; `ci.yml:20`
`cancel-in-progress: true`. `ci/harden-workflow` (F-6-08) already fixes the
second half (`cancel-in-progress: ${{ github.ref != 'refs/heads/main' }}`).
**Fix direction:** add `timeout-minutes` (e.g. 15) to each job and land the
concurrency guard. Owner: Claude Code.

### F-6-12 · Low · Verified · dx
**Where:** `Taskfile.yml:157-167`
**What:** `lint:names` uses `git grep`, which searches only tracked files.
**How it fails:** a developer adds `newFile.go` containing `ClaudeSession`,
runs `task lint` (green), commits — CI would then catch it only once
F-6-01 is fixed; today neither catches the pre-commit state.
**Evidence:** `Taskfile.yml:164` `if git grep -nIE 'csess|ClaudeSession|claude_session' ...`;
`git grep` ignores untracked files by default.
**Fix direction:** search the working tree (e.g. `grep -r` with the existing
exclusions) or add `--untracked`. Owner: Claude Code.

### F-6-13 · Low · Verified · branch-hygiene
**Where:** local branches (owner decides deletions)
**What:** five local branches are fully contained in `main` (delete
candidates), and seven local branches hold commits on no remote. Several
upstreams are misconfigured.
**How it fails:** a stale branch checked out by mistake rebuilds old code;
local-only commits can be lost in a `git clean`/worktree prune; the wrong
upstream makes `git status` report misleading ahead/behind.
**Evidence:**
- Fully on `main` (delete candidates, work preserved on `main`):
  `deploy/infra-files`, `design/supervised-runs`, `dev`,
  `fix/announce-gap-offline`, `spike/acp-compatibility`
  (`git rev-list --count main..<b>` = 0 for each). Remote equivalents
  `origin/deploy/infra-files`, `origin/dev`, `origin/spike/acp-compatibility`
  are also fully on `main`.
- Commits on **no** remote (preserve or push): `ci/harden-workflow` (1),
  `ci/release-packages` (1), `fix/real-test-inconclusive` (1, `d346fd1`
  "Fail the real handshake test when process cleanup is unverified"),
  `runs/a6-with-a5-fix` (1, `764e9ba` — the A5 mode-pin fix #47 needs),
  `runs/a6-stop-hardening` (4), `runs/land-a2-a5` (4, the A2–A5 merge),
  `ui/radix-primitives` (2, `57d7348`,`af98849`).
- Misconfigured upstream: `ci/harden-workflow`, `ci/release-packages` both
  point at `origin/main` (`git branch -vv` → `[origin/main: ahead 1, behind
  222]` and `[origin/main: ahead 1, behind 32]`);
  `ui/radix-primitives` → `origin/auth/task5-http-auth: gone`;
  `runs/land-a2-a5` → `origin/design/supervised-runs` (a different stack).
- Note: `origin/design/supervised-runs` is **not** an ancestor of `main` and
  carries the stacked `#43`–`#46` merge commits (`dd24eb7`, `e3d93ee`,
  `d7d1012`, `69fb016`, …) — the Phase 4 trap, still present on the remote.
**Fix direction:** owner deletes the five merged local branches, pushes the
local-only ones (needs the `workflow` scope for the CI ones), and repoints or
clears the bad upstreams. Owner: the owner (branch ops) / Claude Code for
repo config.

### F-6-14 · Low · Reasoned · ci
**Where:** `.github/` (only `.github/workflows/ci.yml` exists)
**What:** no dependency- or action-update automation.
**How it fails:** pinned versions (Go 1.26.0, `golangci-lint v2.14.0`,
pnpm 12.3.4, action tags) drift without a reminder; security advisories in
`pnpm`/Go/action dependencies are only found if someone runs a scanner.
**Evidence:** `find .github -type f` → `ci.yml` only; no `dependabot.yml`.
**Fix direction:** add `.github/dependabot.yml` (npm, gomod, pip,
github-actions, docker). Owner: Claude Code.

### F-6-15 · Low · Reasoned · dx
**Where:** `Taskfile.yml:88-92` (`dev:worker`)
**What:** `dev:worker` has no `_need:tmux` precondition and no check that
`RO_WORKSPACE_DIR` is set, though `README.md:135-142` says both are required.
**How it fails:** with tmux missing or `RO_WORKSPACE_DIR` empty, `task
dev:worker` starts the daemon which then fails at `pty/tmux.go:26` or on an
empty workspace dir with a less direct message, instead of a precondition
like the other `_need:*` tasks.
**Evidence:** `dev:worker` deps are `[_need:go]` only; `.env.example` marks
`RO_WORKSPACE_DIR` "Required: there is no safe default".
**Fix direction:** add a `_need:tmux` precondition and a non-empty
`RO_WORKSPACE_DIR` check to `dev:worker`. Owner: Claude Code.

## Supporting checks that passed (not findings)

- Fresh clone (from `https://github.com/Harshksaw/agent-control-pane.git` at
  `bc54f91`) into `/tmp/opencode/ro-fresh`: `task setup` completed
  (pnpm frozen install, `uv sync --locked`, `go mod download`); `task
  infra:up` healthy; `task lint:names` and `task proto:lint` pass.
- `task generate && git diff --stat` in the fresh clone produced **no**
  drift, so the CI codegen gate (`ci.yml:144-147`) is meaningful on `main`.
- `go test -race ./internal/controlplane/store/postgres/` in the fresh clone
  ran the real PostgreSQL contract suite (`ok … 11.448s`), confirming the CI
  path (`ci.yml:60-67`) exercises contracts, not a skipped stub.
- The control-plane-only-Postgres rule is genuinely enforced by
  `depguard` (`go/.golangci.yml:34,55`) and `python/pyproject.toml:55-58`,
  and both files are run by CI.
- `permissions: contents: read` (`ci.yml:15-16`) is least-privilege.

## Questions for the owner

- Is production intentionally colocated in the dev compose Postgres container
  (`remote-orchestrator-postgres-1`, database `ro_prod`)? If so, the README
  Quick start can bounce production via `task infra:up`/`infra:down`.
- Should the five fully-merged local branches be deleted, and the local-only
  branches (`runs/a6-with-a5-fix`, `runs/land-a2-a5`, `fix/real-test-inconclusive`,
  `ui/radix-primitives`) be pushed before any cleanup?

## What was not covered

- I did not run the full `task lint` / `task test:go` suites here (Phase 2
  owns the baseline); only the targeted commands listed above.
- `buf breaking` was not executed (needs `origin/main` fetched; part of
  Phase 2).
- GitHub-side settings (branch protection, required checks, secret scopes)
  were not queried — no API token, and read-only.
- Whether `ubuntu-latest` currently ships tmux was not verified against
  runner-images; F-6-05 is written so it holds either way (the skip is
  silent regardless).
