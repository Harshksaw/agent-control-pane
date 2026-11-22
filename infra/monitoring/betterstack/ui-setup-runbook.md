# Better Stack: web UI setup, step by step

A runbook for a browser agent (for example ChatGPT in agent mode) signed in
to the owner's Better Stack account. It covers only what must be clicked in
Better Stack's web UI. The machine side (heartbeats, Vector, error DSNs) is
already installed (`infra/monitoring/betterstack/README.md`).

## Rules for the agent

1. **Do not delete, regenerate or rename** any existing monitor, heartbeat,
   source, token or error application. The server already uses their URLs
   and tokens; changing one silently breaks monitoring.
2. **Do not change billing or the plan.** Stay on the free plan. If a step
   needs a paid feature, skip it and say so in the report.
3. **If something already exists, leave it.** Check its settings against the
   table and fix only a setting that differs.
4. Menu names may differ slightly from these. Find the closest match; if
   you are unsure, stop and ask instead of guessing.
5. Never paste a token, DSN or heartbeat URL into the report.
6. At the end, write the report described in step 7.

Free plan limits: 10 monitors and heartbeats in total, 1 status page,
email alerts.

## Step 1 — Check the alert channel

Go to **Uptime → Integrations** (or **Escalation policies**).

- The account's own email must be an alert channel, set as the default.
- The default escalation policy must alert on the **first** failure, by
  email, with no delay.

## Step 2 — Check the existing heartbeats (do not edit their URLs)

Go to **Uptime → Heartbeats**. There should be five:

| Name | Period | Grace |
|---|---|---|
| control-plane (database included) | 1 min | 3 min |
| dashboard | 1 min | 3 min |
| ro-ci | 1 min | 5 min |
| ro-release | 1 min | 5 min |
| backup | 1 day | 2 h |

All five should show **Up**, with a recent ping. Report any that is down
or missing. Do not create a missing one: its URL must be put on the
server by the owner.

## Step 3 — Uptime monitors

Go to **Uptime → Monitors**. Make sure these exist; create any that is
missing.

| Name | Type | URL | Check every | Extra |
|---|---|---|---|---|
| Cockpit site | URL becomes unavailable | `https://cockpit.harshsaw.ca/login` | 3 min | SSL/domain expiry alert: 14 days before |
| Worker installer version | URL becomes unavailable | `https://cockpit.harshsaw.ca/downloads/LATEST` | 3 min | |
| Worker install script | URL becomes unavailable | `https://cockpit.harshsaw.ca/downloads/install.sh` | 3 min | |
| Landing page content | URL doesn't contain keyword | `https://cockpit.harshsaw.ca/` | 3 min | keyword: `Run Control` (check the page first; use a word that is on it) |

That makes 5 heartbeats + 4 monitors = 9 of 10. Leave the last slot free.

For every monitor: alert by email (the default policy), regions: whatever
the free plan allows, and do **not** add HTTP headers or authentication.

## Step 4 — Metric alerts

Go to **Telemetry** (or **Logs & Metrics**) → **Dashboards**. Create a
dashboard named **Alerts**, using the **ro-metrics** source (Prometheus).
Add one chart per row below; on each chart, add an **alert** with the
threshold, sent by email.

If PromQL is offered, use these queries. If a metric name is not found,
pick the closest name from the metric list and say so in the report.

| # | Chart and alert name | Query | Alert when |
|---|---|---|---|
| 1 | Disk free | `100 * min(host_filesystem_free_bytes / host_filesystem_total_bytes)` | below 10 for 5 min |
| 2 | Memory available | `100 * host_memory_available_bytes / host_memory_total_bytes` | below 10 for 10 min |
| 3 | API 5xx rate | `100 * sum(rate(ro_http_requests_total{status=~"5.."}[5m])) / sum(rate(ro_http_requests_total[5m]))` | above 1 for 5 min |
| 4 | No workers connected | `ro_workers_connected` | equal to 0 for 15 min |
| 5 | Database pool used | `100 * ro_db_pool_acquired_connections / ro_db_pool_max_connections` | above 90 for 5 min |
| 6 | Slow API (p95) | `histogram_quantile(0.95, sum by (le) (rate(ro_http_request_duration_seconds_bucket[5m])))` | above 2 for 10 min |
| 7 | Worker queue full | `sum(increase(ro_worker_queue_full_total[10m]))` | above 0 |
| 8 | Approvals piling up | `ro_approvals_pending` | above 10 for 30 min |
| 9 | Product counts unreadable | `ro_db_counts_up` | equal to 0 for 5 min |

Then, from the **ro-traffic** source (logs), one more chart:

| # | Name | Query | Alert when |
|---|---|---|---|
| 10 | Failed logins | count of rows where `route = '/api/v1/auth/login'` and `status = 401`, per minute | above 20 in a minute |

An alert "App errors above 5 per minute" on the **ro-app** source should
already exist. Check it is still on; do not create a second one.

Rows 1–5 matter most. If the free plan limits the number of alerts, create
1–5 and report which of 6–10 were skipped.

## Step 5 — Public status page

Go to **Status pages** → create one (the free plan has one):

- Name: **Run Control status**
- Subdomain: `runcontrol` (or the closest free one), on Better Stack's own
  domain. Do **not** set up a custom domain (that needs DNS, which the owner
  does).
- Components, in this order:
  1. **Dashboard**: the "Cockpit site" monitor
  2. **API and database**: the "control-plane (database included)" heartbeat
  3. **Worker downloads**: the "Worker installer version" monitor
- Do not add ro-ci, ro-release or backup (internal).
- Leave subscriptions/announcements at their defaults. Publish it.

## Step 6 — Check error tracking receives reports (look only)

Go to **Errors** (error tracking). There should be two applications,
**control-plane** (Go) and **dashboard** (Next.js). For each, note the
date of the most recent report, or "none". Do not create, rename or
delete applications, and do not copy their DSNs.

## Step 7 — Report back

Write a short report with:

1. Alert channel and escalation: as found, and anything changed.
2. Heartbeats: each one's state (up or down) and last ping time.
3. Monitors: which existed, which were created, the keyword used.
4. Metric alerts: which of 1–10 were created, any metric name that had to be
   changed (old → new), any that were skipped and why.
5. The status page's public URL.
6. Error tracking: the latest report date per application.
7. Anything that needed a paid plan, or anything you were unsure about.

Do not include tokens, DSNs or heartbeat URLs in the report.
