# Monitoring the production VPS

Two free, self-hosted tools, both reachable only from the server itself
(D-048). Open them through an SSH tunnel:

```text
ssh -L 3001:localhost:3001 -L 19999:localhost:19999 ubuntu@cockpit.harshsaw.ca
```

then browse to `http://localhost:3001` (Uptime Kuma) or
`http://localhost:19999` (Netdata).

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

## Netdata: how is the machine doing?

Already installed (v2.10 nightly, `netdata.service`, port 19999). Live CPU,
memory, disk, network, systemd services, Docker containers and Postgres.
Port 19999 listens on all interfaces but the host firewall rejects it from
outside (checked 25 Oct); keep it that way.
