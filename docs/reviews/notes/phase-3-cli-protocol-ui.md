# Review notes — Phase 3.5–3.8 (CLI/join, protocol/API, dashboard, hard-rule sweep)

Reviewer: DeepSeek V4.1 subagent. Read-only. Branch `main` @ `bc54f91`.
Playbook: `docs/reviews/2026-10-16-deepseek-review-playbook.md`.
Scope: Phase 3.5 (CLI and worker join), 3.6 (protocol and API contract),
3.7 (dashboard, review-only, `ui`), 3.8 (hard-rule sweep).

Format follows Phase 8. Severity: Critical / High / Medium / Low.
Confidence: **Verified** (reproduced via a command/test/read of a run) or
**Reasoned** (from code; the note says what would prove it).
Nothing below is an Appendix A known item unless explicitly labelled.

Read-only commands used: `git log/show/diff`, `grep`, `sed`, reading files,
`cd go && go build ./...`, `go test -race -count=1` on the packages in scope.
I did not run `task generate` (buf is not installed on this machine), so
generated-code drift is reasoned from `git log`/diffs, not regenerated.

---

## Phase 3.5 — CLI and worker join

Files read: `go/cmd/ro/main.go`, `go/cmd/ro/auth.go`, `go/cmd/ro/identity.go`,
`go/cmd/ro-worker/main.go`, `go/internal/worker/daemon/{daemon,join}.go`,
`go/internal/worker/identity/{identity,credential,lock_unix,lock_other}.go`,
`go/internal/worker/connection/connection.go`, `go/internal/worker/session/session.go`.

### Findings

#### F-3.5-01 · Medium · Reasoned · cli
**Where:** `go/cmd/ro/main.go:89-104`, `go/cmd/ro/auth.go:173`
**What:** `ro login` will send the account password over plain `http://` to a
remote host, and store the returned `rols_…` session token against that
`http://` URL so every later `ro` request also sends the token in cleartext.
There is no `--allow-http` gate and no warning, unlike `ro-worker join`.
**How it fails:** an operator runs
`ro --control-plane http://203.0.113.5:8080 login` (or sets
`RO_CONTROL_PLANE_URL=http://203.0.113.5:8080`). `main.go:89-100` accepts the
http base; `auth.go:173` POSTs the email and password to it; `auth.go:208`
saves `{server_url: http://203.0.113.5:8080, token: rols_…}`. A passive
on-path observer reads the password, and afterwards every `ro status` /
`ro logout` sends `Authorization: Bearer rols_…` in the clear
(`main.go:95-104`).
**Evidence (code path):** the CLI flag set defines only `-control-plane` and
`-json` (`main.go:53-54`); no scheme/loopback check exists anywhere in
`cmd/ro`. `ro-worker join` guards exactly this case:
`go/internal/worker/daemon/join.go:43-45` refuses `http` to a non-loopback host
unless `--allow-http`, with a test (`daemon_test.go:387-401`). The CLI has no
equivalent.
**Fix direction:** reuse the join rule: refuse a non-loopback `http://` base
for `login` (and for sending a stored token) unless a new `--allow-http`
flag is passed. Owner: Claude Code.

#### F-3.5-02 · Medium · Reasoned · cli
**Where:** `go/internal/worker/daemon/daemon.go:140-143`,
`go/internal/worker/connection/connection.go:333-349` (and `:134-136`)
**What:** The worker does **not** send its secret only to the server it joined.
`RO_CONTROL_PLANE_URL` replaces the credential's `server_url` outright, and
`connection.endpointURL` accepts `http`→`ws` with no loopback/`--allow-http`
check, so the long-lived `rowk_…` secret can be delivered in cleartext to an
unrelated host.
**How it fails:** with a credential joined to `https://ro.example.com`, an
operator (or an injected unit-file env) sets
`RO_CONTROL_PLANE_URL=http://worker.example.net:8080`. `daemon.go:141-143`
overrides the URL; `connection.Run` dials `ws://worker.example.net:8080/worker/v1`
(`connection.go:347`, scheme mapped at `:338-345`); `session()` attaches
`Authorization: Bearer rowk_…` (`connection.go:134-136`). The secret crosses
the network unencrypted to a host that is not the one that issued it. An
on-path attacker who captures it can impersonate this worker to the real
control plane.
**Evidence (code path):** `daemon.go:140-143` is a deliberate override (the
config comment at `daemon.go:36-38` says so, and `daemon_test.go:446-454`
asserts the worker dials `RO_CONTROL_PLANE_URL`), but no test covers a
non-loopback http override. Compare the CLI, which scopes the token to its
issuer (`main.go:101-104`) and the join path, which gates plain http
(`join.go:43-45`).
**Fix direction:** when `RO_CONTROL_PLANE_URL` differs from
`cred.ServerURL`, either refuse or warn, and apply the same plain-http
loopback rule that `join` uses. Owner: Claude Code.

