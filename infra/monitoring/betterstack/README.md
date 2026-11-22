# Better Stack: alerts, errors, traffic and load (D-070)

Better Stack's free plan watches production from outside the VPS, which the
tools on the box (Uptime Kuma, Netdata) cannot do: when the machine stops,
they stop with it. Everything here is optional, piece by piece, and nothing
in the product waits on it.

| Piece | What it tells you | Where it is set up |
|---|---|---|
| Uptime monitors | the site is reachable, its certificate is valid | Better Stack's web UI (step 2) |
| Heartbeats | the control plane and its database, the dashboard, `ro-ci`, `ro-release`, the nightly backup | `ro-heartbeat` timer + the backup drop-in |
| Error tracking | panics and `Error` log lines in the control plane; the dashboard's server and browser errors | `RO_ERROR_DSN`, `RO_WEB_ERROR_DSN` (Sentry SDK protocol) |
| Traffic | requests, status codes, latency, WebSockets, logins, sign-ups, workers connecting, terminals opened | nginx `ro_traffic` log → Vector |
| App log | the control plane's log, reduced to an allowlist | journald → Vector |
| Metrics | the host; the control plane's routes, workers, product counts, DB pool and Go runtime; Postgres's own statistics (D-079) | Vector scrapes `127.0.0.1:9180/metrics`, sends by Prometheus remote write |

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
  (connect codes included) and keeps a /24 (IPv6: /48) instead of the
  address. No request header is logged at all (D-082): no cookie, referer,
  user agent or upgrade; a WebSocket is recognised by its status, 101.
- **Metrics** are labelled only by route pattern, method, status, agent
  type, state, OS and release: never an account, a worker, an email or a
  path. Product counts are service-wide totals read at scrape time.
- **Dashboard errors** keep the error type, message and stack, with secrets
  masked and every query string cut (`apps/web/lib/error-reports.ts`). No
  request, user, breadcrumbs, tracing, replay, source lines or variables.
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

Telemetry also drops the `ro_monitor` database role where an earlier install
made it (D-079: the control plane now reports Postgres's statistics) and
adds `RO_METRICS_ADDR=127.0.0.1:9180` to the control plane's env file if it
is missing. Restart the control plane once so `/metrics` comes up:
`sudo systemctl restart ro-control-plane`, then
`curl -s 127.0.0.1:9180/metrics | head`.

### 6. Error reports

Under **Errors** create two applications: `control-plane` (platform Go) and
`dashboard` (platform Next.js). Then:

```sh
sudoedit /etc/remote-orchestrator/control-plane.env   # RO_ERROR_DSN=<control-plane DSN>
sudoedit /etc/remote-orchestrator/web.env             # RO_WEB_ERROR_DSN=<dashboard DSN>
sudo systemctl restart ro-control-plane
journalctl -u ro-control-plane -n 20 | grep 'error reporting is on'
```

The dashboard's DSN reaches the browser at the next deploy (the build reads
it from `web.env`); the dashboard's server uses it from its next start.

### 7. Email alerts

A step-by-step version for a browser agent (monitors, alerts, status page,
checks) is in `ui-setup-runbook.md`.

In **Uptime → Integrations** make email (`mister.harshkumar@gmail.com`)
the default, and in the escalation policy alert on the first failure for the
monitors and heartbeats. For metrics, add an alert to each of these charts in
**Telemetry → Dashboards**, all to email:

| Alert | Query | Threshold |
|---|---|---|
| Errors in the control plane | `rate(ro_http_requests_total{status=~"5.."}[5m]) / rate(ro_http_requests_total[5m])` | above 1 % for 5 min |
| Slow API | p95 of `ro_http_request_duration_seconds` | above 2 s for 10 min |
| No workers | `ro_workers_connected` | 0 for 15 min (when you expect some) |
| Approvals piling up | `ro_approvals_pending` | above 10 for 30 min |
| Queue full | `increase(ro_worker_queue_full_total[10m])` | above 0 |
| Database pool starved | `ro_db_pool_acquired_connections / ro_db_pool_max_connections` | above 0.9 for 5 min |
| Product counts unreadable | `ro_db_counts_up` | 0 for 5 min |
| Disk | filesystem free (host metrics) | below 10 % |
| Memory | memory available (host metrics) | below 10 % for 10 min |
| Failed logins | `ro-traffic`: `route = '/api/v1/auth/login' and status = 401`, a minute | above 20 |
| App errors | `ro-app`: lines with `level` `error`, `fatal` or `panic`, a minute (App log → Errors per minute) | above 5 for 2 min |

## Dashboards to build

In **Telemetry → Dashboards**, from the `ro-traffic` source:

- **Traffic:** requests a minute by `status` class; p50/p95 `request_time`
  by `route`; 5xx by `route`.
- **People:** `event = 'login'` and `'signup'` a day; distinct
  `client_net` a day (an estimate of visitors).
- **Use:** `worker_connected`, `terminal_opened`, `terminal_started`,
  `run_created` a day; open WebSockets (`websocket` and `status = 101`).

From `ro-metrics`:

- **People:** `ro_accounts`, `ro_accounts_active{window="1d|7d|30d"}`
  (accounts with a login session seen in the window), `ro_login_sessions_live`.
- **Fleet:** `ro_workers_connected`, `ro_workers{os,version}` (who still
  runs an old release), `ro_worker_connections_total`,
  `ro_worker_reconnects_total`, `ro_worker_instance_refusals_total`.
- **Use:** `ro_terminal_sessions_open{agent_type}`, `ro_agent_runs{state}`,
  `ro_executions_unended`, `ro_approvals_pending`,
  `ro_approvals_decided_24h{outcome}`.
- **API:** `ro_http_requests_total{route,method,status}`,
  `ro_http_request_duration_seconds{route}`, `ro_http_requests_in_flight`.
- **Inside:** `ro_db_pool_*`, `go_goroutines`, `go_memstats_*`,
  `process_resident_memory_bytes`, `ro_build_info{version}`.
- **Postgres** (D-079, from the control plane): `ro_pg_connections`,
  `ro_pg_xact_commit_total`, `ro_pg_xact_rollback_total`,
  `ro_pg_deadlocks_total`, `ro_pg_blocks_hit_total`, `ro_pg_blocks_read_total`,
  `ro_pg_database_size_bytes`, `ro_pg_locks_waiting`, `ro_pg_stats_up`.
- **Host:** CPU, load, memory, disk, network.

From `ro-app`: `level = 'error'` a minute.

## Not covered yet

- **Terminal throughput** (bytes a second through the gateway) and
  per-feature counters (diff budget, context-slot uploads) as metrics; the
  routes' counts and timings cover them for now.
- **Web Vitals** from the browser: needs tracing, which stays off.
- **Workers** report nothing: they run on other people's machines.
- **Deploys** are irregular, so they get no heartbeat; a failed deploy
  shows as the dashboard's or control plane's heartbeat failing.
