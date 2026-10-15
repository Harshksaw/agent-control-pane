# Accounts and Worker Joining — Design (D-009)

Status: **approved by the owner** (12 Oct 2026, D-015).
Task plan: `docs/superpowers/plans/2026-10-12-accounts-and-worker-joining.md`.
Entities: `docs/architecture/state-model.md`, section "Approved, not yet built".

## 1. Goal

Open the dashboard on your own domain, sign in, and see only your own workers
and terminal sessions. A worker gets in only after you join it with a one-time
code; nothing else can connect as a worker or open a terminal.

This is what has to be true before the system is public (D-009, D-014).

### In scope

- Email and password accounts. The first account is created by a one-time
  setup step.
- Browser login sessions held in an HttpOnly cookie.
- Ownership: account → worker → terminal session, checked on every REST read
  and on the terminal stream.
- One-time join codes and `ro-worker join`, which trades a code for a
  long-term worker secret.
- The worker presents its secret on every connection; unknown or revoked
  secrets are refused before the WebSocket opens.
- Web pages: setup, login, logout, and "Add a worker".
- `ro login` for the CLI.

### Out of scope (later)

- Open sign-up, invitations, teams, roles. Accounts beyond the first are
  created with an admin command.
- GitHub or Google sign-in (the shape is in §9), two-factor authentication,
  password reset by email (no mail delivery exists). A forgotten password is reset with the admin
  command.
- Hosting on the domain itself: TLS, the reverse proxy and systemd units are
  the deploy plan that follows this one (§9).

## 2. What exists today

| Piece | Today | After |
|---|---|---|
| `GET /api/v1/*` | Open to anyone who reaches it | Login required; results filtered to the caller's workers |
| Terminal stream | Origin check only (`RO_WEB_ORIGINS`) | Origin check **and** login **and** ownership |
| Worker connect (`/worker/v1/connect`) | Any client may register any `worker_id` (`TODO(auth)` in `gateway.go`) | Secret required in the upgrade request; refused with HTTP 401 otherwise |
| Worker identity | Self-asserted `worker_id` in `identity.json` | Same id, bound to an account and a secret at join time |
| `workers` table | No owner | `account_id`, set at join |

`/health` and `/ready` stay public: they reveal nothing and load balancers
need them.

## 3. Entities

Four new entities and one new column. Full text, for approval, is in
`state-model.md` § Approved, not yet built.

| Entity | Prefix | Table | Holds |
|---|---|---|---|
| Account | `acct_` | `accounts` | email (unique, case-insensitive), password hash, created / last login |
| LoginSession | `login_` | `login_sessions` | account, SHA-256 of the cookie token, created, last seen, expires, revoked |
| JoinCode | `join_` | `join_codes` | account, SHA-256 of the code, created, expires (15 min), used at, used by worker |
| WorkerCredential | `wcred_` | `worker_credentials` | worker, SHA-256 of the secret, created, last used, revoked. At most one live credential per worker |
| *(column)* | | `workers.account_id` | the owning account; null for workers that never joined |

Secrets are never stored, only their SHA-256. Cookie tokens and worker secrets
are 32 random bytes, so a fast hash is enough and lookups stay indexed.
Passwords are low-entropy, so they get a slow hash (§5.2).

A TerminalSession needs no owner column. It belongs to whoever owns its worker
(D-009).

## 4. Flows

### 4.1 First run: setup

```mermaid
sequenceDiagram
    autonumber
    participant CP as Control plane
    participant Log as Control-plane log
    participant B as Browser
    CP->>CP: start; accounts table is empty
    CP->>Log: "Setup token: 7Q4M-…  Open /setup"
    B->>CP: GET /api/v1/auth/setup
    CP-->>B: {"needed": true}
    B->>CP: POST /api/v1/auth/setup {setup_token, email, password}
    CP->>CP: check token, create account, start login session
    CP-->>B: Set-Cookie ro_session=…; 200 {account}
    Note over CP: setup_token is spent; /setup now answers needed=false
```

The setup token exists because the site is public. Without it, whoever reached
`/setup` first after deploy would own the system. The token is printed at
startup only while no account exists, lives in memory only, and changes on
every restart. `RO_SETUP_TOKEN` can set it instead, for scripted installs;
a configured token is not printed, since the operator already has it.
Setup re-checks that no account exists under a Postgres advisory lock that
every account creation takes, so it cannot race the admin command (which
runs in its own process) into making a second account.

