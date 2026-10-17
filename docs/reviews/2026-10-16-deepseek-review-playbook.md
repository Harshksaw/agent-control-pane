# Review playbook for a second model (DeepSeek)

Written 2026-10-16 by Claude Code for the owner. It tells another model,
step by step, how to review this repository and its live deployment and how
to write one detailed report. The model works **read-only**: it finds and
proves problems, and it does not fix them. The owner decides what gets fixed
and by whom (D-017).

## How to start the model

Give it this prompt, with the repository as its working directory:

```text
You are reviewing the repository in the current directory. Read
docs/reviews/2026-10-16-deepseek-review-playbook.md and follow it phase by
phase. Start at Phase 0. After each phase, write that phase's notes to
docs/reviews/notes/phase-N.md before you go on. Finish with the report in
Phase 8. Do not change, commit or push any code. Do not run any command
marked OWNER ONLY.
```

If the model has a small context window, run one phase per conversation and
give it the previous phases' notes files instead of the whole history.

---

## Phase 0. Rules and orientation (do this first, every session)

### Rules you must keep

1. **Read-only.** Don't edit tracked files, commit, push, open PRs, comment
   on GitHub, or delete branches. You may write only under
   `docs/reviews/notes/` and the final report file.
2. **Production is live** at `https://cockpit.harshsaw.ca` on this machine.
   Don't restart, stop, reload or reconfigure any `ro-*` systemd unit, nginx,
   Postgres or the firewall. Don't connect to the `ro_prod` database. Don't
   run `infra/deploy/install.sh` in any mode.
3. **Commands marked OWNER ONLY** need `sudo` or touch production. List them
   in the report for the owner instead of running them.
4. **No secrets in notes or the report.** If you see a token, password,
   join code, private key or `.env` value, write where it is and what kind
   it is, never the value. Tokens start with `rols_` (login) or `rowk_`
   (worker).
5. **Every finding needs evidence**: `path:line`, the input or state that
   triggers it, and what goes wrong. A finding without a concrete failure
   scenario is a question, and goes under "Questions" in the report.
6. **Don't report what is already known** (the list in Phase 4 and
   Appendix A). Do report it if you find it is *worse* than recorded, or
   fixed, or that the record is wrong.
7. Ports in use on this machine: 5432 and 5433 (Postgres containers, one of
   them holds production), 8080 (another stack, `acp-hub-1`), 8180 (the
   production control plane), 3000 (the production dashboard). Pick
   other ports for anything you start, and stop everything you start.

### Read, in this order

1. `AGENTS.md`: hard rules of the codebase. Each hard rule is also
   something to check (Phase 3).
2. `docs/context/STATUS.md`: where the work is. **It was last updated
   before PRs #40–#46 merged; Appendix A has the corrections.**
3. `docs/context/DECISIONS.md`: D-001 … D-020. A decision is not a bug.
   If code contradicts a decision, that *is* a finding.
4. The newest file in `docs/context/log/`.
5. `docs/architecture/state-model.md` and `docs/architecture/failure-model.md`.
6. `docs/roadmap.md` (the whole journey).

**Notes for Phase 0** (`phase-0.md`): one paragraph on what the product is,
the list of hard rules in your own words, and anything in the docs that
contradicts something else in the docs.

---

## Phase 1. Inventory: what we actually have

Goal: a map of the system as it is on `main`, checked against the docs,
not taken from them.

### Steps

1. `git log --oneline -30 main` and `git branch -a`. Note which branches have
   commits that are not on `main`:
   `for b in $(git branch --format='%(refname:short)'); do echo "$b $(git rev-list --count main..$b)"; done`
2. Map the components. The main ones:

   | Component | Where | Binary |
   |---|---|---|
   | Control plane: API, auth, stores, gateway, terminal bridge | `go/internal/controlplane/` | `go/cmd/control-plane` |
   | Worker: connection, daemon, tmux session, PTY, identity | `go/internal/worker/` | `go/cmd/ro-worker` |
   | CLI | `go/cmd/ro/` | `ro` |
   | Shared Go: ids, logging, config, rate limit, worker websocket | `go/internal/platform/`, `go/internal/transport/` | |
   | Domain rules | `go/internal/domain/` | |
   | End-to-end tests | `go/internal/e2e/` | |
   | Protocol | `protocol/proto/`, `protocol/openapi/`, generated `go/gen/` | |
   | Dashboard | `apps/web/` (Next.js), `packages/ts/` | |
   | Context engine (mostly placeholders) | `python/services/`, `python/packages/` | |
   | ACP compatibility spike | `experiments/acp-compatibility/` | |
   | Deploy | `infra/deploy/` | |
   | CI | `.github/workflows/ci.yml` | |

