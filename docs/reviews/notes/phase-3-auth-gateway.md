# Review notes — Phase 3.1/3.2 (Auth & accounts, Worker gateway & connection)

Reviewer: DeepSeek V4.1 subagent. Read-only. Branch `main` @ `bc54f91`.
Playbook: `docs/reviews/2026-10-16-deepseek-review-playbook.md`.
Scope: Phase 3.1 (auth and accounts) and Phase 3.2 (worker gateway and
connection), plus the corresponding hard-rule checks.

Format follows Phase 8. Severity: Critical / High / Medium / Low.
Confidence: **Verified** (reproduced via a command/test/run) or **Reasoned**
(from code; the note says what would prove it).
Nothing below is an Appendix A known item unless explicitly labelled.

Read-only commands used: `git branch/log`, `grep`, `sed`, reading files,
`cd go && go test -race -count=1` on every package in scope (all `ok`), and a
scratch overlay test under `/tmp/opencode` (never in the repo).

Files read (with their tests): `controlplane/accounts/service.go`,
`controlplane/auth/{password,token}.go`, `controlplane/api/{api,middleware,auth,join}.go`,
`controlplane/workers/{join,service}.go`,
`controlplane/workers/gateway/{gateway,registry}.go`,
`platform/ratelimit/ratelimit.go`, `platform/logging/logging.go`,
`worker/connection/connection.go`, `worker/daemon/daemon.go`,
`worker/identity/identity.go`, `transport/workerws/workerws.go`;
supporting: `controlplane/store/*/auth.go`, `terminals/{service,bridge,hub}.go`,
`app/app.go`, `cmd/control-plane/main.go`, `infra/deploy/nginx/ro.conf`,
`DECISIONS.md` D-015, the accounts spec §7 and plan.

---

## Findings

