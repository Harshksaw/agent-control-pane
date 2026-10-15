# Accounts and Worker Joining — Task Plan (D-009)

> **For agentic workers:** design is
> `docs/superpowers/specs/2026-10-12-accounts-and-worker-joining-design.md`.
> Read it first. Each task is one branch and one PR. Write the failing test
> first, then the code, then run the whole suite under `-race`, lint, and check
> generated code for drift. Tick the steps in the same PR (D-012).

**Approved** by the owner on 12 Oct 2026 (D-015): the entities in
`state-model.md` and the choices A1–A5 in the design (§8).

## Global constraints

- Secrets (cookie tokens, worker secrets, join codes, setup token) are stored
  only as SHA-256, never logged, and compared through an indexed hash lookup.
- Passwords use argon2id (PHC string). Nothing else uses a slow hash.
- A foreign worker or session is a **404**, never a 403.
- Protobuf and OpenAPI changes are additive. Run `task generate`, then
  `git diff --exit-code`.
- The control plane stays the only Postgres client. `ro-worker` and `ro` talk
  HTTP only.
- Every store method gets a case in the shared contract suite
  (`store/storetest`) and passes on memory and Postgres.

## Build order

```text
1 schema gate ─▶ 2 tables + store ─┬─▶ 4 accounts service ─▶ 5 HTTP auth ─▶ 6 ownership ─┐
3 auth crypto ─────────────────────┘                                                      ├─▶ 10 web pages ─▶ 12 end to end
                                     2 ─▶ 7 join codes ─▶ 8 gateway auth ─▶ 9 ro-worker join ─┘      11 ro login
```

Tasks 3 and 7–9 can run beside 4–6. Task 10 needs 5, 6 and 7. Task 12 needs
all of them.

| # | Task | Proven by |
|---|---|---|
| 1 | Schema gate | Owner approval, id prefixes |
| 2 | Tables and store | Contract suite on memory and Postgres |
| 3 | Auth crypto | Unit tests: hash, verify, upgrade, token format |
| 4 | Accounts service | Setup, login, logout, resolve, limits |
| 5 | HTTP auth layer | Every route needs a session; origin check |
| 6 | Ownership | Second account sees 404 everywhere |
| 7 | Join codes | Single use, expiry, rotate, foreign refused |
| 8 | Gateway auth | 401 before upgrade; hello mismatch rejected |
| 9 | `ro-worker join` | Credential file, header, exit on 401 |
| 10 | Web pages | Setup, login, logout, add worker |
| 11 | `ro login` | Token stored, `ro status` works |
| 12 | End to end | Real control plane and worker, two accounts |

---

## Task 1: Schema gate

**Files:** `docs/architecture/state-model.md`, `docs/architecture/naming.md`,
`go/internal/platform/ids/ids.go`, `ids_test.go`.

- [x] **Step 1:** Owner approves the four entities and `workers.account_id`
  in `state-model.md` § Approved, not yet built. Move them to "Implemented and persisted"
  only when Task 2 merges.
- [x] **Step 2:** Failing test: `ids.Known()` contains `acct`, `login`,
  `join`, `wcred`, and `ids.Valid` accepts a new id of each.
- [x] **Step 3:** Add the four prefixes to `ids.go` and `Known()`.
- [x] **Step 4:** Add the rows to `naming.md` § Current names (Go type,
  prefix, table, event types from Task 4 and Task 7).
- [x] **Step 5:** Record A1–A5 as D-015 in `DECISIONS.md` (on `main`, D-012).

## Task 2: Tables and store

**Files:** `go/internal/controlplane/store/postgres/migrations/00003_accounts.sql`,
`store/store.go`, `store/postgres/postgres.go`, `store/memory/memory.go`,
`store/storetest/storetest.go`.

**Interfaces (Tx unless noted):**
`CreateAccount(a Account) error` (unique email, case-insensitive →
`ErrConflict`), `GetAccountByEmail` / `GetAccount` (Store),
`CountAccounts` (Store), `SetPasswordHash`, `TouchLogin`;
`InsertLoginSession`, `GetLiveLoginSessionByHash(hash, now)` (Store),
`TouchLoginSession`, `RevokeLoginSession`;
`InsertJoinCode`, `UseJoinCode(hash, now, workerID) (JoinCode, error)`
(locks; `ErrNotFound` for unknown, used or expired);
`ClaimWorker(workerID, accountID) error` (sets owner if null or same; else
`ErrForbidden`); `RevokeWorkerCredentials(workerID, at)`,
`InsertWorkerCredential`, `GetLiveWorkerCredentialByHash(hash)` (Store),
`TouchWorkerCredential`.
`ListWorkers` and `GetWorker` gain an `accountID` filter (empty = all, used
only by internal callers such as expiry).

- [x] **Step 1:** Contract tests first, in `storetest`: email uniqueness
  ignoring case; one live credential per worker; a used or expired code is
  `ErrNotFound`; two concurrent `UseJoinCode` calls on one code, exactly one
  wins; `ClaimWorker` refuses another account's worker; `ListWorkers` filters
  by account.
