# Better Stack: alerts, errors, traffic and load (D-070)

Better Stack's free plan watches production from outside the VPS, which the
tools on the box (Uptime Kuma, Netdata) cannot do: when the machine stops,
they stop with it. Everything here is optional, piece by piece, and nothing
in the product waits on it.

| Piece | What it tells you | Where it is set up |
|---|---|---|
| Uptime monitors | the site is reachable, its certificate is valid | Better Stack's web UI (step 2) |
| Heartbeats | the control plane and its database, the dashboard, `ro-ci`, `ro-release`, the nightly backup | `ro-heartbeat` timer + the backup drop-in |
| Error tracking | panics and `Error` log lines in the control plane, grouped, with stacks | `RO_ERROR_DSN` (Sentry SDK protocol) |
| Traffic | requests, status codes, latency, WebSockets, logins, sign-ups, workers connecting, terminals opened | nginx `ro_traffic` log → Vector |
| App log | the control plane's log, reduced to an allowlist | journald → Vector |
| Metrics | CPU, memory, load, disk, network | Vector `host_metrics` → Prometheus remote write |

Free plan limits that matter (checked Nov 2026): 10 monitors and
heartbeats, 100,000 exceptions a month, 3 GB of logs kept 3 days, 30 GB of
metrics, 1 status page, Slack and email alerts. This setup uses 2 monitors
and 5 heartbeats.

## What never leaves the machine

The product's rules hold here (AGENTS.md, D-069): terminal bytes, agent
output, file names, folder paths, prompts and diffs stay on the VPS. So
everything shipped is an **allowlist**:

- **Error reports** carry the log message, the `error` text, ids
  (`worker_id`, `execution_id`, …), `code`, `status` and the route
  *pattern* (`GET /api/v1/workers/{id}/files`). Never the request (URL,
  query, headers, cookies, body), a user, breadcrumbs, source lines or other
  log attributes. Secrets are masked as the log redactor masks them, and at
  most 30 reports a minute go out. The list is
  `observability.ReportedAttr`; a test keeps Vector's list equal to it.
- **Traffic** is written by nginx with `$uri`, so no query string ever
  reaches the file (`?path=`, `?directory=` and `?name=` carry names).
  Vector then turns every path segment that is not a route word into `{id}`
  (connect codes included), keeps a /24 (IPv6: /48) instead of the address,
  and cuts the user agent to 200 characters. No cookie, referer or header.
- **The app log** keeps `level`, `message` and the same fields as error
  reports; the first-run setup token's line is replaced.
- **Session replay is not used.** It would record the terminal.

## Set it up

### 1. Account

Sign up at betterstack.com (free). Add an email or Slack alert channel
under **Uptime → Integrations** and make it the default.

### 2. Uptime monitors (web UI only)

| Monitor | URL | Settings |
|---|---|---|
| Cockpit site | `https://cockpit.harshsaw.ca/login` | every 3 min, SSL expiry alert 14 days |
| Worker installer | `https://cockpit.harshsaw.ca/downloads/LATEST` | every 3 min |

The control plane's `/ready` is not public; its heartbeat covers it.

### 3. Heartbeats

Create five under **Uptime → Heartbeats**:

| Name | Period | Grace |
|---|---|---|
| control-plane (database included) | 1 min | 3 min |
| dashboard | 1 min | 3 min |
| ro-ci | 1 min | 5 min |
| ro-release | 1 min | 5 min |
| backup | 1 day | 2 h |

Copy each URL into `/etc/remote-orchestrator/betterstack.env`:

```sh
sudo install -m 600 -o root -g root infra/monitoring/betterstack/betterstack.env.example \
  /etc/remote-orchestrator/betterstack.env
sudoedit /etc/remote-orchestrator/betterstack.env
```

A failure is sent at once with a short reason this machine wrote (such as
`dashboard answered HTTP 502` or `backup ended with exit-code`); a silent
machine is noticed when the grace runs out.

### 4. Logs and metrics

Under **Telemetry → Sources** create three sources: `ro-traffic` (Vector),
`ro-app` (Vector) and `ro-metrics` (Prometheus). Put each token and its
ingesting host in the same env file. Install Vector from its apt repository
(https://vector.dev/docs/setup/installation/package-managers/apt/).

### 5. Install

```sh
sudo bash infra/monitoring/betterstack/install.sh          # each piece whose values are set
sudo bash infra/monitoring/betterstack/install.sh check
```

It installs `ro-heartbeat` and its timer, the backup drop-in, nginx's
traffic log (checked with `nginx -t` first, removed again if refused), and
Vector's config (rendered with the tokens, checked with `vector validate`
before it replaces the running one). Undo: `install.sh uninstall`.

### 6. Error reports

Under **Errors** create an application (platform: Go). Put its DSN in the
control plane's env file and restart it:

```sh
sudoedit /etc/remote-orchestrator/control-plane.env   # RO_ERROR_DSN=https://...
sudo systemctl restart ro-control-plane
journalctl -u ro-control-plane -n 20 | grep 'error reporting is on'
```

## Dashboards to build

In **Telemetry → Dashboards**, from the `ro-traffic` source:

- **Traffic:** requests a minute by `status` class; p50/p95 `request_time`
  by `route`; 5xx by `route`.
- **People:** `event = 'login'` and `'signup'` a day; distinct
  `client_net` a day (an estimate of visitors).
- **Use:** `worker_connected`, `terminal_opened`, `terminal_started`,
  `run_created` a day; open WebSockets (`websocket` and `status = 101`).

From `ro-metrics`: CPU, load, memory and disk free, with an alert below
10 % disk. From `ro-app`: `level = 'error'` a minute.

## Not covered yet

- **The dashboard's own errors** (Next.js, browser): `@sentry/nextjs`
  pointed at a second Better Stack application, with replay off and
  requests scrubbed. UI work for Gemini or Codex (D-017).
- **Product counts from the database** (accounts, workers online,
  terminals open) as metrics, not estimates from traffic: a localhost-only
  `/metrics` on the control plane.
- **Postgres metrics:** a monitoring role and Vector's `postgresql_metrics`.
- **Workers** report nothing: they run on other people's machines.
- **Deploys** are irregular, so they get no heartbeat; a failed deploy
  shows as the dashboard's or control plane's heartbeat failing.