### F-3.2-01 · Medium · Verified · accounts
**Where:** `go/cmd/control-plane/main.go:44-52` (command dispatch),
`go/internal/controlplane/accounts/service.go:180` (`CreateAccount`),
`go/internal/controlplane/accounts/service.go:453` (`ResetPassword`).
**What:** The admin command promised by D-015 A1 and design §7 does not
exist. The service methods for it are implemented and tested, but nothing
wires them to a CLI subcommand, so there is no way to create a second account
or reset a password.
**How it fails:** An operator with a live deployment (D-014: the site is
public on the owner's domain) who forgets the single account password, or who
wants a second account, has no supported path. `POST /api/v1/auth/setup`
returns 409 `ErrSetupDone` once the first account exists, and there is no
`GET`/`POST` route and no CLI verb for either operation. The only recovery is
manual SQL against the control-plane database.
**Evidence:**
- Design §7 (`docs/superpowers/specs/2026-10-12-accounts-and-worker-joining-design.md:278-281`):
  "`control-plane account create --email …` and
  `control-plane account reset-password --email …`."
- `grep -rn "account create\|reset-password\|ResetPassword\|CreateAccount" go/cmd`
  → no matches. `main.go` accepts only `serve`, `migrate up|status`, `version`.
- `CreateAccount`/`ResetPassword` are referenced only from tests:
  `internal/e2e/auth_test.go:47`, `internal/controlplane/api/api_test.go:133`,
  `internal/controlplane/accounts/service_test.go:303-330,431,467`.
- The accounts plan (`docs/superpowers/plans/2026-10-12-accounts-and-worker-joining.md`)
  lists no task that wires the command, yet Task 12 is ticked `[x]` while its
  manual step 7 ("Create a second account with the admin command") depends on
  it, and the e2e test calls `Accounts.CreateAccount` directly
  (`internal/e2e/auth_test.go:47`) rather than through any CLI, so the gap is
  not exercised by CI.
**Fix direction:** Add `control-plane account create --email …` and
`control-plane account reset-password --email …` (prompting for the password,
as §7 says) that open the same store and call the existing service methods;
tick or re-scope plan Task 12 step 7. Owner: Claude Code.
**Note on severity:** no data loss or bypass, hence Medium; if the owner
treats lock-out recovery or a second account as required before the public
launch, this is High.

### F-3.1-02 · Low · Verified · auth
**Where:** `go/internal/controlplane/auth/password.go:132,135`.
**What:** `parsePHC` does not reject trailing bytes after the syntax it
matches. `fmt.Sscanf(parts[2], "v=%d", &v)` accepts `v=19junk`, and
`fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", …)` accepts `m=19456,t=2,p=1extra`,
both with `err == nil`. A stored hash with a valid prefix but trailing junk is
treated as well-formed.
**How it fails:** The check is fail-closed: `VerifyPassword` re-derives with
the (mis)parsed parameters and the constant-time compare fails, so the account
can never sign in — but the caller sees `ok=false, err=nil`, i.e. "wrong
password", never "malformed hash". A corrupted or hand-edited
`accounts.password_hash` therefore presents as a permanent wrong password
instead of an error, which hides the cause.
**Evidence:** scratch overlay test (`go test -overlay=/tmp/opencode/overlay.json
-run TestScratchMalformedPHC ./internal/controlplane/auth/`) on three stored
hashes returned `ok=false needsRehash=false err=<nil>` for all three, including
`$argon2id$v=19$m=19456,t=2,p=1extra$…` and `$argon2id$v=19junk$…`.
The existing malformed-hash test does not cover trailing junk.
**Fix direction:** after each `fmt.Sscanf`, require the parsed field to be
fully consumed (e.g. parse with a split on `=`/`,` and `strconv`, or check the
remaining input), and/or add a table case for trailing junk. Owner: Claude
Code.

### F-3.1-03 · Low · Reasoned · auth
**Where:** `go/internal/controlplane/api/auth.go:54-73` (`setup`),
`go/internal/controlplane/accounts/service.go:151-177` (`Setup`).
**What:** `/api/v1/auth/setup` has no rate limit or attempt counter. Login is
limited per IP and per email and the worker join exchange is limited per IP,
but brute-forcing the setup token is unbounded for as long as no account
exists.
**How it fails:** Only with a weak operator-chosen secret: if the deploy sets
`RO_SETUP_TOKEN` to a guessable value while setup is still open (the window
between first start and first setup), a remote client can POST guesses as
fast as the network allows and claim the admin account. The default token is
128-bit (`newSetupToken`, `service.go:128-132`, 16 `crypto/rand` bytes), so
the default is not brute-forceable and this is defence-in-depth, not a live
hole.
**Evidence (code path):** `Setup` does a constant-time compare
(`service.go:157`) but consults no limiter; the login limiter
(`fails.Reserve`, `service.go:262`) is only reached from `Login`. `joinWorker`
uses `workers.ErrJoinRateLimited` (`api/join.go:68`). `RO_SETUP_TOKEN` is read
at `app/app.go:47`/`accounts/service.go:120`.
**Fix direction:** key the existing `platform/ratelimit` limiter on
`clientIP(r)` for `POST /api/v1/auth/setup` too, or document that
`RO_SETUP_TOKEN` must be high-entropy. Owner: Claude Code.

### F-3.1-04 · Low · Reasoned · docs
**Where:** `go/internal/controlplane/api/middleware.go:159-170` (the
`clientIP` doc comment).
**What:** The comment says the deploy "puts Caddy in front" and explains XFF
handling in terms of Next.js. The actual deploy uses nginx, which replaces the
header with `proxy_set_header X-Forwarded-For $remote_addr;`.
**How it fails:** No runtime effect today — nginx replaces XFF, so the
rightmost-non-loopback rule in `clientIP` (`middleware.go:171-187`) picks the
true client and the per-IP login limit is not forgeable through the shipped
path. The risk is future: someone rereading the comment may deploy Caddy (or
leave Next.js directly reachable) on the assumption it is already handled. It
is clarity only, hence Low.
**Evidence:** `infra/deploy/nginx/ro.conf:54-56` sets `X-Forwarded-For`
`$remote_addr`; there is no Caddy config in `infra/`.
**Fix direction:** correct the comment to name nginx and
`infra/deploy/nginx/ro.conf`. Owner: Claude Code.

### F-3.2-02 · Low · Reasoned · test-gap
**Where:** `go/internal/transport/workerws/workerws.go:33`
(`MaxFrameBytes = 64 << 10`), enforced at
`go/internal/controlplane/workers/gateway/gateway.go:113` and
`go/internal/transport/workerws/workerws.go:74-82`.
**What:** No test sends a frame larger than `MaxFrameBytes` and asserts the
connection is closed. The limit is real (coder/websocket closes with
`StatusMessageTooBig` when a read exceeds `SetReadLimit`), but nothing pins
the behaviour.
**How it fails:** Not a defect by itself; a future change that dropped
`SetReadLimit` (or raised it without a bound) would silently let one worker
frame allocate unbounded memory, and CI would not catch it. The playbook
treats a missing test on a dangerous path as a finding.
**Evidence:** `grep` for `MaxFrameBytes|StatusMessageTooBig` in `*_test.go`
finds only `conn.SetReadLimit(workerws.MaxFrameBytes)` on the *test client*
(gateway_test.go:180, connection_test.go:43, daemon_test.go:152,
stream_test.go:103); no server-side oversize test. `Write` is bounded by
`writeTimeout` (`workerws.go:79`), so the slow-reader cost is bounded.
**Fix direction:** add a gateway test that writes a >64 KiB binary frame and
asserts the read loop ends with the expected close. Owner: Claude Code.

---

## Answers to the Phase 3.1 questions

- **Passwords (argon2id params, salt, constant time, rehash).** argon2id,
  19 MiB / t=2 / p=1 (`current` in `password.go:43-62`), 16-byte salt, 32-byte
  key. Compare is `subtle.ConstantTimeCompare` (`password.go:109`). Login
  rehashes when the stored params are weaker or the salt/key length differs
  (`password.go:112-113`, consumed at `accounts/service.go:334`). Stored
  params are capped (`maxMemory` 256 MiB, `maxTime` 16, `maxThreads` 16) and
  floored (`minSalt` 8, `minKey` 16), so a hostile hash cannot force an
  unbounded KDF. **Can a malformed stored hash crash or pass?** No: a
  scratch probe with malformed PHC strings produced `err != nil` and no panic;
  the trailing-junk case passes parsing but still fails the compare
  (F-3.1-02). An oversized password is hashed over a truncated input so it
  costs the same as any other (test `password_test.go:64-86`).
- **Tokens (`rols_`, `rowk_`).** 32 bytes from `crypto/rand`, base64url, with
  the `rols_`/`rowk_` prefix (`auth/token.go`; consumed `accounts/service.go:238`
  and the join path). Stored as SHA-256 only (`store/*/auth.go` look up by
  hash). The lookup queries gate on expiry and revocation, so every resolve
  enforces both. A bare prefix is rejected (prefix check before use).
- **Setup double-run / race.** `Setup` holds `setupMu` and, inside the
  transaction, `LockAccounts` (a Postgres `pg_advisory_xact_lock`, memory
  store equivalent) before checking `setup && n > 0` (`service.go:188-233`),
  so two concurrent first accounts cannot both commit; the loser gets
  `ErrSetupDone`. Token is single-use: cleared on success and on the
  admin-won race (`service.go:164,169,174`). **Note:** the admin command that
  can win that race is the missing one (F-3.2-01).
- **Session check on every route.** Enumerated from `api/api.go:80-116`.
  Behind `requireSession`/`requireLiveSession`: `GET /api/v1/auth/me`,
  `GET /api/v1/system/status`, `GET /api/v1/workers`,
  `GET /api/v1/workers/{id}`, `POST /api/v1/join-codes`,
  `POST /api/v1/workers/{id}/revoke`, `GET /api/v1/workers/{id}/sessions`,
  `GET /api/v1/sessions/{id}/stream` (re-checked every 30 s while open), the
  reserved `projects|objectives|executions|approvals`, and the `/api/`
  catch-all (401, so unknown routes do not leak). Deliberately open:
  `GET /health`, `GET /ready`, `GET|POST /api/v1/auth/setup`,
  `POST /api/v1/auth/login`, `POST /api/v1/auth/logout`,
  `POST /api/v1/workers/join` (credentialed by a single-use code, not a
  session). `/worker/v1/connect` requires a live `rowk_` credential
  (`gateway.go:95-103`). No gap found.
- **Origin check on the browser WebSocket.** The stream route is inside the
  `checkOrigin`-wrapped mux; the WebSocket library's `OriginPatterns` does the
  host compare via the same `originAllowed` logic. Missing `Origin` is
  allowed (non-browser clients such as `ro-worker` and the CLI), `null` is
  rejected (parses to empty host), and a different port of the same host is
  rejected because the compare is on `host:port` (`middleware.go:143-156`).
  `Authorization: Bearer …` is exempt from the origin check; a page cannot add
  it without a granted CORS preflight, and the cookie is `SameSite=Lax`
  (`api/auth.go:118-123`). Cross-site POSTs to login/setup/logout are
  therefore blocked both by the origin check and by SameSite.
- **Rate limits and XFF trust.** Login: per IP *and* per email, 10 failures /
  15 min sliding window, counted before the check and refunded on success
  (`accounts/service.go:259-281`). Join: per IP
  (`workers.ErrJoinRateLimited`). IP keys use the `/64` for IPv6
  (`ratelimit.go:87-95`). The limiter is in memory
  (`ratelimit.go:12-14`), which is correct for the single-instance deploy.
  **XFF:** `clientIP` (`middleware.go:171-187`) trusts the header only when
  the peer is loopback (the local proxy) and takes the rightmost non-loopback
  hop. If the control plane is reached directly by a non-loopback peer, that
  peer's own address is used, so it cannot forge. Through the shipped nginx
  path the header is replaced with `$remote_addr`, so it is not forgeable.
  A local single-purpose process could forge it, but it is already local.
- **Join codes.** Single-use and expiring (design Task 7; `workers/join.go`),
  rate-limited per IP, and a revoked credential's secret is refused on
  reconnect (`api/join.go`, `gateway_test.go:595-711`). Brute force of the
  code is bounded by the per-IP limiter and the code's entropy (this overlaps
  Phase 3.5; not re-derived here).