- [x] **Step 2:** Run both stores and confirm the failures.
- [x] **Step 3:** Migration `00003`: `accounts` (unique index on
  `lower(email)`; `password_hash` nullable, for later provider sign-in), `login_sessions` (unique `token_hash`), `join_codes`
  (unique `code_hash`), `worker_credentials` (unique `secret_hash`; partial
  unique `(worker_id) WHERE revoked_at IS NULL`), and `workers.account_id`
  (nullable, FK). `CHECK` constraints on every id prefix
  (`TestMigrationIDPrefixesAreKnown`).
- [x] **Step 4:** Implement Postgres, then memory.
- [x] **Step 5:** Both suites pass with `RO_TEST_DATABASE_URL` set.

## Task 3: Auth crypto

**Files:** `go/internal/controlplane/auth/password.go`, `token.go`, tests;
`go.mod` (`golang.org/x/crypto`).

**Interfaces:** `HashPassword(pw string) (string, error)`,
`VerifyPassword(pw, phc string) (ok, needsRehash bool, err error)`,
`DummyVerify()` (constant work for unknown emails),
`NewToken(prefix string) (token string, hash []byte)`,
`HashToken(token string) []byte`, `NewJoinCode() (code string, hash []byte)`,
`NormalizeJoinCode(s string) (string, error)` (case, dashes, Crockford
look-alikes `O→0`, `I/L→1`).

- [x] **Step 1:** Failing tests: round trip; a wrong password fails; a hash
  with lower parameters reports `needsRehash`; passwords under 12 characters
  or over 256 bytes are refused; tokens carry the prefix and 32 bytes of
  entropy; codes are `XXXX-XXXX` and normalize back.
- [x] **Step 2:** Implement.
- [x] **Step 3:** Logging redaction test: a log line containing `rols_…` or
  `rowk_…` is masked by the logging package's handler.

## Task 4: Accounts service

**Files:** `go/internal/controlplane/accounts/service.go`, `limiter.go`,
tests; `events/events.go`.

**Interfaces:** `New(store, clock, cfg, log)`, `SetupNeeded(ctx) bool`,
`SetupToken() string` (empty once an account exists),
`Setup(ctx, token, email, pw) (Account, Session, error)`,
`Login(ctx, email, pw, ip) (Account, Session, error)`,
`Logout(ctx, token)`, `Resolve(ctx, token) (Account, error)`,
`CreateAccount` and `ResetPassword` for the admin command.
Events: `account.created`, `account.login_succeeded`,
`account.login_failed` (payload: reason only, never the password),
`login_session.revoked`; subject kind `account`.

- [x] **Step 1:** Failing tests with the memory store and a fake clock:
  setup works once and only with the token; login of an unknown email and of
  a wrong password give the same error and both call the hasher; an expired
  or revoked session does not resolve; `Resolve` touches `last_seen_at` at
  most once a minute; the eleventh attempt in 15 minutes is
  `ErrRateLimited`; a weak-parameter hash is rehashed on login.
- [x] **Step 2:** Implement. The setup token is generated in `New` when
  `CountAccounts` is 0, or taken from `RO_SETUP_TOKEN`.
- [x] **Step 3:** `app.go` logs `setup required; setup token: …` at startup
  while no account exists.

## Task 5: HTTP auth layer

**Files:** `go/internal/controlplane/api/auth.go`, `middleware.go`, tests;
`api.go`; `protocol/openapi/public/v1/openapi.yaml`;
`packages/ts/api-client/src/index.ts`.

- [x] **Step 1:** Failing tests: each existing `/api/v1/*` route without a
  session is 401 with a problem body; `/health` and `/ready` stay 200; a
  POST without a matching Origin is 403 and with a Bearer token is allowed;
  login sets a cookie with `HttpOnly`, `SameSite=Lax`, and `Secure` when
  configured; logout clears it and the old cookie stops working.
- [x] **Step 2:** `RequireSession` middleware (cookie or Bearer → account in
  context), `CheckOrigin` for unsafe methods, and the routes in design §6 for
  `/auth/*`.
- [x] **Step 3:** OpenAPI: new paths, a `cookieAuth` and a `bearerAuth`
  security scheme, and 401 on every protected path. `task generate`; add
  `getMe`, `login`, `logout`, `getSetup`, `setup` to the TS client.
- [x] **Step 4:** The stream endpoint requires a session before
  `websocket.Accept`.

## Task 6: Ownership

**Files:** `api/api.go`, `terminals/routes.go`, `terminals/stream.go`,
`workers/service.go`, tests.

- [x] **Step 1:** Failing tests with two accounts: B's worker list is empty;
  `GET /workers/{A's}` and `/workers/{A's}/sessions` are 404 for B; B
  opening A's stream gets 404 before the upgrade; `system/status` counts
  only the caller's workers.
- [x] **Step 2:** Pass the account into the reads; delete the `TODO(auth)` in
  `stream.go`.

## Task 7: Join codes

**Files:** `go/internal/controlplane/workers/join.go`, tests; `api` routes.