#### F-3.5-03 · Low · Reasoned · cli
**Where:** `go/cmd/ro/auth.go:101-130` (rename at `:129`)
**What:** `saveCLIConfig` writes a temp file and renames it but never `Sync()`s
the temp file before the rename, unlike the worker's identity/credential
writer (`go/internal/worker/identity/identity.go:98`).
**How it fails:** on a crash or power loss shortly after `ro login`, the
rename can be durable while the file's data is not, leaving `cli.json`
zero-length. The next `ro` run then reports `unreadable cli.json; run ro
login` (`main.go:80-84`) and the session token is lost (recoverable by
logging in again, hence Low).
**Evidence (code path):** `auth.go:122-129` writes and renames with no
`Sync`; `identity.go:98-105` does `Sync` before `Close`/`Rename` on the same
pattern. `auth_test.go:72` checks mode 0600, not durability.
**Fix direction:** add `tmp.Sync()` before `tmp.Close()`. Owner: Claude Code.

### Verified-good (no finding)

- **File permissions.** `cli.json` dir `0700`, file `0600`
  (`auth.go:106,118`); credential/identity dir `0700`, file `0600`
  (`identity.go:77,90`); lock file `0600` (`lock_unix.go:20`). Tests assert
  0600 (`cmd/ro/auth_test.go:72`, `identity/identity_test.go:34`,
  `identity/credential_test.go:29`).
- **Atomic writes.** All three files use temp-file + rename
  (`auth.go:113-129`, `identity.go:85-105`).
- **Token scoping in the CLI.** The token is attached only when the resolved
  base equals the stored `server_url` (`main.go:101-104`), the HTTP client
  never follows redirects (`main.go:97-99`, tested at
  `cmd/ro/auth_test.go:231-247`), and `revoke` trims the URL before use
  (`auth.go:214`). Good.
- **Join redirect safety.** `joinClient` never follows redirects
  (`daemon/join.go:27-29`, tested `daemon_test.go:480-495`).
- **State-dir lock.** `LockStateDir` uses `flock(LOCK_EX|LOCK_NB)`, second
  process gets `ErrStateDirLocked`, kernel releases on death
  (`identity/lock_unix.go:16-31`). `Run` and `Join` both take it before
  touching the credential (`daemon.go:127`, `join.go:46`). `session.New`
  runs before the lock but only validates config / `os.Stat` and starts no
  tmux client (`session/session.go:178-201`, tmux attach is in
  `rt.Start`→`TmuxBackend.Start`, called after the lock at `daemon.go:170`).
  Tests: `daemon_test.go:457-476`, `identity/credential_test.go:58-68`.
- **Exit code 3.** `connection.Run` returns `ErrCredentialRefused` on a 401
  dial (`connection.go:139-141`) and on `REASON_UNAUTHORIZED`
  (`connection.go:300-303`); `ro-worker` maps it to 3
  (`cmd/ro-worker/main.go:46-51`).
- **Loopback detection.** `loopbackHost` accepts `localhost` and any
  `net.IP.IsLoopback()` (`join.go:103-109`), covering `127.0.0.2` and `::1`
  (`url.Hostname()` strips the brackets).

### Questions (3.5)