3. For each component, record: what it does in one line, its main files,
   its tests, and whether it is **real, partial or placeholder**. Python
   is known to have placeholders; decide for each package from its code.
4. Draw the runtime path of one keystroke: browser → nginx → control plane
   (`terminals/stream.go`, `hub.go`, `bridge.go`) → gateway
   (`workers/gateway/`) → worker (`worker/connection/`,
   `worker/session/session.go`) → tmux/PTY (`worker/pty/`) → and back.
   Name the function at each hop.
5. Check `docs/architecture/state-model.md` against the migrations in
   `go/internal/controlplane/store/postgres/migrations/` (00001–00003 on
   `main`). Every table must be in "Implemented and persisted". Any
   table, column or constraint that differs is a finding (hard rule:
   no table without state-model approval).

**Notes for Phase 1** (`phase-1.md`): the component table, the keystroke
path, and the doc-vs-code differences.

---

## Phase 2. Baseline: build, tests, linters

Goal: know what passes before you read code, and catch flaky tests.

Toolchain: Go 1.26, Node 22 with pnpm, `uv` for Python, `buf`,
`golangci-lint` v2.14.0. Run from the repository root.

### Steps

1. The test database. Find which container owns 5432 first:
   `docker ps --format '{{.Names}} {{.Ports}}'`. If the repo's compose
   Postgres is not running and 5432 is taken by something else, **don't**
   run `task infra:up`; skip the Postgres contract tests and say so.
   If it is the repo's compose container, the test URL is
   `RO_TEST_DATABASE_URL=postgres://ro:ro_dev_password@127.0.0.1:5432/remote_orchestrator_test?sslmode=disable`.
2. Run, and record pass/fail and duration for each:
   ```sh
   cd go && go build ./... && go vet ./...
   cd go && go test -race -count=1 ./...
   task lint            # Go, web, Python, plus lint:names
   task test:web
   task test:python
   task generate && git diff --exit-code   # generated code must not drift
   task proto:breaking  # needs main fetched
   ```
   `task generate` rewrites generated files. If `git diff` shows a change,
   record it as a finding, then restore with `git checkout -- .` (only the
   files `task generate` touched).
3. **Flake hunt.** Timing-sensitive packages have failed before (gateway,
   terminals, e2e). Run each 20 times under the race detector:
   ```sh
   cd go
   go test -race -count=20 ./internal/controlplane/workers/gateway/...
   go test -race -count=20 ./internal/controlplane/terminals/...
   go test -race -count=10 ./internal/e2e/...
   go test -race -count=20 ./internal/worker/...
   ```
   For any failure, keep the full output, the seed if any, and the test
   name. Rerun that test alone with `-run '^Name$' -count=200` to get a
   failure rate.
4. Security and dependency scanners, if available (don't install
   globally; `go run` the pinned module):
   ```sh
   cd go && go run golang.org/x/vuln/cmd/govulncheck@latest ./...
   pnpm audit --prod
   ```
   Report only advisories that reach code we call.
5. Coverage, to aim Phase 3:
   `cd go && go test -coverprofile=/tmp/ro-cover.out ./... && go tool cover -func=/tmp/ro-cover.out | sort -k3 -n | head -40`

**Notes for Phase 2** (`phase-2.md`): a table of every command, its result,
any flaky test with its failure rate, and the 20 least-covered functions
that matter (skip generated code and `main`).

---

## Phase 3. Code review of `main`, by area

Review in this order (most damage first). For each area, the files are
listed, then the questions to answer. Read the tests next to each file:
a missing test for a dangerous path is itself a finding (category
`test-gap`).

### 3.1 Auth and accounts (security)

Files: `go/internal/controlplane/accounts/service.go`,
`controlplane/auth/password.go`, `auth/token.go`, `api/middleware.go`,
`api/auth.go`, `api/join.go`, `workers/join.go`,
`platform/ratelimit/ratelimit.go`, `platform/logging/logging.go`.

- Passwords: argon2id parameters, salt length, constant-time compare,
  rehash on parameter change. Can a malformed stored hash crash or
  pass the check?
- Tokens (`rols_`, `rowk_`): how many random bytes, stored hashed or
  plain, compared in constant time, expiry enforced on every request?
