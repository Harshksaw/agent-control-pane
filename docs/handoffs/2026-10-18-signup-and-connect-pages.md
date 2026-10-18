# Handoff: sign-up and connect pages (D-029 web)

For: Gemini or Codex (UI owner, D-017). From: Claude Code, 18 Oct 2026.
Read `AGENTS.md` first. Design: `docs/superpowers/specs/2026-10-17-open-signup-and-browser-connect-design.md` §6.

> **Update 18 Oct:** at the owner's request, Claude Code built page 3
> (`/connect`) and the `?next=` part of page 2 in **#59**, along with
> `lib/next-path.ts` (`safeNext`, `withNext`), the `lib/auth.ts` connect
> calls, and `signup` in `@ro/api-client`. **Still yours:** page 1
> (`/signup`), the sign-up link on `/login`, page 4 (empty dashboard) and
> page 5 (`/install`). Build them on top of #59 once it merges, and reuse
> `safeNext`/`withNext` for `/signup`'s `?next=`.

## Why

The hosted service now lets anyone sign up, and a machine connects with one
command:

```
curl -fsSL https://cockpit.harshsaw.ca/downloads/install.sh | sh
```

The worker prints a link, `https://cockpit.harshsaw.ca/connect?code=K7QM-2XRA`,
and waits for someone to approve it in the browser. The backend is on `main`
(#53, #54, #55). The pages below do not exist yet, so the link opens a page
that doesn't exist.

## Rules

- Change only `apps/web` and `packages/ui`. Do not touch Go, the OpenAPI
  spec or `@ro/api-client`. If you need an API change, write it in
  `docs/context/STATUS.md` (Open work) instead.
- Use the generated types in `@ro/api-client` (`schema.gen.ts`), and add the
  calls to `apps/web/lib/auth.ts` next to `login` and `setup`, in the same
  style: errors become `AuthError` with the problem's `detail`.
- Use the `@ro/ui` primitives from #56 (Button, Input, Dialog, Badge) and
  match the existing login and setup pages.
- Work on a branch `ui/signup-connect`, base `main`, and open one PR. The
  description says why, what changed, and how it was verified.

## The API (all on `main`; see `protocol/openapi/public/v1/openapi.yaml`)

| Call | Notes |
|---|---|
| `GET /api/v1/auth/setup` → `{needed, signup}` | `signup: true` means sign-up is open. Production will have it on |
| `POST /api/v1/auth/signup {email, password}` | 200 `{id, email}` and the session cookie, like login. 400 bad email or password (at least 12 characters), 403 sign-up closed, 409 email taken, 429 too many from this address (show the `detail`) |
| `GET /api/v1/connect-requests/{code}` | Signed in. 200 `{user_code, display_name, os, architecture, ip, created_at, expires_at, replaces}`. `replaces` is `null`, or `{worker_id, display_name}` (see page 3). 401 not signed in, 404 unknown, expired or already decided, 429 too many unknown codes |
| `POST /api/v1/connect-requests/{code}/approve` | 204. Same 401, 404 and 429 |
| `POST /api/v1/connect-requests/{code}/deny` | 204. Same 401, 404 and 429 |
| `GET /api/v1/workers` | For the empty state and to see the new machine appear |

POSTs need the same-origin `Origin` header, which the browser sends anyway
through the dashboard's `/api/v1` proxy, as login does.

## Pages

### 1. `/signup` (new)

- Email, password, and confirm password. The password needs at least 12
  characters; say so under the field.
- On 200, go to `next` if it is safe (below), else `/`.
- If `GET /auth/setup` says `signup: false`, show "Sign-up is closed on this
  server" with a link to `/login`, and no form.
- If already signed in (`getMe()`), go to `next` or `/`.
- Link to it from the login page ("No account? Sign up") and from the landing
  page's main call to action.

### 2. `/login` (change)

- Honour `?next=` exactly as `/signup` does, and pass it on in the link to
  `/signup`.
- **Safe `next`:** a string that starts with `/`, not `//`, and has no
  backslash. Anything else falls back to `/`. Put this in one helper in
  `lib/` with unit tests: `/connect?code=AB12-CD34` passes, while
  `https://evil.example`, `//evil.example` and `/\evil.example` do not.

### 3. `/connect` (new): the approval page

- **Signed out:** redirect to `/login?next=<this URL>`. The login page links
  to sign-up with the same `next`, so a new person can sign up and come
  straight back.
- **No `?code=`:** a text box for the code (`XXXX-XXXX`; case and dash don't
  matter), then load it.
- **Loaded:**
  - Show the machine's `display_name`, `os`/`architecture`, `ip`, and how long
    ago it asked (`created_at`).
  - Show the code large, with "Check this matches the code in your terminal".
  - Then two buttons, **Approve** (primary) and **Deny**.
  - Under the buttons: "Only approve a command you ran yourself just now.
    Approving lets this machine run your agent sessions."
- **`replaces` is not null:** show a warning box above the buttons. Not
  optional: this is a security control (CodeRabbit on #54).

  > This gives your machine **{replaces.display_name}** a new key and
  > disconnects whatever is using the old one. Approve only if you are
  > reconnecting that machine.

  Use the Approve label "Replace key and connect".
- **After Approve:** "Connected. Go back to your terminal; the worker is
  starting." Then a link to the dashboard, where it appears in a few
  seconds.
- **After Deny:** "Denied. The command on that machine has stopped."
- **404:** "This code is unknown or has expired (codes last 15 minutes). Run
  the install command again." **429:** show the `detail`.
- Approve and Deny are one click each; disable both while either is in flight.

### 4. Dashboard empty state (change `app/page.tsx`)

- **With no workers**, replace the empty list with a card titled "Connect your
  first machine". It shows:
  - the command, with a copy button:
    `curl -fsSL ${window.location.origin}/downloads/install.sh | sh`.
    The downloads live on the same host (D-020).
  - "Run it as your normal user on the machine. It prints a link to approve
    here."
  - "Or use a one-time code" (secondary), which opens the existing Add worker
    flow.
- Poll `GET /api/v1/workers` every 3 seconds while the list is empty, so the
  machine appears without a reload. Stop once one exists.

### 5. `/install` page (change)

Lead with the no-code command, `curl -fsSL …/install.sh | sh`. Describe the
approval link, as `docs/install.md` on `main` now does. Keep `--code` as
"Or with a code from Add worker".

## Tests

- **Unit tests (vitest, `apps/web/lib/*.test.ts`):**
  - the safe-`next` helper
  - the new `lib/auth.ts` calls (sign-up; connect read, approve and deny),
    mapping 404, 409 and 429 to their messages, in the style of
    `auth.test.ts`
- **`apps/web/tests/test_auth_ui.py`:** extend it for:
  - sign-up while closed
  - the `next` round trip
  - the connect page's normal and `replaces` states

  Mocked API answers are fine.
- `pnpm -r typecheck`, `pnpm --filter @ro/web lint` and `pnpm --filter @ro/web test`
  must pass.

## Running it locally

`task infra:up` starts the **development** Postgres. On this VPS, ask the
owner first: production shares that container (review F-20).

Set `RO_SIGNUP=open` in `.env`, then `task dev`. To get a real connect
request, run:

```
go run ./go/cmd/ro-worker join --server http://localhost:3000
```

with `RO_WORKER_STATE_DIR` set to a temporary directory, so it does not touch
`~/.config/remote-orchestrator`.

## Done when

On production, a new person can do all of this without help:

1. Run `curl … | sh` on a machine.
2. Open the printed link.
3. Sign up.
4. Land back on the approval page and approve.
5. See the machine appear on the dashboard.
