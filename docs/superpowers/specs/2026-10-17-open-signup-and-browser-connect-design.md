# Open Sign-up and Connecting a Worker from the Browser — Design (D-029)

Status: **direction decided by the owner** (17 Oct 2026, D-029). The
choices in §7 are recommended defaults.
Builds on: `2026-10-12-accounts-and-worker-joining-design.md` (D-009, D-015).

## 1. Goal

The hosted service at `cockpit.harshsaw.ca` works like Claude Code or Codex
for a new user:

1. Sign up on the website with an email and password. No setup token, no
   invitation.
2. The empty dashboard says no machine is connected yet and shows one
   command.
3. Run that command on any machine. It installs the worker and prints a link
   (and opens it, if the machine has a browser). Approve in the browser, and
   the machine appears as a worker.

The join code from "Add worker" keeps working as the second option, for
scripts and machines without a browser nearby.

Self-hosting is not a goal for now (owner, 17 Oct). It keeps working as it
is, with sign-up closed and the setup token, but nothing new is built for it.

## 2. What changes

| Piece | Today | After |
|---|---|---|
| New account | Setup token for the first one, then the admin command | `POST /api/v1/auth/signup` when `RO_SIGNUP=open` |
| `GET /api/v1/auth/setup` | `{needed}` | `{needed, signup}`; `needed` is false while sign-up is open |
| Worker joins | Only with a code from Add worker | Also by approving a connect request in the browser |
| `ro-worker join` | `--code` required | Without `--code`, runs the browser flow |
| `install.sh` with no `--code` | Installs the binaries only | Full install; joins through the browser flow (`--no-join` for binaries only) |
| Empty dashboard | Workers list is empty | Shows the install command (UI task) |

No new table, and no new column (§5).

## 3. Sign-up

```
POST /api/v1/auth/signup  {email, password}
  200 {id, email} + session cookie   account created and signed in
  400  bad email, password too short or too long
  403  sign-up is closed (RO_SIGNUP is not "open")
  409  the email already has an account
  429  this IP made 5 accounts, or 30 attempts, in the last hour
```

- It needs the Origin check like every other API POST.
- It reuses the setup path's account creation: one transaction creates the
  account, starts a login session, and records `account.created` with
  `via: "signup"` and `account.login_succeeded`.