- Setup: can `/api/v1/auth/setup` run twice, or race to create two
  first accounts? Is the setup token single-use?
- Session check on **every** API route: list the routes in
  `api/api.go` and confirm each is behind the session middleware except
  `/health`, `/ready` and the auth routes.
- Origin check on the browser WebSocket: what if `Origin` is missing,
  `null`, or a different port of the same host?
- Rate limits: keyed on what? `X-Forwarded-For` trust: who is trusted,
  and can a client forge its address if it reaches the control plane
  directly (not through nginx)?
- Join codes: single use, expiry, brute-force limits, what a revoked code
  or worker can still do.
- Logging redaction: do tokens leak through any log line (errors that wrap
  URLs, panics, `%v` of a struct)? Try to find one path that escapes
  `logging.go`.

### 3.2 Worker gateway and connection

Files: `controlplane/workers/gateway/gateway.go`, `gateway/registry.go`,
`controlplane/workers/service.go`, `worker/connection/connection.go`,
`transport/workerws/workerws.go`, `worker/daemon/daemon.go`,
`worker/identity/identity.go`.

- A second connection with the same worker identity: which wins, and can
  the old one still send or receive (`registry.go`)?
- Revoke while connected, revoke during the hello, revoke while a
  terminal is streaming: does every path close the connection?
- Message size limits and read deadlines on the WebSocket. What does a
  slow or silent worker cost the control plane (goroutines, buffers)?
- Reconnect backoff: bounded, with jitter? Does it ever spin?
- Unknown or out-of-order protobuf messages: ignored, rejected, or panic?

### 3.3 Terminal path (bytes must pass unchanged)

Files: `controlplane/terminals/stream.go`, `hub.go`, `bridge.go`,
`wire.go`, `service.go`, `routes.go`; `worker/session/session.go`;
`worker/pty/pty.go`, `pty/tmux.go`.

- Hard rules: **nothing parses terminal output**, and **input bytes are
  never persisted** (only the byte count). Search for any code that
  inspects, logs or stores terminal bytes, including in error messages
  and events.
- Backpressure: a browser tab that stops reading. Does the hub drop,
  block everyone, or grow memory without bound?
- Several viewers on one session: ordering, resync after reconnect, a
  viewer that joins mid-stream.
- `wire.go` framing: what happens on a truncated, oversized or garbage
  frame? This is a good **fuzz target**: write a `FuzzXxx` in a scratch
  copy (not committed) and run it for 2 minutes; report any crash.
- tmux: how is the session name built? Can a session id or workspace path
  inject a tmux or shell argument? Is `exec.Command` ever given a shell?
- Goroutine and file-handle leaks when a session ends, a worker leaves, or
  a tab closes. Look for goroutines without a `ctx.Done()` exit.

### 3.4 Stores (Postgres and memory)

Files: `controlplane/store/store.go`, `store/postgres/postgres.go`,
`postgres/auth.go`, `store/memory/memory.go`, `memory/auth.go`,
`store/storetest/*.go`, migrations.

- **Tenant isolation**: every read of workers, sessions, events, join codes
  and credentials must be scoped to the caller's account. List each query
  and mark it scoped or not.
- Transactions: multi-step writes (join exchange, revoke, setup) in one
  transaction? Lock order consistent (deadlock risk)?
- Memory store vs Postgres store: do they behave the same? The
  `storetest` contract is meant to prove that. Find a behaviour one
  store has that the contract doesn't test.
- SQL built with string formatting anywhere? (`fmt.Sprintf` near `Query`.)
- Hard rule: only the control plane talks to Postgres. Check
  `go/.golangci.yml` and `python/pyproject.toml` still enforce it, and
  that no worker or CLI package imports `pgx` or the store.

### 3.5 CLI and worker join

Files: `go/cmd/ro/main.go`, `cmd/ro/auth.go`, `go/cmd/ro-worker/main.go`,
`worker/daemon/join.go`.

- Files written: `cli.json`, `credential.json`, the state directory.
  Permissions (0600/0700)? Written atomically (temp file + rename)?
- A token sent only to the server it came from? What if `--server`
  changes, or a redirect points elsewhere?
- Plain `http://` to a remote host needs `--allow-http`: check loopback
  detection (`localhost`, `127.0.0.2`, `[::1]`, a hostname resolving to
  loopback).
- State-dir lock: two `ro-worker` processes on one directory. Does the
  second refuse? Is the lock released on crash?
- Exit code 3 for a revoked credential (systemd relies on it).

