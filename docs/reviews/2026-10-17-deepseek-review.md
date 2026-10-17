# Review: 2026-10-17

Method: `docs/reviews/2026-10-16-deepseek-review-playbook.md`, Phases 0–8,
run read-only by DeepSeek V4.1 with sub-reviews for Phases 3.1–3.7, 4, 5 and
6. Notes per phase are in `docs/reviews/notes/`. `main` reviewed at `bc54f91`.

> **Incident, disclosed up front.** During the Phase 6 fresh-clone walkthrough
> a sub-reviewer ran `task infra:up`, which is `docker compose up -d --wait`.
> The repo's compose container `remote-orchestrator-postgres-1` **also hosts
> the production database `ro_prod`**, so this recreated (restarted) the
> container that serves `cockpit.harshsaw.ca`, at 2026-10-17T15:49:59Z. The
> container was not read beyond listing database names, and production was
> healthy again within seconds (`/health` → ok, `/ready` → database ok,
> `/api/v1/workers` → 401). This violates the run's read-only mandate and I
> have not hidden it. It is also the concrete proof of F-20 below (dev and
> production share one Postgres container), which is itself a finding.

## Summary

The product on `main` is in good shape. The full Go suite passes under the
race detector against a real Postgres (38 s), all 58 TypeScript tests and 12
Python tests pass, generated code has no drift, and `buf breaking` passes.
Auth was reviewed closely and shows **no bypass, no missing session check, and
no token/secret leak**; tenant isolation in the stores holds on every browser
path; the terminal path never parses or persists bytes (a fuzz run of the wire
decoder found no crash). The worst findings are not on `main`:

1. **F-01 (High, host):** the single host user `ubuntu` runs the product *and*
   the agent and is in `sudo`, `docker`, `adm`; it can read the setup token,
   `docker exec` into production Postgres, and escalate to root.
2. **F-02 (High, off `main`):** `runs/land-a2-a5` ships a migration that adds
   the supervised-runs tables the state model explicitly forbids until
   approved — a hard-rule break.
3. **F-04 (Medium, on `main`):** a real `sync.WaitGroup` race in the gateway,
   reproduced (~1/50 package runs) under `-race`.

What to do first: fix F-04 (cheap, removes a flaky-race source and a race the
harness requires to be clean), add `lint:names` and the missing tmux step to
CI (F-14, F-18), separate production Postgres from the dev compose stack
(F-20) and stop treating the agent's user as privileged (F-01). Do **not**
merge the supervised-runs branches until A1 approves the state model (F-02)
and the branch's race/test problems are dealt with.

## Baseline (Phase 2)

| Command | Result | Notes |
|---|---|---|
| `cd go && go build ./...` | pass | |
| `cd go && go vet ./...` | pass | |
| `cd go && go test -race -count=1 ./...` | **pass** (38.5 s) | Real Postgres contract (`store/postgres ok 7.9s`); e2e ok 5.3s |
| `task test:web` | **pass** | 58 tests (api-client 10, protocol 4, web 44) |
| `task test:python` | **pass** | 12 tests; one Starlette deprecation warning |
| `task generate && git diff --exit-code` | **pass** | no drift |
| `task proto:breaking` | **pass** | exit 0 vs `main` |
| `go test -race -count=50 ./internal/controlplane/workers/gateway/...` | **FAIL** | 1 data race in ~50 runs (~2 %) — F-04 |
| `go test -race -count=30 ./internal/controlplane/terminals/...` | pass | |
| `govulncheck`, `pnpm audit`, coverage, full `task lint` | not run | see "not covered" |

Flaky test: `TestConnectingNeedsALiveCredential` in
`internal/controlplane/workers/gateway` — race-detector failure ≈2 % at
package `-count=50`; **did not** reproduce in isolation at `-count=120`, so it
needs concurrent accept during `Drain` from neighbouring tests.

## Findings

Severity: Critical / High / Medium / Low. Confidence: **Verified**
(reproduced by a command/test/run) or **Reasoned** (from code; what would
prove it is given). Low findings are a table at the end of this section (same
evidence rule); High and Medium get a full block.

