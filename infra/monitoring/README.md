# Monitoring the production VPS

**From outside the VPS:** Better Stack (D-070) for alerts when the site, a
job or the machine stops, error reports, traffic, logs and load. Setup in
[`betterstack/README.md`](betterstack/README.md). The tools below stay as
the local view.

Two free, self-hosted tools, both reachable only from the server itself
(D-048). Open them through an SSH tunnel:

```text
ssh -L 3001:localhost:3001 -L 19999:localhost:19999 -L 4747:localhost:4747 ubuntu@cockpit.harshsaw.ca
```

then browse to `http://localhost:3001` (Uptime Kuma) or
`http://localhost:19999` (Netdata) or `http://localhost:4747` (CodeBurn).

## Uptime Kuma: is it up, and did the jobs run?

- Container `uptime-kuma`, image `louislam/uptime-kuma:2.5.7`, host network,
  bound to `127.0.0.1:3001`, `--restart unless-stopped`. SQLite data in
  `/opt/uptime-kuma/data`.
- Login: `sudo cat /opt/uptime-kuma/admin-credentials` (root only). It also
  holds the backup monitor's push token.
- Monitors, every 60 s unless noted:

| Monitor | Checks |
|---|---|
| Cockpit site (public) | `https://cockpit.harshsaw.ca/login` through nginx and TLS; warns before the certificate expires |
| Control plane ready | `http://127.0.0.1:8180/ready` contains `"database":"ok"` |
| Dashboard (local) | `http://127.0.0.1:3000/login`, bypassing nginx |
| Nightly backup | push monitor: down if `ro-backup` has not reported success for 25 h |

- **Alerts:** none are wired yet. Add one under Settings → Notifications
  (Telegram, Discord, email, ntfy, …), enable it as default, and apply it
  to the existing monitors.

### The backup ping (owner, once, as root)

`ro-backup.service` reports success through a systemd drop-in. It runs only
after the backup succeeds, and the `-` keeps a Kuma outage from failing the
backup:

```sh
TOK=$(sudo sed -n 's/^backup_push_token=//p' /opt/uptime-kuma/admin-credentials)
sudo mkdir -p /etc/systemd/system/ro-backup.service.d
printf '[Service]\nExecStartPost=-/usr/bin/curl -fsS -m 10 --retry 3 -o /dev/null "http://127.0.0.1:3001/api/push/%s?status=up&msg=backup%%20ok"\n' "$TOK" \
  | sudo tee /etc/systemd/system/ro-backup.service.d/uptime-kuma.conf >/dev/null
sudo chmod 600 /etc/systemd/system/ro-backup.service.d/uptime-kuma.conf
sudo systemctl daemon-reload
systemctl cat ro-backup.service | tail -3
```

Until this is in place, "Nightly backup" goes down about 25 h after the
install test ping (25 Oct, ~05:00 UTC).

### Deploys

When `ro-ci` and `ro-release` are installed (C5), add a push monitor
"Deploy" and the same kind of `curl` at the end of a successful
`ro-deploy`. Until then nothing deploys automatically: production changes
only by hand (`/opt/remote-orchestrator/DEPLOYED_INFO` says what runs).

### Recreate from scratch

```sh
docker run -d --name uptime-kuma --restart unless-stopped --network host \
  -e UPTIME_KUMA_HOST=127.0.0.1 -e UPTIME_KUMA_PORT=3001 \
  -v /opt/uptime-kuma/data:/app/data louislam/uptime-kuma:2.5.7
```

The first visit asks for the database (SQLite) and an admin account; then
add the monitors above. Host networking is needed because the control
plane listens on `127.0.0.1` only.

## CodeBurn: what are the AI agents spending? (D-052)

[CodeBurn](https://github.com/agentseal/codeburn) 0.9.27 (MIT) reads the
session files Claude Code, Codex and OpenCode already write (`~/.claude`,
`~/.codex/sessions`, OpenCode's data folder) and shows tokens, estimated cost
and plan limits. It counts only the user it runs as: `ubuntu` here. Agents a
worker runs as `ro-agent` are not counted unless it is installed for that
user too. The cost is the API-price equivalent; on a subscription plan the
plan's windows (`quota_*_used_pct`) are what matter.

- **Install (once, as `ubuntu`, no root):**
  `bash infra/monitoring/codeburn/install.sh`. It installs the pinned npm
  package and three user units: `codeburn-web.service` and
  `codeburn-statsd.timer` with its service. Lingering must be on
  (`loginctl show-user ubuntu -p Linger`, it is).
- **Dashboard:** `codeburn web` on `127.0.0.1:4747` only. Add
  `-L 4747:localhost:4747` to the tunnel above and browse to
  `http://localhost:4747`.
- **Netdata:** every five minutes `codeburn-statsd` sends gauges to
  Netdata's statsd (`127.0.0.1:8125`, UDP): per provider
  `codeburn.<provider>.today_{cost_usd,calls,sessions,cache_hit_pct}`,
  `today_tokens_{input,output,cacheread,cachewrite}`, and
  `quota_{5_hour,weekly}_used_pct`. Charts are under **statsd** in Netdata.
  Numbers only: no prompt, path, project or session name is sent.
- **Network:** CodeBurn fetches model prices from LiteLLM (cached 24 h), and
  `quota` asks each provider with the sign-in that tool already stores.
  Don't use `codeburn share`, `devices` or `sync`: they send usage off the
  machine.
- **Check:** `systemctl --user status codeburn-web codeburn-statsd.timer`,
  `journalctl --user -u codeburn-statsd -n 5`.
- **Remove:** `systemctl --user disable --now codeburn-web codeburn-statsd.timer`,
  then delete the three units in `~/.config/systemd/user/` and
  `~/.local/bin/codeburn-statsd`.

## Netdata: how is the machine doing?

Already installed (v2.10 nightly, `netdata.service`, port 19999). Live CPU,
memory, disk, network, systemd services, Docker containers and Postgres.
Port 19999 listens on all interfaces but the host firewall rejects it from
outside (checked 25 Oct); keep it that way.