### 3.6 Protocol and API contract

Files: `protocol/proto/`, `protocol/openapi/`, `go/gen/`,
`packages/ts/` (`@ro/api-client`).

- Additive-only: compare field numbers with `git log -p -- protocol/proto`.
- Does the OpenAPI document match the routes in `api/api.go` (paths,
  methods, status codes, auth)? List differences.

### 3.7 Dashboard (review only)

Files: `apps/web/lib/*.ts`, `apps/web/app/**`. Per D-017 UI fixes belong to
Gemini or Codex: report, tag them `ui`, don't propose Go changes for them.

- Where does the session token live (cookie flags: `HttpOnly`, `Secure`,
  `SameSite`)? Any token in `localStorage` or URLs?
- 401 or a stream closed with code 1008 mid-session: does the page go to
  `/login`? (Known open item; check if still open.)
- `terminal-stream.ts` reconnect: bounded backoff, no duplicate streams.
- `next.config.ts`: the rewrite target and what headers it forwards.

### 3.8 Hard-rule sweep

One pass over the whole tree for each rule in `AGENTS.md`:

- Agent names in the data model (`claude`, `codex` in column names,
  types, ids). `task lint:names` covers part; look past it.
- Generated code edited by hand.
- New tables or entities without state-model approval.
- Race-unsafe code in new Go (shared maps without locks, etc.).

**Notes for Phase 3** (`phase-3.md`): findings in the format of Phase 8,
grouped by area, plus the list of questions you could not settle.

---

## Phase 4. Supervised-runs code that is **not on `main`**