- **Logging redaction.** `platform/logging/logging.go` redacts by a
  `secretToken` regex and also walks `slog.Any` values (`redactAny`) through
  strings, errors, headers, URLs, structs, slices, `[]byte`, `TextMarshaler`
  and panicking marshalers. I found no path where a `rols_`/`rowk_` value
  escapes; the regex is applied to the fully formatted line. The setup token
  is intentionally logged at startup while no account exists and has no `ro…_`
  prefix (matches Appendix A).

## Answers to the Phase 3.2 questions

- **Second connection, same identity.** Newest wins. `reg.Admit` retires the
  old `Outbound`; the old connection is closed with `CloseSessionEnded`
  "superseded…" and can neither route nor receive
  (`registry.go`; tests `TestSupersededConnectionDoesNotReportWorkerGone`,
  `TestReplacedConnectionCannotForwardOrReceive`). The old session is ended
  by the replacement's `Open`, so no orphan session is left.
- **Revoke paths.** A live connection is closed by `out.revoke()` in the
  retirement goroutine (`gateway.go:238-240`); a revoke that lands after the
  credential check but before `Open` is caught by the re-check at
  `gateway.go:166-174`; a revoke that lands after `Open` is caught by
  `gateway.go:250-256`; a revoke while streaming is the retirement goroutine
  path again, and `CloseSessionEnded` ends the stream. Covered by
  `TestRevokedWorkerIsDisconnectedAndRefused` and `TestRevokeBeforeHelloIsRejected`.