- Limits per IP (IPv6 by /64) per hour: 5 new accounts, counted on success,
  and 30 attempts, counted always. Each attempt hashes a password in one of
  the hash slots that logins share, even when its email turns out to be
  taken, so failures are not free (CodeRabbit on #53).
- 409 tells a caller that an email has an account. Login does not. That is
  accepted: a sign-up form that hides it has to send mail to explain, and
  there is no mail delivery (§8).
- While sign-up is open, setup is not needed and the setup token is not
  logged: the first person to sign up is an ordinary account, not an admin.
  There are no admin rights in the product, so nothing is lost.

## 4. Connecting a worker from the browser

This is the OAuth 2.0 device authorization grant (RFC 8628) in shape, as
`gh auth login` and the coding-agent CLIs use. Approval issues an ordinary
join code, and the control plane spends it itself, through the same `Join`,
for the worker that started the request. So the credential path of §4.3 of
the accounts design is not touched, and the code never leaves the server
(CodeRabbit on #54: a code handed to the worker could have been spent on
another worker id the approver owns, rotating that worker's key).

```mermaid
sequenceDiagram
    autonumber
    participant W as ro-worker join (new machine)
    participant CP as Control plane
    participant B as Browser
    W->>CP: POST /api/v1/workers/connect {worker_id, display_name, os, architecture}
    CP-->>W: {user_code "K7QM-2XRA", poll_token, interval 3, expires_at}
    W->>W: print <server>/connect?code=K7QM-2XRA; open the browser if there is a display
    loop every interval seconds
        W->>CP: POST /api/v1/workers/connect/poll {poll_token}
        CP-->>W: {status: "pending"}
    end
    B->>CP: opens /connect?code=K7QM-2XRA, signs in or signs up
    B->>CP: GET /api/v1/connect-requests/K7QM-2XRA
    CP-->>B: {display_name, os, architecture, ip, created_at, expires_at}
    B->>CP: POST /api/v1/connect-requests/K7QM-2XRA/approve
    CP->>CP: create a join code for the account; keep it with the request
    W->>CP: POST /api/v1/workers/connect/poll {poll_token}
    CP->>CP: Join(code, the request's worker_id, …)
    CP-->>W: {status: "approved", worker_id, secret}
```

### Routes

| Route | Auth | Result |
|---|---|---|
| `POST /api/v1/workers/connect` | none, per-IP limit | 201 `{user_code, poll_token, interval, expires_at}`; 429 over the limit; 503 when 1,000 are pending |
| `POST /api/v1/workers/connect/poll` | the poll token | 200 `{status: pending \| approved \| denied, worker_id?, secret?}`; 404 unknown or expired; 403 the worker belongs to another account |
| `GET /api/v1/connect-requests/{user_code}` | session | 200 the request's machine details; 404 unknown, expired or already decided |
| `POST /api/v1/connect-requests/{user_code}/approve` | session | 204; 404 as above |
| `POST /api/v1/connect-requests/{user_code}/deny` | session | 204; 404 as above |

The two worker routes, like `/workers/join`, need neither a session nor an
Origin. The three browser routes need both.

### Rules

- A request lives 15 minutes, like a join code. It is decided once: approve
  or deny. After approval, the first poll joins the worker and ends the
  request. If the approval came late, the request lives on for the join
  code's own 15 minutes.
- The user code is 8 Crockford base32 characters (40 bits), like a join code,
  and is normalised the same way. The poll token is a 32-byte random token.
  Only its hash is kept. Only the poll token's holder receives the secret,
  and only for the worker id it started with.
- Approving binds the machine to the **approver's** account. Two risks
  follow, as in every device flow:
  - *Guessing a live user code* to claim someone's machine. 40 bits, 15
    minutes, and lookups and decisions are limited to 10 unknown codes per
    account and per IP in 15 minutes. That makes guessing hopeless.
  - *Phishing:* someone starts a request on their own machine and sends the
    link to a victim. If the victim approves, the attacker's machine shows
    up as one of the victim's workers. The page shows the machine's name,
    platform, IP address and age, and says to approve only a command you
    ran yourself just now.
- Starting requests is limited to 10 per IP in 15 minutes. At most 1,000
  requests are pending at once. Beyond that, starting one returns 503.
- The worker builds the approval link itself, `<server>/connect?code=<user
  code>`, from the `--server` it just reached. The server does not compute
  it, so no Host header is trusted for it. The browser handles the sign-in
  and the return to `/connect` itself.
- The poll token has its own prefix, `rocp_`, which the logs redact like
  `rols_` and `rowk_`.
- Polling faster than `interval` is not punished; the worker keeps to it.

### `ro-worker join` without `--code`

```
$ ro-worker join --server https://cockpit.harshsaw.ca
To connect this machine, open:

    https://cockpit.harshsaw.ca/connect?code=K7QM-2XRA

and check that the page shows K7QM-2XRA. Waiting for approval… (expires in 15 minutes)
Approved. Joined as worker wrk_… (key in …/credential.json)
```

- It opens the link with `open` (macOS) or `xdg-open` (Linux with
  `DISPLAY` or `WAYLAND_DISPLAY`), and never fails if that does not work.
- Denied, expired, or Ctrl-C: it exits non-zero and writes no credential.
- A restart of the control plane loses pending requests (§5). The next poll
  gets 404 and the worker says "the request expired; run the command again".

### `install.sh`

- No `--code`: the full install, with `ro-worker join --server $server` and
  its output shown, in place of the code exchange.
- `--code` works as before.
- `--no-join` installs the binaries only, which is today's no-code
  behaviour.
- The join runs as the user, never as root (unchanged rule).

## 5. What is stored

Nothing new in Postgres. A connect request lives only in the control plane's
memory, like the rate-limit counters. It is 15 minutes of handshake, and its
outcome is a join code, which **is** stored (the `join_codes` row and its
events). Losing pending requests on a restart costs a re-run of the command.
A second control-plane instance would need them shared; there is one.

Events: `worker.connect_approved` (subject: the account; payload
`join_code_id`, `worker_id`, `display_name`, `ip`) is recorded in the same transaction as
the join code, so the ledger shows where the code came from.
`worker.joined` follows as today. A denial is not recorded.

`state-model.md` gets a note under JoinCode: a code may also come from an
approved connect request, which is not persisted.

## 6. Web (Gemini or Codex, D-017)

Built against the OpenAPI contract; nothing here is Claude Code's to build.

1. **Sign-up page** `/signup`: email, password, confirm. On 200, go to `next`
   if it is a same-site path, else `/`. Link it from the login page and the
   landing page's call to action. Hide it when `GET /auth/setup` says
   `signup: false`.
2. **Login page:** honour `?next=` the same way, so `/connect?code=…` comes
   back after signing in or up.
3. **Connect page** `/connect?code=XXXX-XXXX`: signed out, redirect to
   `/login?next=…` (with a link to sign up). Signed in, show the machine's
   name, platform, IP address and how long ago it asked, the code to compare
   with the terminal, and Approve / Deny. When `replaces` is set, warn
   plainly before Approve: "This gives your machine *<name>* a new key and
   disconnects whatever uses the old one. Approve only if you are
   reconnecting that machine." (CodeRabbit on #54.) Afterwards say "Connected. Go
   back to the terminal" or "Denied". A 404 says the code is unknown or
   expired, run the command again. A code typed by hand (no `?code=`) gets a
   text box.
4. **Empty dashboard:** with no workers, show "Connect your first machine"
   with `curl -fsSL https://cockpit.harshsaw.ca/downloads/install.sh | sh`
   and a copy button, then "or use a one-time code" leading to Add worker.
   Poll the workers list so the new machine appears without a reload.

## 7. Choices (recommended defaults, taken unless the owner objects)

1. **C1, no email verification yet.** There is no mail delivery. An account
   can use any address. Verification and password reset by email come before
   the service is advertised widely.
2. **C2, pending connect requests are in memory**, not a table (§5).
3. **C3, the connect flow ends in an ordinary join code**, so join, rotation,
   ownership and revocation stay one code path.
4. **C4, sign-up is a setting** (`RO_SIGNUP=open`), default closed, so a
   self-hosted install is unchanged.

## 8. Not in this change

- Email verification, password reset by email, GitHub or Google sign-in
  (accounts design §9).
- Per-account limits on workers or sessions. The control plane only relays
  bytes to machines the user brings, so an account costs little; limits come
  with real traffic.
- A CAPTCHA. The per-IP limit is the only brake on scripted sign-ups.
- `ro login` with the browser flow. The same pattern fits; it can follow.

## 9. Tasks

Backend (Claude Code), one PR each:

- [x] **S1, open sign-up:** `RO_SIGNUP`, `POST /api/v1/auth/signup`, the
  `signup` field on `GET /auth/setup`, the per-IP limit, OpenAPI, tests.
- [x] **S2, connect requests:** the in-memory store, the five routes, the
  event, OpenAPI, tests (including expiry, deny, guessing limits, the
  single hand-over of the code).
- [x] **S3, `ro-worker join` without `--code`**, and `install.sh` (no code →
  browser flow, `--no-join`), with installer tests.
- [ ] **S4, deploy:** `RO_SIGNUP=open` in production, a v0.2.0 release with
  the new installer, update `cockpit.harshsaw.ca`.

Web (Gemini or Codex): §6 items 1–4.