PRs #43–#46 show as merged on GitHub, but they merged into their stack
bases *after* `design/supervised-runs` (#41) had already merged into
`main`. So A2–A5 are **not on `main`**. The work is on these local
branches:

| Branch | Holds |
|---|---|
| `runs/land-a2-a5` | `origin/main` + A2, A3, A4, A5 merged (not pushed, no PR) |
| `runs/a6-stopping` | A6, PR #47 (open, based on `runs/a5-executor`) |
| `runs/a6-with-a5-fix` | A6 + the A5 mode-pin fix (`764e9ba`) that #47 needs |
| `runs/a8-service` | Control-plane runs service; last commit `b5585ce` is a WIP save |

### Steps

1. Confirm the claim: `git rev-list --count main..origin/design/supervised-runs`
   and `git merge-base --is-ancestor origin/runs/a5-executor main; echo $?`.
2. Review `runs/land-a2-a5` against `main` (`git diff main...runs/land-a2-a5`)
   with the spec `docs/superpowers/specs/2026-10-15-supervised-runs-design.md`
   and plan `docs/superpowers/plans/2026-10-15-supervised-runs.md`. Read
   files with `git show runs/land-a2-a5:path`; to run tests, use a
   temporary worktree, `git worktree add /tmp/ro-review-land runs/land-a2-a5`,
   and remove it when done (`git worktree remove /tmp/ro-review-land`).
   Never switch the branch of the main checkout.
3. In that temporary worktree, run `cd go && go test -race -count=3 ./...`.
4. **Re-check each known finding** from the 16 Oct review (below): still
   present, fixed, or wrong? Give `path:line` either way.
   - A2: symlinks not resolved in `inWorktree` (edit through a committed
     symlink allowed under `ask`); `Accepted` doesn't carry the accepting
     instance; path-less reads allowed; `Admit` doesn't bound a gap's end.
   - A3: an approval can be stored as decided by another tenant's account,
     or inserted already decided; execution and approval reads not scoped
     to an account; lock order execution → session.
   - A4: refused worker's backoff grows to ~65 s; an old refused binary
     exits instead of retrying.
   - A5: a failed write can cut off fsynced, sent events so seqs are
     reused; ended executions keep a file handle and a goroutine; unknown
     policy runs Codex as `workspace-write`; `SSH_AUTH_SOCK` and `GH_TOKEN`
     reach the agent.
   - #41 threads: recovery report says `verified` when the stop was not
     confirmed (F5); nothing keeps the agent away from host git/`gh`
     credentials.
5. Then look for **new** problems against `docs/architecture/failure-model.md`
   F1–F12: for each failure, find the code that handles it and say whether
   it does what the model says.
6. Do the same, more lightly, for `runs/a6-with-a5-fix` and `runs/a8-service`.

**Notes for Phase 4** (`phase-4.md`): status of each known finding, new
findings, and whether `runs/land-a2-a5` is safe to open as a PR.

---

## Phase 5. Deployment audit (read-only)

The deployment is described in `infra/deploy/README.md` and
`docs/superpowers/plans/2026-10-14-deploy-on-domain.md`.
nginx (public 80/443) → control plane `127.0.0.1:8180` and dashboard
`127.0.0.1:3000`; systemd units; nightly `pg_dump` backup.

### 5.1 The files in the repo

1. Run `infra/deploy/check.sh` (it uses a throwaway nginx config and fakes;
   it doesn't touch the live services). Record the result.
2. Read `infra/deploy/nginx/ro.conf`: headers at server level only
   (a location-level `proxy_set_header` drops `X-Forwarded-For`
   replacement), WebSocket upgrade for `/api/` and `/worker/`, timeouts
   long enough for idle terminals, body size limits, security headers
   (HSTS, `X-Content-Type-Options`, CSP).
3. Read `infra/deploy/systemd/*.service`: user (not root), hardening
   options (`NoNewPrivileges`, `ProtectSystem`, `PrivateTmp`, …),
   `RestartPreventExitStatus=3` on the worker, `KillMode=process`.
   Suggest hardening that doesn't break tmux or the agent.
4. Read `infra/deploy/install.sh` and `ro-backup.sh`: `set -euo pipefail`,
   quoting, temp files, what happens on a failure halfway through `update`
   (is there a rollback?), backup file permissions and retention.

### 5.2 The live machine (read-only commands only)

You may run:

```sh
systemctl status ro-control-plane ro-web ro-backup.timer --no-pager
systemctl cat ro-control-plane ro-web
curl -s http://127.0.0.1:8180/health; curl -s http://127.0.0.1:8180/ready
curl -sI https://cockpit.harshsaw.ca/
curl -s -o /dev/null -w '%{http_code}\n' https://cockpit.harshsaw.ca/api/v1/workers   # expect 401
ss -ltnp
git -C /opt/remote-orchestrator/src log -1 --oneline
ls -la /etc/remote-orchestrator/          # names and modes only, don't read the files
echo | openssl s_client -connect cockpit.harshsaw.ca:443 -servername cockpit.harshsaw.ca 2>/dev/null | openssl x509 -noout -dates -subject
```

OWNER ONLY (list them, don't run): `journalctl -u ro-control-plane`
(may print the setup token), `sudo ufw status verbose`,
`sudo nginx -T`, reading any file in `/etc/remote-orchestrator/`,
anything with `sudo`.

Check and report:

1. **Version drift.** Production was built from `b7561d8` (15 Oct), 33
   commits behind `main`. It lacks #39–#42, including #42's fix for a tab
   opened while its worker announces. Confirm, and list user-visible
   fixes production is missing.
2. **Exposure.** Only nginx should listen publicly for this product. Note
   any other public listener (`ss -ltnp` showed `0.0.0.0` on 111, 631,
   2222, 19999, 50001–50004 on 16 Oct). These belong to other software;
   report them as host risks, separately from product findings.
3. TLS: certificate dates, HSTS present, HTTP redirects to HTTPS.
4. `/api/` unauthenticated returns 401 (not 200, not 500), `/health` is not
   exposed publicly unless intended.
5. Backups: timer fired in the last 24 h? Is there any restore test?
   (A backup never restored is a finding.)
6. `backups/` in the repository root is **untracked and not gitignored**
   and holds a database dump (`acp-2026-08-30….sql.gz`). One `git add -A`
   would commit it. Report it.

**Notes for Phase 5** (`phase-5.md`).

---

## Phase 6. CI and developer experience

1. `.github/workflows/ci.yml`: are all `AGENTS.md` checks enforced
   (race, lint, generated-code drift, `buf breaking`, `lint:names`)?
   Known gap: `lint:names` and the tmux install step are not in CI yet
   (branch `ci/harden-workflow`, not pushed: the token lacks `workflow`
   scope). Actions pinned by tag, not SHA? `golangci-lint` installed from
   `HEAD/install.sh` (a supply-chain point; the version is pinned, the
   script is not).
2. Fresh-clone experience: follow `README.md` and `task setup` mentally (or
   in a `/tmp` clone, never in the main checkout). Note every step that
   fails or needs knowledge not written down.
3. `Taskfile.yml`: tasks that don't work on this machine, missing tasks a
   developer would want (e.g. one command to run the e2e tests, a
   flake-hunt task, a local "deploy check" task).
4. Branch hygiene: list local branches whose work is fully on `main`
   (candidates to delete; the owner decides) and branches with work that
   is on no remote.

**Notes for Phase 6** (`phase-6.md`).

---

## Phase 7. Explore possibilities

Not bugs: ideas the owner can choose from. Each idea needs: the problem it
solves, where in the code it goes, rough size (S/M/L), and the risk. Keep
them consistent with `docs/roadmap.md` and the decisions; say so when an
idea would reopen a decision. Areas to think about:

- **Testing:** fuzz targets (`terminals/wire.go`, id parsing in
  `platform/ids`, protobuf decoding at the gateway, redaction in
  `platform/logging`); property tests for the A2 domain rules; a chaos
  e2e test that kills the worker or control plane mid-stream (F1–F4).
- **Observability:** what an operator can't see today (metrics, request
  ids across control plane ↔ worker, a `/ready` that checks more).
- **Security hardening:** systemd sandboxing, CSP, session cookie flags,
  secrets handling for the agent's environment (the A5 finding).
- **Deployment:** blue/green or at least a rollback for `install.sh update`;
  automated restore test of the backup; drift alarm when production lags
  `main`.
- **Developer flow:** the stacked-PR merge trap that left Tasks 7–9 and
  A2–A5 off `main` twice. Propose a guard (e.g. a check that a PR's base
  is `main` or still open, or merge stacks bottom-up only).

**Notes for Phase 7** (`phase-7.md`).

---

## Phase 8. The report

Write `docs/reviews/2026-10-DD-deepseek-review.md` (use the real date).
Don't commit it; the owner reads it and decides.

### Severity

| Level | Means |
|---|---|
| **Critical** | Exploitable now in production, or loses or leaks data. Example: one account reads another's workers. |
| **High** | Wrong behaviour users will hit, a security weakness needing a precondition, or a hard rule broken. |
| **Medium** | Wrong in an edge case, a leak over time, a missing guard. |
| **Low** | Robustness, clarity, small test gaps. |

Confidence on each finding: **Verified** (you reproduced it: a test, a
command, a run) or **Reasoned** (from reading code; say what would prove it).

### Layout

```markdown
# Review: <date>

## Summary
Five to ten lines: overall state, the worst three findings, what to do first.

## Baseline (Phase 2)
Table: command | result | notes. Flaky tests with failure rates.

## Findings
### F-01 · Critical · Verified · auth
**Where:** go/internal/controlplane/api/middleware.go:88
**What:** one sentence.
**How it fails:** concrete input or state → wrong result.
**Evidence:** command and output, or the code path step by step.
**Fix direction:** one or two sentences. Owner: Claude Code / Gemini-Codex (ui).

(… one block per finding, most severe first …)

## Known findings re-checked (Phase 4)
Table: finding | status (open / fixed / wrong) | where.

## Deployment (Phase 5)
Product findings, then host findings, then OWNER ONLY commands to run.

## CI and developer experience (Phase 6)

## Possibilities (Phase 7)
Table: idea | problem | where | size | risk.

## Questions for the owner
Things you could not settle, and decisions that look in tension with the code.

## What was not covered
Be explicit: skipped tests, packages not read, commands not run, and why.
```

### Before you hand it in

- Every finding has `path:line` and a failure scenario. Delete any that
  don't, or move them to Questions.
- No duplicates of Appendix A, unless the status changed.
- No secret values anywhere.
- `git status` shows no changes outside `docs/reviews/`.

---

## Appendix A. Already known (don't re-report)

From `docs/context/STATUS.md` and the logs up to 16 Oct, plus the 16 Oct
check by Claude Code:

- A2–A5 are not on `main` (Phase 4). `runs/land-a2-a5` exists locally.
- PR #47 must take the A5 mode-pin fix (`runs/a6-with-a5-fix` has it).
- The A2–A5 and #41 findings listed in Phase 4 step 4.
- Production is at `b7561d8`, 33 commits behind `main`.
- `ci/harden-workflow` and `ci/release-packages` are not pushed (token
  lacks `workflow` scope); `lint:names` and tmux install not in CI.
- `STATUS.md` still lists #40–#46 as open.
- Dashboard: a 401 or a 1008 stream close mid-session should go to
  `/login`; the auth UI test's mock; `/login` → `/setup` (UI items for
  Gemini/Codex).
- Gemini's `ui/radix-primitives` work should pin `lucide-react` 1.56.0.
- `backups/` in the repo root is untracked and not gitignored.
- The Phase 1 manual hand test has not been done by the owner yet.