- **Q-3.5-a:** `loopbackHost` does not resolve DNS, so
  `--server http://dev.internal` where that name resolves to `127.0.0.1` is
  refused and requires `--allow-http` (a false positive, safe direction).
  Is resolving the name intended? (`join.go:103-109`; test only covers
  `http://localhost:1` and a public IP, `daemon_test.go:387-401`.)
- **Q-3.5-b:** `daemon.go:141-143` overriding the credential's server is
  deliberate per the comment, but the join guard suggests the project treats
  plain http to a remote as unacceptable. Which wins? (See F-3.5-02.)
- **Q-3.5-c:** `--server https://host/some/path` passes validation (only
  scheme/host are checked, `join.go:40`) and the stored `server_url` keeps the
  path, which then becomes part of the worker WS path via `endpointURL`
  (`connection.go:347`). Harmless 404 in practice; is the path meant to be
  rejected?

---

## Phase 3.6 — Protocol and API contract

Files read: `protocol/proto/orchestrator/worker/v1/worker.proto` (+
`git log -p -- protocol/proto`), `protocol/openapi/public/v1/openapi.yaml`,
`go/internal/controlplane/api/{api,auth,join,middleware}.go`,
`go/gen/orchestrator/worker/v1/worker.pb.go`,
`packages/ts/api-client/src/{schema.gen.ts,index.ts}`,
`packages/ts/protocol/src/gen/.../worker_pb.ts`,
`python/packages/ro_protocol/src/.../worker_pb2.py`.

### Additive-only check (proto)

Clean. `git log -p -- protocol/proto` shows only three commits and every
change is additive:

| Commit | Change | Field numbers |
|---|---|---|
| `0480a6d` | add v1 | `WorkerMessage{1,2}`, `ControlPlaneMessage{1,2,3}` |
| `c77c8c1` | session messages | `WorkerMessage{3,4,5,6}`, `ControlPlaneMessage{4,5,6,7}`, `WorkerWelcome.features=5` (new) |
| `a2e19ad` | `WorkerRejected.Reason.REASON_UNAUTHORIZED=3` | new enum value |

No field renumbered or reused; the reserved `orchestrator.execution.v1`
package has only a README and never changed. Generated bindings moved in the
same commits (`git log --stat -- go/gen python/packages/ro_protocol
packages/ts/protocol/src/gen`), and the new enum/`features` are present in
all three (`worker.pb.go:44`, `worker_pb.ts`, `worker_pb2.py`), so no drift is
visible. (Not regenerated — see "What was not verified".)

### Route-by-route: `api.go` vs `openapi.yaml`

| `api.go` route | OpenAPI | Assessment |
|---|---|---|
| `GET /health` | yes | match |
| `GET /ready` | yes (200/503) | match |
| `GET /api/v1/auth/setup` | yes | match |
| `POST /api/v1/auth/setup` | yes (200/400/403/409) | match (handler `auth.go:60-71`) |
| `POST /api/v1/auth/login` | yes (200/400/401/403/429) | match (`auth.go:81-92`, `Retry-After` set) |
| `POST /api/v1/auth/logout` | yes (204/403) | match (`auth.go:97-104`) |
| `GET /api/v1/auth/me` | yes | match |
| `GET /api/v1/system/status` | yes | match |
| `GET /api/v1/workers` | yes | match |
| `GET /api/v1/workers/{id}` | yes (200/401/404) | match |
| `GET /api/v1/workers/{id}/sessions` | yes | match |
| `POST /api/v1/join-codes` | yes (201) | match |
| `POST /api/v1/workers/join` | yes (200/400/403/404/429) | match |
| `POST /api/v1/workers/{id}/revoke` | yes (204/401/403/404) | match |
| `GET /api/v1/sessions/{id}/stream` | **no path entry** (prose only) | **F-3.6-01** |
| `/api/v1/{projects,objectives,executions,approvals}` (+ trailing `/`) | prose only ("reserved … 501") | doc gap (intentional?) |
| `/api/` catch-all 404 | not documented | fine |