### 4.2 Login and every request after

- `POST /api/v1/auth/login {email, password}`: on success the server creates
  a LoginSession and sets the cookie. On failure it answers 401 with one
  generic message, the same for an unknown email and a wrong password.
  Unknown emails still run a password hash, so timing doesn't reveal which
  emails exist.
- The cookie `ro_session` is `HttpOnly`, `SameSite=Lax` and `Path=/`, and
  `Secure` outside development. It lasts 30 days from login, with no sliding
  extension.
- Every protected request: read the cookie (or `Authorization: Bearer` for the
  CLI), hash it, look up a LoginSession that is live, unexpired and not
  revoked, and put the Account in the request context. `last_seen_at` is
  updated at most once a minute.
- `POST /api/v1/auth/logout` revokes the session and clears the cookie.
  `GET /api/v1/auth/me` returns the account, or 401.
- An open terminal stream re-checks its login session every 30 s. Once the
  session is revoked (logout, password reset) or expired, the server closes
  the socket with code 1008 and reason `signed out`; the tab's reconnect
  then gets a 401 and should go to `/login`. Shutdown closes with 1001.
- A login that races a password reset re-reads the account under a row lock
  before starting its session, and fails if the hash changed: the reset
  wins, and its new hash is not overwritten by a hash upgrade of the old
  password.

The cookie reaches the control plane because the dashboard proxies
`/api/v1/*` on the same origin (`next.config.ts`). The browser never talks to
the control plane directly, so no CORS and no third-party cookies are
involved.

### 4.3 Joining a worker

```mermaid
sequenceDiagram
    autonumber
    participant B as Browser (signed in)
    participant CP as Control plane
    participant W as ro-worker (new machine)
    B->>CP: POST /api/v1/join-codes
    CP-->>B: {"code": "K7QM-2XRA", "expires_at": …}
    Note over B: Shows: ro-worker join --server https://ro.example.com --code K7QM-2XRA
    W->>W: load or create identity.json (worker_id)
    W->>CP: POST /api/v1/workers/join {code, worker_id, display_name, os, arch}
    CP->>CP: code unused + unexpired? → mark used,<br/>upsert worker with account_id,<br/>revoke any old credential, issue a new one
    CP-->>W: {"worker_id", "secret": "rowk_…"} (shown once)
    W->>W: write credential.json (0600) with server URL + secret
    W->>CP: GET /worker/v1/connect  Authorization: Bearer rowk_…
    CP->>CP: hash → live credential → worker_id; else 401 before upgrade
    W->>CP: WorkerHello{worker_id}  (must equal the credential's)
    CP-->>W: WorkerWelcome
```

Rules:

- A code works once and expires after 15 minutes. It uses 8 Crockford base32
  characters (40 bits), shown as `XXXX-XXXX`. Exchange attempts are
  rate-limited per IP.
- Joining a `worker_id` that **another** account owns is refused. Joining one
  that the same account owns rotates its secret, which is how a worker is
  repaired after its credential file is lost. The old secret is revoked and
  a connection still using it is closed.
- The join command's `--server` is the browser's host: `X-Forwarded-Host`
  behind the dashboard, accepted only if it is a plain host[:port] that
  `RO_WEB_ORIGINS` allows (the command is pasted into a shell), else the
  request's `Host`.
- Join and login limits key an IPv6 client by its /64.
- A worker that existed before this change has no owner. Its first join claims
  it.
- `ro-worker` with no `credential.json` refuses to start and prints the join
  command to run. A 401 on connect means the secret was revoked: the worker
  logs `worker credential refused; run ro-worker join again` and exits with
  status 3 instead of retrying forever. A hello rejected as
  `REASON_UNAUTHORIZED` (the secret belongs to another worker) exits 3 too.
  A systemd unit can stop restarting on that code.
- `ro-worker join` refuses a plain `http://` server that is not on the same
  machine, since the code and the secret would cross the network in clear;
  `--allow-http` overrides it on a trusted network.

### 4.4 Ownership on reads and the stream