- [x] **Step 1:** Failing tests: `POST /join-codes` returns a code that works
  once; a second exchange is 404; after 15 minutes it is 404; joining a
  worker another account owns is 403 and leaves the code unused; re-joining
  your own worker revokes the old secret and returns a new one; the
  exchange is rate-limited per IP; `POST /workers/{id}/revoke` revokes it
  and closes the live connection.
- [x] **Step 2:** Implement `CreateJoinCode` and `Join` in one transaction
  (use code, claim worker, revoke old credential, insert new one, append
  `worker.joined`).
- [x] **Step 3:** The response to `POST /join-codes` includes the exact
  command, built from the request's host:
  `ro-worker join --server https://<host> --code XXXX-XXXX`.

## Task 8: Gateway authentication

**Files:** `workers/gateway/gateway.go`, tests; `worker.proto`
(`REASON_UNAUTHORIZED = 3`), regenerated bindings.

- [x] **Step 1:** Failing tests: no `Authorization` header is 401 and no
  upgrade; an unknown or revoked secret is 401; a valid secret plus a hello
  with a different `worker_id` gets `WorkerRejected{REASON_UNAUTHORIZED}`
  then close `4401`; a valid pair registers as before; revoking a credential
  disconnects its live connection.
- [x] **Step 2:** Check the secret before `websocket.Accept`; carry the
  credential's worker id into `serve` and compare it with the hello.
  `last_used_at` is updated once per connection.
- [x] **Step 3:** Proto change, `task generate`, `buf breaking` against
  `main`, and a new golden fixture for the rejection.

## Task 9: `ro-worker join`

**Files:** `go/cmd/ro-worker/main.go`, `go/internal/worker/identity/credential.go`,
`worker/connection/connection.go`, `worker/daemon/daemon.go`, tests.

- [x] **Step 1:** Failing tests: `join` against an `httptest` server writes
  `credential.json` with mode 0600 and the server URL; a second `join`
  replaces it; `run` with no credential exits with the join hint; the dialer
  sends `Authorization: Bearer`; a 401 makes `run` return
  `ErrCredentialRefused`, which `main` turns into exit status 3.
- [x] **Step 2:** Implement. `credential.json` holds `server_url` and
  `secret`. `RO_CONTROL_PLANE_URL` still overrides the URL.
- [x] **Step 3:** Fold in the state-directory lock from STATUS (an exclusive
  `flock` on `RO_WORKER_STATE_DIR/lock`), since `join` and `run` both write
  there. A second `ro-worker` refuses to start.

## Task 10: Web pages

**Files:** `apps/web/app/login/page.tsx`, `app/setup/page.tsx`,
`app/page.tsx`, `app/add-worker.tsx`, `lib/auth.ts`, tests.

- [ ] **Step 1:** Failing tests for `lib/auth.ts`: a 401 from any call means
  "signed out"; the setup check picks `/setup` vs `/login`.
- [ ] **Step 2:** `/setup`: setup token, email, password twice. `/login`:
  email and password. The home page redirects to one of them on 401 and
  shows the account email and a "Sign out" button.
- [ ] **Step 3:** "Add a worker": creates a code and shows the command with a
  copy button and the 15-minute countdown. The empty terminal state links to
  it.
- [ ] **Step 4:** Check in a real browser, by hand or in headless Chromium
  as Phase 1 Task 11 was (log 2026-10-12): setup, sign out, sign in, add
  worker, terminal.

## Task 11: `ro login`

**Files:** `go/cmd/ro/main.go`, `go/cmd/ro/auth.go`, tests.

- [x] **Step 1:** Failing tests: `ro login` prompts for email and password,
  stores the session token in `<user config>/remote-orchestrator/cli.json`
  (0600); `ro status` sends it as Bearer; on 401 it says
  `run ro login`; `ro logout` revokes and deletes it.
- [x] **Step 2:** Implement. The token is a normal LoginSession (30 days).

## Task 12: End to end

**Files:** `go/internal/e2e/auth_test.go`, with the shared harness in
`go/internal/e2e/harness_test.go` (the control plane is `app.NewStack` on
the memory store).

- [x] **Step 1:** One test with a real control plane (memory store) and a
  real worker connection (fake pty backend): setup → login → create join code
  → `join` → worker connects → the owner lists and streams the session → a
  second account gets 404 → revoke → the worker is disconnected and exits
  with status 3.
- [x] **Step 2:** Run it 5 times under `-race`.

## Manual verification (on the VPS, before deploy)

1. Fresh database: the control-plane log prints a setup token. `/` redirects
   to `/setup`.
2. Setup with a wrong token fails. With the right one, you land signed in.
3. Restart the control plane: no setup token is printed, and `/setup` says
   setup is done.
4. Add a worker: run the shown command on the VPS, start `ro-worker`, and the
   terminal appears.
5. Sign out: `/` goes to `/login`, and the old cookie, replayed with `curl`,
   gets 401.
6. With `curl` and no cookie: every `/api/v1/*` route is 401, and the stream
   upgrade is refused.
7. Create a second account with the admin command and sign in as it: no
   workers, and the first account's session URL is 404.
8. Revoke the worker in the dashboard: `ro-worker` exits with status 3 and a
   message naming `ro-worker join`.