- **Size limits, deadlines, slow/silent worker cost.** Read limit 64 KiB
  (`MaxFrameBytes`); hello watchdog 10 s (`helloTimeout`); session watchdog =
  `SessionTimeout` (`loop`, `gateway.go:276-301`), reset by every heartbeat or
  worker frame; `Write` has a `writeTimeout` context. Outbound queues are
  bounded (`outboundCapacity`, 256) with a non-blocking enqueue; a full queue
  closes the connection (`queueFull`). Shutdown closes websockets with
  `StatusGoingAway` and `Drain` waits for them. So a silent or slow worker
  costs one read goroutine plus one writer goroutine for at most the timeout,
  with bounded buffers.
- **Reconnect backoff.** Full jitter in `[1, backoff]`, doubling, capped at
  30 s, reset once a session is established (`worker/connection/connection.go`);
  no unbounded or zero-delay spin. A revoked worker exits with status 3
  instead of reconnecting (A5).
- **Unknown / out-of-order messages.** Unknown oneof bodies are logged at
  debug and ignored; a second `Hello` is a protocol violation
  (`gateway.go:330-332`, `TestSecondHelloIsAProtocolViolation`); a heartbeat
  for the wrong session is refused; malformed frames close with
  `CloseProtocolViolation`. No panic found on any of these paths.

---

## Questions for the owner

1. **Missing admin command (F-3.2-01):** is it deliberately deferred, or an
   oversight? The service methods, their tests and the spec §7 wording all
   assume it exists, and plan Task 12 is ticked despite depending on it. If it
   is deferred, the site has no supported password-recovery path once the
   first account exists — worth a STATUS note either way.
2. **`ownedBy("")` defence-in-depth.** The store's `ownedBy(n)` returns *all*
   workers when the account id is empty; every service call site
   (`workers.List/Get`, `terminals.checkOwner`) is guarded so an empty id
   cannot be produced by a live route, and I could not reach it. Should the
   store itself treat an empty account id as "no rows" so a future caller
   cannot widen scope by accident? No finding — a design question.
3. **Setup-token hygiene (F-3.1-03).** Is `RO_SETUP_TOKEN` ever set in the
   deploy, and to what? If it is set to a human-chosen value, the missing rate
   limit on setup becomes more than defence-in-depth.

---

## What was not covered

- Phase 3.3 (terminal path / byte passthrough), 3.4–3.8, and Phase 5 host
  security: out of this task's scope; another reviewer covered 3.5–3.8.
- I did not run `task generate` (buf is not installed here); generated-code
  drift was not re-checked.
- I did not run the Phase 1 manual hand test or any live `ro-*` service
  (read-only mandate).
- Store contract tests under `store/storetest` were not re-run with a live
  Postgres; the Go tests above use the in-memory and fake stores.
- The `skip`-marked or build-tagged tests, if any, were not enumerated.