- `GET /api/v1/workers` lists only the caller's workers. `GET /workers/{id}`
  and `GET /workers/{id}/sessions` answer **404**, not 403, for another
  account's worker, so its existence isn't revealed.
- `GET /api/v1/sessions/{id}/stream` resolves session → worker → account
  before accepting the WebSocket. A foreign session is a 404 before the
  upgrade. This removes the `TODO(auth)` in `terminals/stream.go`.
- `GET /api/v1/system/status` counts only the caller's workers.

## 5. Security details

### 5.1 CSRF and origin

- `SameSite=Lax` keeps the cookie off cross-site POSTs.
- Every non-GET request under `/api/v1/` must carry an `Origin` matching
  `RO_WEB_ORIGINS` (already used for the stream). Requests with a Bearer
  token are exempt: a signed-in CLI sends no Origin, and a Bearer header
  can't be forged cross-site. `ro login` has no token yet, so it sends the
  server's own URL as `Origin`, which the check accepts.
- The CLI never follows redirects, since Go would resend its `Authorization`
  header to the same host on another scheme or port. Each request has its
  own 10 s timeout; none runs while the password prompt waits. `ro logout`
  forgets the token only once the server has revoked it (or answers 401),
  and refuses when the saved token belongs to another server.
- The worker join exchange (`POST /api/v1/workers/join`) is also exempt,
  since it comes from a worker, not a browser. It is protected by the
  single-use code and rate limits.

### 5.2 Passwords

- argon2id via `golang.org/x/crypto/argon2` (a new dependency, from the Go
  project). Parameters follow OWASP's 2024 minimum: memory 19 MiB,
  iterations 2, parallelism 1. They are stored in PHC string format, so
  they can be raised later without breaking old hashes; a hash is upgraded
  at the next successful login.
- At least 12 characters and no composition rules (NIST 800-63B). Passwords
  longer than 256 bytes are rejected before hashing.
- Login is rate-limited per IP and per email, in memory: 10 attempts per
  15 minutes, then 429. This is enough for one control plane; a shared
  limiter waits for more than one instance. An attempt counts before its
  password is hashed and is refunded if it succeeds, so a parallel burst
  cannot slip past the limit.
- At most four password hashes run at once (19 MiB each); further logins
  wait for a slot, or give up when their request does.
- A password over 256 bytes fails a login but still costs one full hash, so
  a long password does not tell a real account from an unknown email.
- `account.login_failed` is written in the background, so a failure costs
  the same for a real account as for an unknown email, and a failed write
  does not change the answer.
- The per-IP key is the rightmost non-loopback `X-Forwarded-For` hop when the
  peer is loopback. Next.js adds itself to that header only when it is
  absent, so it trusts whatever a direct client sends: Next must only be
  reachable through Caddy, which replaces the header (§10).

### 5.3 Tokens and secrets

- They come from `crypto/rand`, 32 bytes, encoded as base64url with a type
  prefix: `rols_` for login sessions, `rowk_` for worker keys. The prefix
  makes a leaked token recognisable in logs and secret scanners.
- They are compared by looking up their SHA-256 in an indexed column, and
  are never logged. The logging package gets a redaction test for both
  prefixes.

### 5.4 What stays as it is

- Terminal input bytes are still never stored (only counts). Output is never
  stored (D-013).
- The control plane stays the only component that talks to Postgres. The
  worker learns nothing about other workers.

## 6. API changes (OpenAPI, additive)

| Method and path | Auth | Purpose |
|---|---|---|
| `GET /api/v1/auth/setup` | none | `{needed}` |
| `POST /api/v1/auth/setup` | setup token | first account, then logged in |
| `POST /api/v1/auth/login` | none | start a session, set cookie |
| `POST /api/v1/auth/logout` | session | revoke, clear cookie |
| `GET /api/v1/auth/me` | session | `{id, email}` |
| `POST /api/v1/join-codes` | session | `{code, expires_at, command}` |
| `POST /api/v1/workers/join` | join code | `{worker_id, secret}` |
| `POST /api/v1/workers/{id}/revoke` | session, owner | revoke the worker's credential; it is disconnected |
| existing reads | session | now filtered by owner |