No OpenAPI path lacks an implemented route. Status codes and auth match. One
prose inconsistency: `openapi.yaml:17-18` lists the sessionless routes as
`setup`, `login`, `logout` but not `/api/v1/workers/join`, which is also
sessionless (`security: []` at `openapi.yaml:276`).

The TS client `schema.gen.ts` matches `openapi.yaml` exactly (same paths,
schemas, enums, `required`, status codes), and `index.ts` calls only those
paths. No drift there.

### Finding

#### F-3.6-01 · Low · Verified (by reading both files) · contract / test-gap
**Where:** `go/internal/controlplane/api/api.go:102` vs
`protocol/openapi/public/v1/openapi.yaml` (no `/api/v1/sessions/{id}/stream`
under `paths:`; described only at `openapi.yaml:224-227`)
**What:** the WebSocket terminal-stream route is implemented and registered
but is absent from the OpenAPI document, which is the source for
`@ro/api-client` codegen and the published contract.
**How it fails:** a consumer generating from the OpenAPI (docs, a client, a
mock like `apps/web/tests/test_auth_ui.py`) has no entry for the stream, so
its behaviour cannot be validated against the contract, and the contract
understates the surface. The route is real: `api.go:102` registers it, and
`openapi.yaml:224-227` even references it in prose.
**Evidence:** `grep -n "sessions/{id}/stream" openapi.yaml` → only the prose
lines; `schema.gen.ts` consequently has no such path.
**Fix direction:** either add a documented path entry (binary frames) or a
clear "not part of the JSON contract" note where clients can find it.
Owner: Claude Code.

### Questions (3.6)

- **Q-3.6-a:** `WorkerStatus`/path-param patterns are looser than
  `platform/ids.Valid` (e.g. `^worker_[0-9a-z]{26}$` allows `i/l/o/u` and a
  letter first; ids are Crockford-ish and first char is a digit). Intentional
  laxness, or should the pattern match `ids.Valid`?
- **Q-3.6-b:** is the `openapi.yaml:17-18` omission of the sessionless
  `workers/join` worth fixing, or covered by the per-operation
  `security: []`?

---

## Phase 3.7 — Dashboard (review-only, `ui`)

Files read: `apps/web/lib/{api,auth,status,terminal-stream,terminal-wire}.ts`,
`apps/web/app/{page,layout,add-worker,system-status}.tsx`,
`apps/web/app/{login,setup}/page.tsx`, `apps/web/app/session-terminal.tsx`,
`apps/web/next.config.ts`, `apps/web/tests/test_auth_ui.py`.

### New findings

None. Specifically checked and clean:

- **No token in `localStorage`/`sessionStorage`, no token in URLs.** Grep over
  `apps/web` finds no such use; the session is server-set (`auth.ts:1-6`), and
  `streamUrl` puts only the session id in the URL
  (`terminal-stream.ts:105-107`).
- **Cookie flags (set server-side, proxied through the rewrite).**
  `HttpOnly: true`, `SameSite: Lax`, `Secure` from `RO_COOKIE_SECURE`
  (`go/internal/controlplane/api/auth.go:118-123`). The dashboard never reads
  the cookie. `Secure` correctness depends on the deploy setting
  `RO_COOKIE_SECURE` (Phase 5).
- **Reconnect backoff.** Bounded (`BACKOFF_MS = [500,1000,2000,4000,8000]`,
  index capped at `session-terminal.tsx:248`) and reset on `onopen`
  (`:232`). No duplicate streams: `reopen()` nulls `ws` before closing the old
  socket, and every handler guards `ws !== sock`
  (`session-terminal.tsx:238,246,251-257`).
- **`next.config.ts` rewrite.** Target `${RO_CONTROL_PLANE_URL}/api/v1/:path*`
  (`next.config.ts:15-21`), fixed at build time (documented there),
  `transpilePackages` for the workspace packages. Only `/api/v1/*` is
  proxied; the rewrite carries the WS upgrade (per the comment and
  `go/internal/controlplane/terminals/proxy_test.go`).

