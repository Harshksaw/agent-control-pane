# Deploy on the owner's domain (D-014): plan

Status: **choices made 15 Oct (D-019): P1 `cockpit.harshsaw.ca`, P2–P6 as proposed.** Waiting on the DNS record and the install. Written 14 Oct by
Claude Code after the auth review fixes. Starts once the auth stack
(#24–#30, #31) has merged; D-014 rules out a public address before that.

The accounts design (§10) sketched this deploy with Caddy. The VPS already
runs nginx with Let's Encrypt for five `*.harshsaw.ca` sites on ports 80 and
443, so this plan uses nginx instead. Caddy would have to take those ports
from the sites that hold them.

## 1. Choices for the owner

| # | Choice | Proposed | Alternative |
|---|---|---|---|
| P1 | Host name | **`cockpit.harshsaw.ca`** (chosen 15 Oct, D-019; the rest of this plan still says `ro.harshsaw.ca`) | any name; it needs a DNS A record to the VPS |
| P2 | Front proxy | **nginx**, one more site beside the existing ones; certbot for the certificate | Caddy: would have to replace nginx for every site |
| P3 | Where `/api/*` goes | **nginx → control plane directly**; Next serves pages only | nginx → Next → control plane (the design's sketch): one more hop, and Next passes a client's `X-Forwarded-For` through |
| P4 | Database | the existing compose container `remote-orchestrator-postgres-1` (127.0.0.1:5432), with a production database and password | PostgreSQL on the host |
| P5 | First worker | `ro-worker` on this VPS, as a systemd service | another machine, joined the same way |
| P6 | Port 3000 in the firewall | close it; nothing needs it once nginx fronts the site | leave it (the dashboard now binds loopback, PR #35) |

P3 matters for security. The browser only calls `/api/v1/*` on its own
origin, so nginx can send those requests to the control plane and the
browser can't tell. nginx then sets `X-Forwarded-For` itself, and the per-IP
login limit sees the real client (design §5.2). Through Next, the header a
client sends is passed on unchanged.

## 2. Shape

```text
browser ──https──▶ nginx :443 (ro.harshsaw.ca)
                     ├─ /api/      ─▶ control plane 127.0.0.1:8180  (REST + terminal WebSocket)
                     ├─ /worker/   ─▶ control plane 127.0.0.1:8180  (worker WebSocket)
                     └─ /          ─▶ Next.js       127.0.0.1:3000  (pages)
ro-worker ──wss──▶ nginx ─▶ /worker/v1/connect
```

Port 8080 is taken on this VPS (`acp-hub-1`), hence 8180. Everything binds
`127.0.0.1`; only nginx listens publicly.

## 3. Files (a PR adds them under `infra/deploy/`)

### nginx site: `infra/deploy/nginx/ro.harshsaw.ca.conf`

```nginx
upstream ro_control_plane { server 127.0.0.1:8180; keepalive 16; }
upstream ro_web           { server 127.0.0.1:3000; keepalive 16; }

map $http_upgrade $ro_connection { default upgrade; '' ''; }

server {
    listen 80; listen [::]:80;
    server_name ro.harshsaw.ca;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl http2; listen [::]:443 ssl http2;
    server_name ro.harshsaw.ca;
    ssl_certificate     /etc/letsencrypt/live/ro.harshsaw.ca/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/ro.harshsaw.ca/privkey.pem;
    add_header Strict-Transport-Security "max-age=63072000" always;

    client_max_body_size 1m;

    # Replace, never append, the client's forwarding headers: the control
    # plane trusts the nearest non-loopback X-Forwarded-For hop.
    proxy_set_header Host              $host;
    proxy_set_header X-Forwarded-For   $remote_addr;
    proxy_set_header X-Forwarded-Host  $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_http_version 1.1;

    location /api/ {
        proxy_pass http://ro_control_plane;
        proxy_set_header Upgrade    $http_upgrade;   # terminal stream
        proxy_set_header Connection $ro_connection;
        proxy_read_timeout 1h;                       # an open terminal
        proxy_buffering off;
    }
    location /worker/ {
        proxy_pass http://ro_control_plane;
        proxy_set_header Upgrade    $http_upgrade;
        proxy_set_header Connection $ro_connection;
        proxy_read_timeout 1h;
    }
    location / {
        proxy_pass http://ro_web;
        proxy_set_header Upgrade    $http_upgrade;   # Next dev overlay only
        proxy_set_header Connection $ro_connection;
    }
}
```

The control plane's origin check compares `Origin` with the `Host` it
receives, which nginx passes unchanged. So `RO_WEB_ORIGINS` only needs the
domain for the WebSocket check.

### systemd units: `infra/deploy/systemd/`

All three run as `ubuntu`, read an env file in `/etc/remote-orchestrator/`
(mode 0600, owner root), and bind loopback.

`ro-control-plane.service`

```ini
[Unit]
Description=Remote Orchestrator control plane
After=network-online.target docker.service
Wants=network-online.target

[Service]
User=ubuntu
EnvironmentFile=/etc/remote-orchestrator/control-plane.env
ExecStart=/opt/remote-orchestrator/bin/control-plane
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
```

`ro-web.service`: `WorkingDirectory=` the checkout's `apps/web`,
`ExecStart=/usr/bin/env pnpm start`, with `RO_WEB_HOST=127.0.0.1` and
`RO_WEB_PORT=3000`, `After=ro-control-plane.service`.

`ro-worker.service`: `ExecStart=/opt/remote-orchestrator/bin/ro-worker`,
`Restart=on-failure`, and **`RestartPreventExitStatus=3`**, so a revoked
worker stops instead of looping (design §4.3).

### Environment

`control-plane.env`

```sh
RO_ENV=production
RO_CONTROL_PLANE_ADDR=127.0.0.1:8180
RO_DATABASE_URL=postgres://ro:<password>@127.0.0.1:5432/remote_orchestrator?sslmode=disable
RO_DATABASE_AUTO_MIGRATE=false
RO_WEB_ORIGINS=ro.harshsaw.ca
RO_COOKIE_SECURE=true
RO_LOG_FORMAT=json
```

`RO_SETUP_TOKEN` is left unset: the control plane prints a one-time token at
first start (`journalctl -u ro-control-plane`), and a configured one is not
logged.

`worker.env`: `RO_WORKSPACE_DIR=/home/ubuntu/ro-workspace`,
`RO_WORKER_STATE_DIR=/home/ubuntu/.local/state/ro-worker`, `RO_AGENT=claude-code`.

## 4. Steps

1. DNS: A record `ro.harshsaw.ca` → the VPS. Wait until it resolves.
2. Database: create the role and database in the container, with a new
   password. Then `RO_DATABASE_URL=… control-plane migrate up`.
3. Build: `go build -o /opt/remote-orchestrator/bin/ ./cmd/...` from `go/`.
   Then `RO_CONTROL_PLANE_URL=http://127.0.0.1:8180 pnpm --filter web build`.
   The rewrite is fixed at build time, and kept for `next dev` even though
   nginx sends `/api/` past Next in production.
4. Install the env files and units, then `systemctl enable --now
   ro-control-plane ro-web`.
5. nginx: install the site, then `sudo certbot --nginx -d ro.harshsaw.ca`,
   `nginx -t`, and reload.
6. First run: open `https://ro.harshsaw.ca`. It redirects to `/setup`. Use
   the token from the journal.
7. Worker: Add worker on the dashboard, run the shown `ro-worker join`
   command on the VPS, then `systemctl enable --now ro-worker`.
8. Backups: a systemd timer runs `pg_dump | gzip` nightly into
   `/home/ubuntu/backups/remote-orchestrator/` and keeps 14 days.
9. If P6 is approved, remove the `--dport 3000` firewall rule.

## 5. Checks before calling it done

The accounts plan's manual verification list, run against the domain,
plus:

- `curl -H 'X-Forwarded-For: 1.2.3.4'` against the login 11 times from one
  machine is still limited (nginx replaces the header).
- `ss -ltnp`: only nginx listens beyond loopback for these services.
- A terminal survives a reload of nginx's config (the WebSocket
  reconnects), and stays open past nginx's default 60 s idle timeout.
- `systemctl stop ro-worker; ro-worker` after a revoke exits 3, and the
  unit does not restart it.

## 6. Not in this plan

Several control planes (the login limiter is in memory, design §5.2),
off-site backups, monitoring beyond the journal, and removing Tailscale
(design §10 item 2).