### F-01 · High · Verified · host / deployment
**Where:** `id ubuntu` → groups `ubuntu, adm, cdrom, sudo, dip, lxd, docker`;
units run `User=ubuntu` (`infra/deploy/systemd/*.service`).
**What:** the user that runs the product's services — including the worker
that runs the agent (`claude`/`codex`) — is in `sudo`, `docker` and `adm`.
**How it fails:** anything that gets code execution as `ubuntu` (the agent
itself is the obvious candidate — see the A5/#41 "agent can reach host
credentials" finding) can read the one-time setup token and logs via
`adm`/journal, `docker exec` into the production Postgres and read/write
`ro_prod` directly (bypassing AGENTS.md's "control plane is the only component
that talks to Postgres"), and escalate to root via `sudo`/`docker`. The setup
token is worth capturing exactly once, while `/setup` is open (F-13).
**Evidence:** `id` output; `systemctl status ro-control-plane` prints the
setup-token log line to the unprivileged user (value not recorded — token
prefix rules in the playbook); `/home/ubuntu/.config/remote-orchestrator/`
absent (worker not enrolled).
**Fix direction:** run the worker/agent under a dedicated unprivileged user
outside `sudo`/`docker`/`adm`; give the control plane its own DB role that no
host login uses. Owner: owner (host) + Claude Code (units).

### F-02 · High · Verified · supervised runs (off `main`) / hard rule
**Where:** `go/internal/controlplane/store/postgres/migrations/00004_runs.sql:14,43,85`
(on `runs/land-a2-a5`), `docs/architecture/state-model.md:92-97`.
**What:** the migration creates `agent_runs`, `executions` and
`approval_requests` (plus `events.subject_seq`) — entities the state model
still marks "awaiting the owner's approval".
**How it fails:** merging `runs/land-a2-a5` applies an unapproved schema;
AGENTS.md makes this a hard rule and the migration's own header says "this
migration must not merge before the owner approves that section".
**Evidence:** `git show runs/land-a2-a5:…/00004_runs.sql | head` shows both
the header and `CREATE TABLE agent_runs`; `state-model.md:94` "No migration
may add these tables until the owner approves this section."
**Fix direction:** keep the branch unmerged until A1 records the approval as a
D-0xx entry. Owner: Claude Code.

### F-03 · Medium · Verified · supervised runs (off `main`)
**Where:** `go/internal/controlplane/runs/fixture_test.go:85,87,108` on
`runs/a8-service`.
**What:** the package's own tests do not compile (`undefined: execExecution`
twice; `declared and not used: ctx`), so the WIP's behaviour cannot be
exercised. Production code does build.
**How it fails:** `go test ./internal/controlplane/runs/...` fails to build;
any regression in the service is invisible. (Rated Medium: this is an
unpushed WIP save point, not a merged defect.)
**Evidence:** `go test` build output on the `runs/a8-service` worktree.
**Fix direction:** finish the rename (`execution.Execution`) and drop the
unused `ctx`. Owner: Claude Code.

### F-04 · Medium · Verified · gateway (on `main`)
**Where:** `go/internal/controlplane/workers/gateway/gateway.go:110`
(`h.conns.Add(1)`) and `:133` (`h.conns.Wait()` in `Drain`).
**What:** a `sync.WaitGroup` Add/Wait data race: a new worker connection is
accepted while `Drain` is in `Wait()`. This is documented misuse and the race
detector flags it.
**How it fails:** under repetition, `Drain` can return before all connections
have recorded their session end — so shutdown can miss session-end bookkeeping
— and `go test -race` fails intermittently, which the AGENTS.md rule ("tests
run under the race detector, and new code must be race-clean") makes a
blocking condition.
**Evidence:**
`go test -race -count=50 ./internal/controlplane/workers/gateway/...` →
`WARNING: DATA RACE` (`Drain.func1` write at `gateway.go:133` vs `ServeHTTP`
read at `:110`), `--- FAIL: TestConnectingNeedsALiveCredential`,
`FAIL …/gateway 35.925s`. Fails ≈1 run in 50 (~2 %); not reproducible in
isolation (`-count=120` → 0), so it needs the package's concurrent tests.
**Fix direction:** count live connections with a mutex-guarded counter and a
condition/broadcast (or gate `Add` with the same mutex `Drain` takes) instead
of `sync.WaitGroup`. Owner: Claude Code.

### F-05 · Medium · Verified · accounts
**Where:** `go/cmd/control-plane/main.go:44-52`; `accounts/service.go:180`
(`CreateAccount`), `:453` (`ResetPassword`).
**What:** the admin command promised by D-015 A1 / design §7
(`control-plane account create`, `… reset-password`) is not wired to any CLI
verb; `main.go` accepts only `serve`, `migrate up|status`, `version`.
**How it fails:** with a public deployment, an owner who forgets the single
password, or wants a second account, has no supported path — `POST
/api/v1/auth/setup` returns 409 once the first account exists. Recovery is
manual SQL. The methods are referenced only from tests
(`internal/e2e/auth_test.go:47`), so CI does not exercise a CLI path.
**Evidence:** `grep -rn "account create\|ResetPassword\|CreateAccount"
go/cmd` → no matches; spec §7 wording; plan Task 12 ticked despite a manual
step that depends on the command.
**Fix direction:** add the two subcommands calling the existing service
methods; fix Task 12. Owner: Claude Code.

### F-06 · Medium · Reasoned · terminal path
**Where:** `controlplane/terminals/hub.go:13-19` (`viewerQueueBytes = 32<<20`),
`:200-214` (`enqueue`), `:189-195` (`drop`); snapshot at
`worker/session/session.go:592-624`; `daemon.go:68-70` (`RO_SNAPSHOT_LINES`
defaults to 50000, unbounded).
**What:** the per-viewer byte budget is fixed at 32 MiB but the snapshot it
must hold is unbounded (`RO_SNAPSHOT_LINES` lines of `capture-pane -e`).
**How it fails:** a tab opens on a session whose scrollback captures to >32
MiB; the worker bursts 32 KiB frames faster than the browser drains; the queue
exceeds the budget, `enqueue` fails, `drop` closes the socket with
`StatusTryAgainLater`, the tab reconnects and is re-sent a fresh snapshot → a
drop/reconnect loop that never renders, plus repeated large transfers. D-013
already calls a 50,000-line snapshot "several megabytes".
**Evidence (mechanism):** `hub.go:202` (`v.queued + len(f) > viewerQueueBytes`);
comment at `hub.go:15` asserts the budget "holds a whole snapshot" with no
bound tying the two numbers. Not reproduced end-to-end (needs a slow WS reader
and a >32 MiB capture).
**Fix direction:** derive `viewerQueueBytes` from the snapshot bound, cap
`RO_SNAPSHOT_LINES`/capture size at startup, or re-snapshot incrementally.
Owner: Claude Code.

### F-07 · Medium · Reasoned · worker connection / secrets
**Where:** `worker/daemon/daemon.go:140-143` (`RO_CONTROL_PLANE_URL` overrides
the credential's `server_url`); `worker/connection/connection.go:333-349`
(http→ws, no loopback check), `:134-136` (attaches `Authorization: Bearer
rowk_…`).
**What:** the worker does not send its long-lived secret only to the server it
joined; the override host is trusted unconditionally and plain `http` is
accepted with no `--allow-http` gate (unlike `ro-worker join`).
**How it fails:** with a credential joined to `https://ro.example.com`, an
operator or an injected unit env sets
`RO_CONTROL_PLANE_URL=http://other.example.net:8080`; the worker dials
`ws://other.example.net:8080/worker/v1` and sends `rowk_…` in clear. An
on-path attacker who captures it can impersonate this worker to the real
control plane.
**Evidence:** the code path above; `daemon_test.go:446-454` asserts the
override is dialled but no test covers a non-loopback `http` override; the
join path refuses exactly this (`daemon/join.go:43-45`).
**Fix direction:** when the override differs from `cred.ServerURL`, refuse or
warn, and apply the join path's plain-http loopback rule. Owner: Claude Code.

### F-08 · Medium · Reasoned · cli
**Where:** `go/cmd/ro/main.go:89-104`; `cmd/ro/auth.go:173,208`.
**What:** `ro login` sends the account password over plain `http://` to a
remote host and stores the returned `rols_…` token against that URL, so every
later `ro` request also sends the token in the clear. No `--allow-http` gate.
**How it fails:** `ro --control-plane http://203.0.113.5:8080 login` (or
`RO_CONTROL_PLANE_URL=…`) posts the password to the host; a passive observer
reads it, then reads the bearer token on every later command.
**Evidence:** the CLI flag set defines only `-control-plane`/`-json`
(`main.go:53-54`); no scheme/loopback check anywhere in `cmd/ro`;
`daemon/join.go:43-45` shows the intended guard.
**Fix direction:** reuse the join rule for `login` and for sending a stored
token. Owner: Claude Code.

### F-09 · Medium · Verified · deployment / drift
**Where:** `/opt/remote-orchestrator/src` HEAD = `b7561d8`; `main` = `bc54f91`.
**What:** production is **34 commits behind `main`** (playbook says 33).
**How it fails:** the running binaries predate #42, so a browser tab opened
while its worker announces is wrongly shown "worker offline"; the `update`
path from #39 is also absent. User-visible.
**Evidence:** `git rev-list --count b7561d8..main` → 34;
`git log --oneline b7561d8..main` lists "Wait, not offline…" (`58ea3f4`);
`/opt/remote-orchestrator/bin/` dated Oct 15 21:18.
**Fix direction:** merge/land #42, run `install.sh update`, add a drift alarm.
Owner: owner/Claude Code.

### F-10 · Medium · Verified · nginx / security headers
**Where:** `infra/deploy/nginx/ro.conf:39-40` (only `Strict-Transport-Security`
and `Cache-Control`).
**What:** no CSP, `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`
or `Permissions-Policy` on any response, including the authenticated
dashboard; `X-Powered-By: Next.js` leaks the stack.
**How it fails:** the signed-in dashboard can be framed by an attacker page
(clickjacking of the terminal and Add-worker UI); responses are open to MIME
sniffing; there is no script-injection backstop.
**Evidence:** `curl -sI https://cockpit.harshsaw.ca/` shows only HSTS +
Cache-Control (plus Next headers); `grep -n add_header ro.conf` → lines 39-40.
**Fix direction:** add the four static headers at server level; a
Next-compatible CSP is a larger job. Owner: Claude Code.

### F-11 · Medium · Verified · deployment / reproducibility
**Where:** `/opt/remote-orchestrator/deploy/` vs `infra/deploy/` on `main`.
**What:** the deployed deploy tree is stale: `README.md` 4601 vs 7158 bytes,
**no `install.sh`**, and an older `nginx/ro.conf` (no `/downloads/`) while the
live site file matches `main`.
**How it fails:** the files the installer left on the host cannot reproduce
the running config; a future operator cannot tell which is authoritative and
has no `install.sh` to run `update` from.
**Evidence:** `wc -c` on both READMEs; `ls /opt/…/deploy/`; `diff` of the live
site with `main` → IDENTICAL.
**Fix direction:** re-run install/update from a pinned `main` and have
`update` refresh `DEP`. Owner: owner/Claude Code.

### F-12 · Medium · Verified · backups
**Where:** `infra/deploy/ro-backup.sh`; `infra/deploy/README.md:128`.
**What:** no restore test anywhere (only a manual `pg_restore` line in the
README). The three dumps on disk are all exactly 21657 bytes — the size of an
empty database.
**How it fails:** an unrestorable dump is discovered only during a real
recovery. The playbook's rule: a backup never restored is a finding.
**Evidence:** `grep -rn pg_restore` → docs only; `ls -la
/home/ubuntu/backups/remote-orchestrator/` → three 21657-byte dumps, `0600`;
timer ran today (exit 0).
**Fix direction:** a scheduled/manual restore into a scratch DB plus a
row-count check. Owner: Claude Code. (Confidence Verified for "no restore
test"; "dumps are empty" inferred from size.)

### F-13 · Medium · Verified · exposure / first run
**Where:** live `GET https://cockpit.harshsaw.ca/api/v1/auth/setup` →
`{"needed":true}`; `/setup` → 200.
**What:** production is live but unclaimed; the only gate is the one-time
setup token, which (per F-01) is printed to a journal the `ubuntu` user can
read.
**How it fails:** whoever holds the token creates the first account and owns
the instance. This is the known pending install step, recorded because it is
live and public *and* combined with F-01's journal access.
**Evidence:** the two curls above; `GET /api/v1/auth/me` → 401.
**Fix direction:** finish `/setup`, confirm `needed:false`; treat F-01 as the
mitigation that makes the window safe. Owner: owner.

### F-14 · Medium · Verified · CI
**Where:** `.github/workflows/ci.yml:66-67,84-85,100-101,118`;
`Taskfile.yml:153-167`.
**What:** the `lint:names` hard-rule check is not run by CI; the umbrella
`task lint` includes it but CI calls the sub-tasks directly.
**How it fails:** a retired name (`csess`, `ClaudeSession`, `claude_session`)
anywhere outside `docs/`, `Taskfile.yml` or `*_pb2.py` merges green.
**Evidence:** `grep -n "lint:names" .github/workflows/ci.yml` → no match.
**Fix direction:** add `task lint:names` to one job. Owner: Claude Code.

### F-15 · Medium · Reasoned · CI
**Where:** `ci.yml:69-85,87-101`; fix only on `ci/harden-workflow`.
**What:** CI never runs a production build (`build:web`/`build:python`/
`build:go`). A Next.js build-only failure or `uv build` failure merges green.
**Evidence:** the web/python jobs end at `test:*`; `grep build: ci.yml` → none;
`git show ci/harden-workflow:.github/workflows/ci.yml` has them.
**Fix direction:** land the build steps. Owner: Claude Code.

### F-16 · Medium · Verified · CI supply chain
**Where:** `ci.yml:53-55`.
**What:** `golangci-lint` is installed by piping `install.sh` fetched from
`golangci-lint/**HEAD**`, with no checksum. Only the version is pinned.
**How it fails:** a changed upstream `install.sh` on HEAD runs arbitrary code
in CI with the workflow token.
**Evidence:** the pipeline at `ci.yml:54-55`.
**Fix direction:** pin the script to a tag/SHA or install a pinned release
tarball by URL + checksum. Owner: Claude Code.

### F-17 · Medium · Verified · CI supply chain
**Where:** `ci.yml` lines 42–139 (15 `uses:` refs).
**What:** every action is pinned by mutable major tag (`actions/checkout@v4`,
…), not a commit SHA.
**How it fails:** a moved/compromised tag runs in this repo's CI.
**Evidence:** `grep -nE "uses:.*@" ci.yml` → no 40-hex refs.
**Fix direction:** pin to SHAs (comment the version) and add Dependabot.
Owner: Claude Code.

### F-18 · Medium · Verified · CI / tests
**Where:** `worker/pty/tmux_test.go:21`, `worker/session/session_test.go:432`;
no tmux step in `ci.yml` or `Taskfile.yml`.
**What:** tmux-backed tests `t.Skip` when tmux is missing, and CI installs no
tmux, so CI can be green without exercising the tmux/PTY path.
**How it fails:** a tmux regression never shows in CI.
**Evidence:** reproduced with `PATH` lacking tmux → all tmux tests SKIP;
`grep -rn tmux .github Taskfile.yml` → no matches. Not fixed on
`ci/harden-workflow` either.
**Fix direction:** add an explicit tmux install/assert. Owner: Claude Code.

### F-19 · Medium · Verified · developer experience
**Where:** `README.md:108-124`; `Taskfile.yml:15-44` (`_need:*`).
**What:** `task`, `buf`, `golangci-lint` live in `$(go env GOPATH)/bin`, off
`PATH` here and undocumented; `task setup`'s preconditions do not cover `task`
itself.
**How it fails:** a fresh contributor follows the README → `task setup` →
`command not found: task`, with no hint.
**Evidence:** `which task buf golangci-lint` → not found; after prepending the
GOPATH bin dir, `task setup` succeeded in a fresh clone.
**Fix direction:** one README line and/or a `task doctor`. Owner: Claude Code.

### F-20 · Medium · Verified · DX / deployment structure
**Where:** `README.md:118-133`; `.env.example`
(`RO_CONTROL_PLANE_ADDR=127.0.0.1:8080`, `RO_WEB_PORT=3000`);
`Taskfile.yml:72-104`; `compose.yaml`.
**What:** the documented dev ports collide with live services (8080 is
`acp-hub-1`; 3000 is the **production** dashboard), and the dev compose
Postgres container is the same one that hosts `ro_prod`.
**How it fails:** `task dev:web` binds 3000 → a browser shows production
thinking it is dev; `task infra:up`/`infra:down` can bounce production (this
actually happened during this review — see the incident note).
**Evidence:** `docker ps` → `acp-hub-1 127.0.0.1:8080`; `ss -ltnp` → 3000
`next-server`; `docker exec remote-orchestrator-postgres-1 psql -U ro -lqt`
lists both `remote_orchestrator` and `ro_prod`; compose recreated the container.
**Fix direction:** give the compose stack its own project name/volume/port and
its own Postgres container; document port overrides. Owner: Claude Code (dev)
/ owner (production container). **This is the most damaging DX/structural
finding.**

### F-21 · Medium · Reasoned · supervised runs (off `main`)
**Where:** `store/postgres/runs.go:24-37`, `store/memory/runs.go:22` on
`runs/land-a2-a5`.
**What:** an empty `accountID` is a wildcard (`WHERE id = $1 AND ($2 = '' OR
account_id = $2)`), not "no match".
**How it fails:** a caller that passes `""` (a typo, a future unguarded route)
sees every tenant's runs. The A8 service is guarded at the HTTP edge, but its
internal calls deliberately use `""`.
**Evidence:** the two SQL predicates; A8 guards at `runs/routes.go:431-434`.
**Fix direction:** use an explicit "all tenants" sentinel/system method that
no HTTP path can reach. Owner: Claude Code.

### F-22 · Medium · Reasoned · supervised runs (off `main`) / F1–F4, F12
**Where:** `worker/executor/executor.go:381-440` (`Resume`/`Held`/`EndAcked`),
`connection.go:80-85` (`Hooks`).
**What:** the worker side of the design §4 reconnect sequence is not
implemented: nothing sends `HeldExecutions`; nothing consumes
`HeldExecutionsReply`/`ExecutionEventsAck`. The methods exist with no
non-test caller.
**How it fails:** on reconnect (F1/F2), buffered events stop at the ack
boundary and never replay, and a recovery end report (F4/F12) can never be
sent because no `HeldExecutions` triggers `answerHeld`. Half the failure model
is unreachable once the executor is wired.
**Evidence:** `grep -rln HeldExecutions go/` → generated code, contract tests,
the A8 package; the executor never builds one; `Sender` is only `discard{}`.
**Fix direction:** assign the reconnect sender in the plan and wire
`Held`/`Resume`/`EndAcked`. Owner: Claude Code.

### Low findings

| # | Sev | Conf. | Area | Where | Scenario |
|---|---|---|---|---|---|
| F-23 | Low | Verified | auth | `auth/password.go:132,135` | `parsePHC` accepts trailing junk (`v=19junk`); a corrupted hash reads as a permanent wrong password (`ok=false, err=nil`) instead of an error. Scratch overlay confirmed. |
| F-24 | Low | Reasoned | auth | `api/auth.go:54-73`; `accounts/service.go:151` | `POST /auth/setup` has no rate limit (login and join do); exploitable only if `RO_SETUP_TOKEN` is weak (default is 128-bit). |
| F-25 | Low | Reasoned | docs | `api/middleware.go:159-170` | `clientIP` comment says the deploy uses Caddy/Next.js; it is nginx (which replaces XFF). No runtime effect; a future reader could deploy the wrong assumption. |
| F-26 | Low | Reasoned | test-gap | `transport/workerws/workerws.go:33`; `gateway.go:113` | No test sends a >64 KiB frame and asserts refusal; `SetReadLimit` behaviour is unpinned. |
| F-27 | Low | Verified | stores | `memory/memory.go:109-118` vs `postgres/postgres.go:131-135` | `LatestSession` differs: memory picks last-inserted, Postgres picks max `started_at`. The contract never produces out-of-order inserts, so it passes on both. Fails visibly if the clock steps back between connections. |
| F-28 | Low | Reasoned | stores | `memory/memory.go:190-239` vs `postgres.go:352-385` | memory keeps nanosecond session times Postgres truncates to µs; contract uses whole seconds, so it cannot catch it. |
| F-29 | Low | Reasoned | cli | `cmd/ro/auth.go:122-129` | `saveCLIConfig` omits `Sync()` before rename; a crash can leave a zero-length `cli.json` (recoverable by logging in again). |
| F-30 | Low | Verified | contract | `api/api.go:102` vs `protocol/openapi/…/openapi.yaml` | The WebSocket stream route is implemented but absent from OpenAPI (prose only), so it is absent from `@ro/api-client` codegen and the published contract. |
| F-31 | Low | Verified | deploy | control-plane startup log | binary reports `version:"0.0.0-dev"`; drift is invisible from the service. |
| F-32 | Low | Verified | deploy | `infra/deploy/nginx/ro.conf:67,74` | `proxy_read_timeout 1h` closes an idle terminal WS after an hour (tmux survives; tab reconnects). |
| F-33 | Low | Reasoned | deploy | `infra/deploy/install.sh:214-228` | `update` has no rollback (unlike `tls`): binaries and migrations are not transactional; a mid-update failure leaves partial state. |
| F-34 | Low | Reasoned | deploy | `infra/deploy/install.sh:205` | the join code is interpolated into a `bash -c` single-quoted string; a code with a quote/newline would break out (real codes are `XXXX-XXXX`, operator-typed). |
| F-35 | Low | Verified | deploy | `infra/deploy/systemd/*.service` | hardening is uneven: `ro-worker.service` (which runs the agent) has none of `NoNewPrivileges`/`ProtectSystem`/`PrivateTmp`; `ro-web` lacks `ProtectSystem`. Suggest a safe subset (not `PrivateTmp`/`ProtectHome` on the worker — tmux sockets and the workspace). |
| F-36 | Low | Verified | repo hygiene | `backups/` at repo root | untracked **and** not gitignored (`git check-ignore backups/` → exit 1); one `git add -A` commits a DB dump. |
| F-37 | Medium | Verified | host | `ss -ltnp` | besides 80/443, the host exposes 111 (rpcbind), 631 (CUPS), 2222, 22, 19999 (Netdata), 50001–50004 on all interfaces. Host risk, separate from the product. |
| F-38 | Low | Verified | ci-docs | `STATUS.md`, playbook | both say `ci/harden-workflow` adds `lint:names` and a tmux step; it adds neither (`git show ci/harden-workflow` = 5 insertions, 1 deletion). The record is wrong. |
| F-39 | Low | Verified | dx | `Taskfile.yml`; `infra/deploy/check.sh` | missing `test:e2e`, a flake-hunt/repeat task, and a `deploy:check` wrapper even though `check.sh` exists and is safe locally. |
| F-40 | Low | Verified | ci | `ci.yml:119-124` | `buf breaking` runs only for `pull_request`; a direct push to `main` is not wire-checked. |
| F-41 | Low | Reasoned | ci | `ci.yml:18-20` | no `timeout-minutes` (default 360) and `cancel-in-progress: true` applies to `main`, so a fast second merge can cancel the first `main` run's checks. |
| F-42 | Low | Verified | dx | `Taskfile.yml:157-167` | `lint:names` uses `git grep`, which misses untracked files. |
| F-43 | Low | Verified | hygiene | local branches | five branches are fully on `main` (delete candidates); seven hold commits on no remote; several upstreams are misconfigured. Owner decides. |
| F-44 | Low | Reasoned | ci | `.github/` | no dependency/action update automation (`dependabot.yml` absent). |
| F-45 | Low | Reasoned | dx | `Taskfile.yml:88-92` | `dev:worker` lacks a `tmux` precondition and a non-empty `RO_WORKSPACE_DIR` check. |
| F-46 | Low | Reasoned | supervised runs (off `main`) | `go/internal/controlplane/runs/worker.go:179-192` | `answerHeld` does not retry the `HeldExecutionsReply` if `Send` fails; only DB errors are retried. Reachable only once A8/A9 is wired. |

## Known findings re-checked (Phase 4)

`runs/land-a2-a5` (+ `a6-with-a5-fix`, whose A5/A6 files are byte-identical).

| Known finding | Status | Where |
|---|---|---|
| A2-1 symlinks not resolved in `inWorktree` | **open** | `domain/approval/policy.go:126-145` |
| A2-2 `Accepted` does not carry the accepting instance | **fixed** | `domain/execution/execution.go:130,192-202`; `storetest/runs.go:292` |
| A2-3 path-less reads allowed | **open** | `domain/approval/policy.go:84-88` |
| A2-4 `Admit` does not bound a gap's end | **open · Verified** | `domain/execution/seq.go:48-57` (a `MaxUint64-1` gap is admitted; `last+1` then wraps) |
| A3-1 approval decided by another account / inserted decided | open (store); mitigated in A8 | `store/postgres/runs.go:249-259` |
| A3-2 execution/approval reads not account-scoped | open (store); mitigated in A8 | `store/store.go:82-90`; `postgres/runs.go:45-71` |
| A3-3 lock order execution → session | open (latent) | `postgres/runs.go:149` then `:158` |
| A4-1 refused worker backoff grows to ~65 s | open | `worker/connection/connection.go:119-146`; `gateway.go:40-43` |
| A4-2 old refused binary exits instead of retrying | open | `cmd/ro-worker/main.go:46-51` |
| A5-1 failed write can reuse seqs | open | `worker/executor/buffer.go:159-185,105-132` |
| A5-2 ended executions keep a file handle + goroutine | open | `worker/executor/executor.go:406-423,210-228` |
| A5-3 unknown policy runs Codex as `workspace-write` | open | `worker/agents/acp.go:43-48` |
| A5-4 `SSH_AUTH_SOCK`/`GH_TOKEN` reach the agent | open | `worker/executor/executor.go:488-502` |
| #41-1 recovery report says `verified` when stop unconfirmed (F5) | **fixed** | `worker/executor/executor.go:271-274` |
| #41-2 nothing keeps the agent off host git/`gh` creds | open (= A5-4) | as above |
| P4-06 gateway `WaitGroup` race "pre-existing on main" | **confirmed on `main`** | see F-04 |

The feature is **inert**: `gateway.WithExecutions` has no caller,
`daemon.Config.Executions` is always nil, no control-plane service exists.
F1–F4/F7/F10–F12 handling is absent or unreachable (table in
`notes/phase-4.md`). **Do not open `runs/land-a2-a5` as a PR as-is** (F-02,
F-04, F-22).

## Deployment (Phase 5)

Product findings are F-09 … F-13, F-31 … F-35 above. Host findings are F-01
and F-37. Verified good: the live nginx site is byte-identical to `main`; the
systemd units and `ro-backup.sh` match `main`; HTTP→HTTPS 301 + HSTS;
`/api/` `no-store` and unauthenticated `/api/v1/workers` → **401**;
control-plane `/health`/`/ready` loopback-only; product ports loopback-only;
backup timer fired today, dumps `0600`; cert valid 16 Oct 2026 → 14 Jan 2027;
`infra/deploy/check.sh` passes.

### OWNER ONLY (run these yourself)

- `journalctl -u ro-control-plane` — contains the one-time setup token (F-13).
- `sudo ufw status verbose`; `sudo ss -ltnp` — confirm/attribute the public
  listeners (F-37).
- `sudo nginx -T`; `sudo certbot renew --dry-run`.
- Read `/etc/remote-orchestrator/*.env` (secrets; modes confirmed
  `control-plane.env` 0600 root, others 0640 root:ubuntu).
- A **restore test** of the newest dump into a scratch database (F-12).
- Decide the production-vs-dev Postgres split (F-20).

## CI and developer experience (Phase 6)

F-14 … F-20, F-38 … F-45. The control-plane-only-Postgres rule is genuinely
enforced (Go `depguard` + Python import bans, both run in CI), and the
codegen-drift gate is meaningful (no drift on `main`). Main gaps: `lint:names`
and tmux are not in CI; there is no production build; actions and the
`golangci-lint` installer are not pinned; tools are off `PATH` and
undocumented.

## Possibilities (Phase 7)

| Idea | Problem | Where | Size | Risk |
|---|---|---|---|---|
| Fuzz targets: `terminals/wire.go` (done ad hoc, add to repo), `platform/ids` parsing, gateway protobuf decode, `platform/logging` redaction | unexercised parsers | those files | S–M | low |
| Property tests for the A2 approval policy/seq rules | budget/approval correctness is the riskiest new logic | `domain/approval`, `domain/execution` (off main) | M | low |
| Chaos e2e: kill worker/control plane mid-stream (F1–F4) | the failure model is asserted by unit tests, not end to end | `internal/e2e` | M | medium |
| Drift alarm: compare running commit to `main`; stamp `-ldflags -X` | F-09/F-31 drift is invisible | `infra/deploy`, `platform/version` | S | low |
| Automated backup restore into a scratch DB | F-12 | `infra/deploy/ro-backup.sh`, Taskfile | S–M | low (needs a second DB) |
| systemd sandboxing for the worker; a dedicated unprivileged service user | F-01/F-35 | `infra/deploy/systemd`, host | S | medium (tmux/workspace) |
| Stacked-PR guard: a check that a PR's base is `main` or still open | the same trap left Tasks 7–9 and A2–A5 off `main` twice | CI | S | low |
| Blue/green or rollback for `install.sh update` | F-33 | `infra/deploy/install.sh` | M | medium |

## Questions for the owner

1. Is the missing `control-plane account create`/`reset-password` deliberately
   deferred (F-05), or an oversight? Either way the site has no supported
   password recovery today.
2. Is production intentionally sharing the dev compose Postgres container
   (F-20)? If so, `task infra:up`/`infra:down` can bounce production.
3. Does "bytes travel end to end unchanged" cover the `capture-pane` snapshot
   `\n`→`\r\n` rewrite (`worker/pty/tmux.go:100-108`), or only the live PTY
   stream? (T-02 in `notes/phase-3-terminal-stores.md`.)
4. Should account-scoped store reads take an explicit "system" flag instead of
   `""` meaning "all tenants" (F-21)?
5. Is the worker side of the design §4 reconnect sequence assigned to a task
   (F-22)? It is absent from the plan text and every branch reviewed.
6. Should the five fully-merged local branches be deleted, and the local-only
   ones (`runs/land-a2-a5`, `runs/a6-with-a5-fix`, `fix/real-test-inconclusive`,
   `ui/radix-primitives`, `ci/*`) be pushed before cleanup (F-43)?

## What was not covered

- **`govulncheck`, `pnpm audit`, coverage:** not run (not installed; out of
  core scope).
- **Full `task lint` (golangci-lint) and `task test:go`:** the sub-tasks were
  exercised (name/proto lint pass; the full Go suite ran directly), but the
  umbrella `task lint` was not run end to end.
- **F-06 (snapshot drop):** reasoned from code, not reproduced end to end
  (needs a slow WS reader and a >32 MiB capture).
- **F-07/F-08 (cleartext secrets):** reasoned from the exact code path; not
  reproduced over a live network.
- **F-13:** the live `/setup` window was observed, not completed.
- **Off-`main` branches:** `runs/a8-service` tests do not compile, so its
  behaviour is reasoned, not exercised; `runs/a6-with-a5-fix` was not tested
  separately (identical A5/A6 files).
- **Deployment:** no service was reconfigured; `journalctl`, `ufw`, `nginx -T`
  and env files are left to the owner (see OWNER ONLY). A production Postgres
  container recreate did occur via a sub-reviewer's `task infra:up` (see the
  incident note) — no `ro_prod` data was read and the service recovered.
- **GitHub settings** (branch protection, required checks, secret scopes)
  were not queried.

## Files written by this review

`docs/reviews/2026-10-17-deepseek-review.md` (this report) and
`docs/reviews/notes/phase-{0,1,2,3-auth-gateway,3-terminal-stores,3-cli-protocol-ui,4,5,6}.md`.
`git status` shows no changes outside `docs/reviews/`; no secret values are
recorded anywhere.