### Known item re-checked (Appendix A, still open — not re-reported)

- A 401 or a stream closed with code **1008** mid-session still does not route
  to `/login`. The control plane closes with `StatusPolicyViolation` (1008) on
  sign-out (`go/internal/controlplane/terminals/stream.go:94-97`), and
  `session-terminal.tsx:245-249` treats every close identically (reconnect),
  ignoring `ev.code`. `page.tsx`/`system-status.tsx` route a 401 to `/login`
  only on the initial `getMe`, not on a later poll. Confirmed **still open**,
  matching `docs/context/log/2026-10-16.md`. Left to Gemini/Codex (`ui`).

### Questions (3.7)

- **Q-3.7-a:** reconnect backoff has no jitter (unlike the worker's
  `connection.Run`). A single browser tab is not a thundering herd, so this is
  likely fine; noting for completeness.
- **Q-3.7-b:** `next.config.ts` passes the browser's request headers to the
  control plane (Next rewrites forward them), including any client-set
  `X-Forwarded-Host`. The control plane only trusts it from a loopback peer and
  only when it passes `plainHost` and `originAllowed`
  (`go/internal/controlplane/api/join.go:106-122`), and nginx sets
  `X-Forwarded-Host $host` too (`infra/deploy/nginx/ro.conf:56`). No injection
  found; flagging as a cross-component trust boundary for Phase 5.

---

## Phase 3.8 — Hard-rule sweep (`AGENTS.md`)

- **Agent names in the data model.** Clean. Migrations
  `00001`–`00003` contain no agent name in a table, column, index, type or id.
  `terminal_sessions.agent_type` is a generic column whose *values* happen to
  be adapter names (`claude-code`, `codex`, `shell`), which the state model
  explicitly allows (`docs/architecture/state-model.md:51-56`). Ids use
  generic prefixes (`task lint:names` covers part; no `claude`/`codex`
  column/id found). `grep` over `go/internal` finds the names only in the
  agent-adapter package and tests.
- **Generated code hand-edited.** No evidence. `git log --stat` shows
  `go/gen`, `python/.../worker_pb2.py(i)` and `packages/ts/protocol/src/gen`
  changed only in the three proto commits, and each change corresponds to the
  proto diff. (Not regenerated — see below.)
- **New tables/entities without state-model approval.** Clean. Migrations
  create exactly `workers`, `worker_sessions`, `events` (`00001`),
  `terminal_sessions` (`00002`), and `accounts`, `login_sessions`,
  `join_codes`, `worker_credentials` + `workers.account_id` (`00003`). These
  are the entities in state-model's "Implemented and persisted"
  (`state-model.md:9-90`). No table from the unapproved "Proposed: supervised
  runs" section exists yet.
- **Race-unsafe Go.** No finding. `go build ./...` passes; `go test -race
  -count=1` passes for the packages in scope
  (`terminals`, `api`, all `worker/...`, `ratelimit`). Package-level maps are
  either immutable after init (`worker/agents/agents.go:25`) or guarded
  (`platform/ratelimit/ratelimit.go:16-24`, `terminals/hub.go:53-57` with
  `mu`, `terminals/bridge.go:53-61` with `mu` and a documented lock order
  "mu, then the hub's lock"). `hub.go` and `bridge.go` never take their sub
  locks before the outer lock.

---

## What was not verified / covered

- `task generate` and `buf breaking` could not be run: `buf` is not installed
  and installing it would be out of read-only scope. Proto additive-only and
  generated-code non-drift are argued from `git log -p`/`git log --stat`, not
  regenerated. What would prove it: `task generate && git diff --exit-code`
  and `task proto:breaking` against a fetched `main`.
- Phase 3.6 did not run the OpenAPI against a mock or `openapi-typescript`;
  the comparison is by reading both files.
- I did not exercise the CLI/worker against a live remote to reproduce
  F-3.5-01/F-3.5-02; both are reasoned from the exact code path.
- Phase 3.5 joined-worker behaviour over a real network, and Phase 3.7 in a
  real browser, were not run (production is live and must not be reconfigured).