Protocol: `WorkerRejected.Reason` gains `REASON_UNAUTHORIZED = 3`, sent when
the hello's `worker_id` differs from the credential's. This is additive only;
`buf breaking` stays green.

## 7. Configuration

| Setting | Default | Meaning |
|---|---|---|
| `RO_SETUP_TOKEN` | random, printed | fixes the first-run setup token |
| `RO_COOKIE_SECURE` | `true` unless `RO_ENV=development` | `Secure` flag on the session cookie |
| `RO_SESSION_TTL` | `720h` | login session lifetime |
| `RO_WEB_ORIGINS` | as today | now also guards non-GET API requests |
| worker: `credential.json` in `RO_WORKER_STATE_DIR` | written by `ro-worker join` | server URL and secret, mode 0600 |

Admin command (on the control-plane host, talks to Postgres through the
control-plane binary): `control-plane account create --email …` and
`control-plane account reset-password --email …`. Each prompts for the
password.

## 8. Choices approved by the owner (D-015)

| # | Proposal | Alternative |
|---|---|---|
| A1 | **No open sign-up.** The first account comes from setup; more come from the admin command. | Open sign-up with email verification. That needs mail delivery and invites abuse on a public domain. |
| A2 | **Setup token printed in the log.** | First visitor becomes admin. Unsafe once public. |
| A3 | **Server-side sessions in Postgres** (opaque cookie, row per login). Logout and revoke take effect at once. | Signed JWT cookies: no table, but no real logout. |
| A4 | **The local worker joins with one copied command**, not automatically. This narrows D-009's "joins the local worker automatically": automatic joining would need the control plane to write the worker's state, or trust loopback connections, and both weaken the model. | Trust connections from 127.0.0.1 without a secret. |
| A5 | **A revoked worker exits** (status 3) instead of retrying. | Retry forever with backoff. That is quiet, and it fills logs. |

## 9. Later: GitHub and Google sign-in

Not built in this plan, but the design leaves room for it, and nothing above
has to be undone:

- **One more table, `account_identities`** (`provider`, `provider_user_id`,
  `account_id`, unique on the first two). An account may have a password, one
  or more linked providers, or both.
- **The same LoginSession.** Every way of signing in ends by creating a
  LoginSession and setting the same cookie, so ownership, the stream, the CLI
  token and the worker joining don't change.
- **The OAuth flow lives in the control plane:**
  `GET /api/v1/auth/{provider}/start` redirects to the provider with `state`
  and PKCE. `GET /api/v1/auth/{provider}/callback` checks `state`, exchanges
  the code, and reads the provider's user id and verified email.
- **Linking rules.** A provider identity signs in only to the account it is
  linked to. Linking happens from a signed-in session ("Connect GitHub"), never
  automatically by matching emails, so someone who controls a matching email
  at a provider can't take over an account. With A1, an unknown identity is
  refused, not signed up.
- **What a self-hoster needs:** an OAuth app registered with GitHub or Google
  and its client id and secret (`RO_GITHUB_CLIENT_ID`, and so on), and a
  public HTTPS callback URL. That is why email and password come first: they
  work with no third party, and the domain deploy (D-014) supplies the
  callback URL.
- **Prepared now:** `accounts.password_hash` is nullable, so an account that
  only ever uses GitHub needs no password.

## 10. After this plan

1. **Deploy on the owner's domain (D-014).** *Superseded by the proposed
   plan `docs/superpowers/plans/2026-10-14-deploy-on-domain.md`, which uses
   the VPS's existing nginx and routes `/api/` to the control plane.* Caddy terminates TLS and serves
   the domain. `/` and `/api/v1/*` go to the Next.js app. `/worker/v1/*` and
   `/api/v1/workers/join` go to the control plane, so remote workers can
   reach it. The control plane binds to `127.0.0.1`, and so does the Next.js
   app: Caddy must be the only way in, because Caddy replaces a client's
   `X-Forwarded-For` and Next does not (§5.2). Build the web app with
   the right `RO_CONTROL_PLANE_URL` (the rewrite is fixed at build). Set
   `RO_WEB_ORIGINS` to the domain. systemd units for all three, and Postgres
   backups.
2. Tailscale becomes optional. It is installed on the VPS, unused, and can be
   removed.
