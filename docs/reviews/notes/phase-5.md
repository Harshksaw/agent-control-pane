# Phase 5 notes — deployment audit (read-only)

Date: 2026-10-17. Reviewer: DeepSeek (subagent), read-only per playbook Phase 0.
Scope: `infra/deploy/*` on `main`, and the live machine at
`https://cockpit.harshsaw.ca`.

Constraints kept: no service was started/stopped/reloaded, no `sudo`, nothing
in Phase 5.2 marked OWNER ONLY was run, `ro_prod` was not connected to, no
`install.sh` run. The only file written is this one. No secret values are
recorded (locations and kinds only).

## 5.0 Commands run, and results

| Step | Command | Result |
|---|---|---|
| 5.1.1 | `infra/deploy/check.sh` | **PASS** — `nginx -t` ok, `systemd-analyze verify` ok, `sh -n`/`bash -n` ok, 8 Python installer tests `OK`, `deploy files: ok`, exit 0 |
| 5.2 | `systemctl status ro-control-plane ro-web ro-backup.timer --no-pager` | all three active; control plane up 1 d 11 h (since 15 Oct 21:18:55 PDT), web same, timer waiting (last run today 03:35, next 18 Oct 03:34) |
| 5.2 | `systemctl cat ro-control-plane ro-web` | units byte-identical to `main` |
| 5.2 | `curl -s http://127.0.0.1:8180/health` | `{"status":"ok"}` |
| 5.2 | `curl -s http://127.0.0.1:8180/ready` | `{"status":"ready","checks":{"database":"ok"}}` |
| 5.2 | `curl -sI https://cockpit.harshsaw.ca/` | `HTTP/2 200`, `strict-transport-security: max-age=63072000`, `cache-control: s-maxage=31536000`, no other security headers |
| 5.2 | `curl -s -o /dev/null -w '%{http_code}' .../api/v1/workers` | **401** (`application/problem+json`, `www-authenticate: Bearer realm="ro"`, `cache-control: no-store`) |
| 5.2 | `ss -ltnp` | product ports loopback-only; public: 22, 80, 443, 111, 631, 2222, 19999, 50001–50004 |
| 5.2 | `git -C /opt/remote-orchestrator/src log -1 --oneline` | `b7561d8 Record D-019: the dashboard lives at cockpit.harshsaw.ca` |
| 5.2 | `ls -la /etc/remote-orchestrator/` | `control-plane.env` 0600 `root:root`; `web.env`, `worker.env`, `backup.env` 0640 `root:ubuntu`; dir 0750 `root:ubuntu` |
| 5.2 | `openssl s_client … x509 -dates -subject` | cert CN/SAN `cockpit.harshsaw.ca`, `notBefore=Oct 16 03:25:24 2026 GMT`, `notAfter=Jan 14 03:25:23 2027 GMT`, issuer Let's Encrypt `YE1` |

Extra read-only checks (not OWNER ONLY): `systemctl status ro-worker`
(inactive/disabled — expected), `systemctl list-unit-files 'ro-*'`,
`systemctl status ro-backup.service`, `list-timers ro-backup.timer`,
`ls -la /home/ubuntu/backups/remote-orchestrator/`, `curl` on `/health`,
`/ready`, `/worker/`, `/setup`, `/login`, `/downloads/`, `GET
/api/v1/auth/setup`, `GET /api/v1/auth/me`, `http://` → `https` redirect
check, and comparing the live nginx site file (world-readable, no sudo)
against `infra/deploy/nginx/ro.conf`.

## Verified good (not findings)

- The live nginx site `/etc/nginx/sites-available/cockpit.harshsaw.ca` is
  **byte-identical** to `infra/deploy/nginx/ro.conf` on `main` after
  host-name substitution (`diff` → IDENTICAL). Headers are server-level
  only; no `proxy_set_header`/`add_header` inside a `location`; `upstream`
  targets are loopback; `/api/` and `/worker/` both proxy to the control
  plane with `Upgrade`/`Connection` set at server level; `client_max_body_size 1m`.
- Installed systemd units, `/opt/remote-orchestrator/bin/ro-backup.sh`, and
  `/opt/remote-orchestrator/deploy/systemd/` are byte-identical to `main`
  (`ro-backup.sh` includes the `-mtime +"$((keep - 1))"` retention fix,
  586456f).
- HTTP → HTTPS: `http://cockpit.harshsaw.ca/` → `301` → `https://…/`.
- HSTS present (`max-age=63072000`); `/api/` is `Cache-Control: no-store`;
  `/downloads/` is `no-cache` (map rule live).
- `/api/v1/workers` unauthenticated → **401** (not 200/500), body
  `{"detail":"sign in first",…}`, `WWW-Authenticate: Bearer realm="ro"`.
- Control plane `/health` and `/ready` are loopback-only; the public
  `/health` and `/ready` return `404` (route to Next, not exposed).
- Control plane `127.0.0.1:8180` and dashboard `127.0.0.1:3000` bind
  loopback; Postgres 5432/5433 loopback.
- Backup timer fired today (`ro-backup.service` exit 0, dump
  `remote-orchestrator-2026-10-17T10-35-43Z.dump`); dumps are `0600`.
- `/downloads/` → `403` (autoindex off, empty dir); `/var/www/ro-downloads/`
  exists, owner `ro-release`.
- `RO_COOKIE_SECURE=true` and `RO_ENV=production` in the control-plane env
  kind (values not read; from install.sh and env example).

## Product findings (deployment of this product)

### F-5-01 · Medium · Verified · deploy / drift
**Where:** `/opt/remote-orchestrator/src` HEAD = `b7561d8`; `main` = `bc54f91`.
**What:** Production code is **34 commits behind `main`** (the playbook says
33 — the record is off by one).
**How it fails:** The production binaries were built 15 Oct 21:18 from a tree
that predates #42 (`58ea3f4`). A browser tab opened while its worker is
announcing is shown "worker offline" instead of waiting — the exact bug #42
fixes. Production also lacks the later `update`-path improvements (#39:
6e288dd, 4ff496b). Supervised-run commits (`964afef`, `b01896c`) are missing
too, but that feature is not deployed or on the dashboard, so not
user-visible.
**Evidence:** `git rev-list --count b7561d8..main` → `34`;
`git merge-base --is-ancestor b7561d8 main` → yes;
`git log --oneline b7561d8..main` lists `58ea3f4 Wait, not "offline", for a
tab that opens while its worker announces`; `/opt/remote-orchestrator/bin/`
files dated `Oct 15 21:18`.
**Fix direction:** merge #42 (already reviewed ready), then run
`install.sh update`; add a drift alarm. Owner: owner/Claude Code.

### F-5-02 · Low · Verified · deploy / observability
**Where:** control-plane startup log, `version":"0.0.0-dev"`.
**What:** the binary carries no build stamp/commit, so which code production
runs is not visible from the service.
**How it fails:** an operator cannot tell from the running service whether an
`update` took effect; drift (F-5-01) is invisible without git archaeology.
**Evidence:** `systemctl status ro-control-plane` log line
`"message":"control plane listening",…,"version":"0.0.0-dev"`.
**Fix direction:** stamp the commit (`-ldflags -X`) and log it. Owner: Claude Code.

### F-5-03 · Medium · Verified · deploy / reproducibility
**Where:** `/opt/remote-orchestrator/deploy/` vs `infra/deploy/` on `main`.
**What:** the deployed deploy tree is stale and inconsistent with both the
repo and the live config: `README.md` is 4601 bytes (repo 7158), `install.sh`
is **absent**, and `deploy/nginx/ro.conf` is an older variant (compact
`map` with only `~^/api/ "no-store"` and **no `/downloads/` location**), while
the *live* site file does include `/downloads/`.
**How it fails:** the files the installer left on the host cannot reproduce
the running configuration; a future operator cannot tell which config is
authoritative, and `/opt/remote-orchestrator/deploy` has no `install.sh` to
run `update` from.
**Evidence:** `wc -c` on both READMEs; `ls /opt/remote-orchestrator/deploy/`
(no `install.sh`); `sed -n '1,25p' /opt/remote-orchestrator/deploy/nginx/ro.conf`
(no downloads map) vs live `/etc/nginx/sites-available/cockpit.harshsaw.ca`
(has it) and `diff` of the live file with `main` → IDENTICAL.
**Fix direction:** re-run the install/update from a pinned `main` so
`/opt/remote-orchestrator/deploy` matches the live config, and have
`install.sh update` refresh `DEP`. Owner: owner/Claude Code.

### F-5-04 · Medium · Verified · nginx / security headers
**Where:** `infra/deploy/nginx/ro.conf:39-40` (live response headers).
**What:** the only security headers set are HSTS and `Cache-Control`. No
`X-Content-Type-Options: nosniff`, `X-Frame-Options`/`frame-ancestors`,
`Referrer-Policy`, `Permissions-Policy`, and **no CSP**, on any response
including the authenticated dashboard.
**How it fails:** a signed-in dashboard can be framed by an attacker page
(clickjacking of the terminal/Add-worker UI); responses are open to MIME
sniffing; there is no script-injection backstop. Note `X-Powered-By: Next.js`
and `x-nextjs-*` headers also leak the stack.
**Evidence:** `curl -sI https://cockpit.harshsaw.ca/` and
`…/api/v1/workers` show only `strict-transport-security` + `cache-control`
(plus Next's own); `grep -n add_header infra/deploy/nginx/ro.conf` → lines 39–40 only.
**Fix direction:** add `X-Content-Type-Options: nosniff`,
`X-Frame-Options: DENY`, `Referrer-Policy`, `Permissions-Policy` at server
level; a Next-compatible CSP (nonce/hash) is a bigger job. HSTS deliberately
omits `includeSubDomains` (five other `*.harshsaw.ca` sites) — reasonable.
Owner: Claude Code.

### F-5-05 · Low · Verified · nginx / timeouts
**Where:** `infra/deploy/nginx/ro.conf:67,74` — `proxy_read_timeout 1h`.
**What:** an idle terminal WebSocket is closed by nginx after 1 hour with no
traffic; `proxy_send_timeout` keeps nginx's 60 s default.
**How it fails:** a user leaves a terminal tab open with no output for >1 h
and the socket is dropped. tmux and the agent survive, and the dashboard
reconnects, but the user may see a transient disconnect/reconnect.
**Evidence:** read of `ro.conf`; no `proxy_send_timeout` anywhere.
`X-Accel`/heartbeat handling is Phase 3/7, not verified here.
**Fix direction:** raise `proxy_read_timeout` (or send WS pings) if idle-hour
disconnects are seen. Owner: Claude Code.

### F-5-06 · Medium · Verified · exposure / first-run
**Where:** live `GET https://cockpit.harshsaw.ca/api/v1/auth/setup`.
**What:** production is live but **unclaimed**: `{"needed":true}` and
`/setup` returns `200` to the public internet. The only gate is the one-time
setup token.
**How it fails:** whoever holds the token can create the first account and
own the instance. The token is a single 128-bit hex string printed once to the
journal; per H-5-02 the `ubuntu` user (and therefore anything running as it,
including the product's own agent) can read the journal, so the token is not
secret from processes on the host.
**Evidence:** `curl -s https://cockpit.harshsaw.ca/api/v1/auth/setup` →
`{"needed":true}`; `curl -o /dev/null -w '%{http_code}' …/setup` → `200`;
`GET /api/v1/auth/me` → 401 (no session). This is the pending step in
`STATUS.md` ("waiting on the owner: /setup"), so it is expected mid-install —
recorded because it is live and public.
**Fix direction:** finish `/setup` and confirm `needed:false`, then verify
`/setup` no longer creates an account. Owner: owner.

### F-5-07 · Medium · Verified? · backup / restore
**Where:** `infra/deploy/ro-backup.sh`, `infra/deploy/README.md:128`.
**What:** there is **no restore test** anywhere in the repo (only a manual
`pg_restore -d <database> <file>` line in the README) and no automated
restore. The three dumps on disk are all exactly **21657 bytes** — the size of
an empty schema-only database — so their restorability is unproven.
**How it fails:** a dump that cannot be restored is discovered only during a
real recovery. "A backup never restored is a finding" (playbook 5.2.5).
**Evidence:** `grep -rn pg_restore` finds only README/docs, no test;
`ls -la /home/ubuntu/backups/remote-orchestrator/` → three dumps, each 21657
bytes, `0600`; timer ran today (exit 0).
**Fix direction:** a scheduled/`task`-driven restore into a scratch DB plus a
row-count check. Owner: Claude Code.
Confidence: **Verified** for "no restore test exists and dumps are untested";
"dumps are empty" is inferred from size (the DB has no account yet).

### F-5-08 · Low · Verified · repo hygiene
**Where:** `backups/` at the repository root
(`backups/acp-2026-08-30T06-28-32Z.sql.gz`).
**What:** untracked **and not gitignored** (`git check-ignore backups/` → exit
1; no `backup` entry in `.gitignore`); the dump is mode `0664`.
**How it fails:** a single `git add -A` (or a broad commit) stages a database
dump into history. Known (Appendix A) but still live.
**Evidence:** `git status --porcelain` → `?? backups/`;
`git status --porcelain --untracked-files=all` names the `.sql.gz`;
`git check-ignore -v backups/` → exit 1.
**Fix direction:** add `backups/` to `.gitignore` (keep a `backups/.gitkeep`
if needed). Owner: Claude Code.

### F-5-09 · Low · Reasoned · install.sh / update
**Where:** `infra/deploy/install.sh:214-228` (`stage_update`).
**What:** `tls` rolls back a bad nginx site (verified: test
`test_invalid_nginx_restores_existing_site_and_stops_before_firewall` passes
and the code at lines 173–182 restores), but **`update` has no rollback**:
`fetch_and_build` overwrites `$ROOT/bin/*` and the Next build in place, then
`migrate`, then restarts. Binaries and migrations are not transactional.
**How it fails:** if the Go build fails after `git checkout --detach
origin/main` (or a migration fails), the host is left on new/partial binaries
with the DB possibly half-migrated; the old code is not restored.
**Evidence:** read of `install.sh:53-75, 214-228`; no backup of `$ROOT/bin`
before overwrite.
**Fix direction:** build to a staging path and swap, or snapshot binaries and
add a documented rollback. (Matches Phase 7's "blue/green or rollback".)
Owner: Claude Code.

### F-5-10 · Low · Reasoned · install.sh / quoting
**Where:** `infra/deploy/install.sh:205`.
**What:** the join code is interpolated into a `bash -c` string inside single
quotes: `… join --server https://$HOST --code '$code'`.
**How it fails:** a join code containing a single quote (or newline) breaks
out of the quotes and runs as `ubuntu`. Real codes are server-issued
`XXXX-XXXX` uppercase hex and the operator types them, so exploitation needs
a malicious/typo'd code — low.
**Evidence:** read of line 205; `$code` comes from `stage_worker`'s argv.
**Fix direction:** pass the code via the environment or `--`/array, not a
nested quoted string. Owner: Claude Code.

### F-5-11 · Low · Verified · systemd hardening
**Where:** `infra/deploy/systemd/*.service`.
**What:** hardening is uneven. `ro-control-plane.service` has
`NoNewPrivileges=true`, `ProtectSystem=full`, `PrivateTmp=true`.
`ro-web.service` has `NoNewPrivileges`+`PrivateTmp` but **no
`ProtectSystem`**. `ro-worker.service` has **none** of the three — and it is
the unit that runs the agent.
**How it fails:** the agent process (claude/codex) runs with the default
service sandbox: it can write `/usr` and `/etc` if it has the privilege (see
H-5-02, it has `sudo`). Offering hardening that does not break tmux:
for worker, `NoNewPrivileges`, `ProtectKernelTunables`,
`ProtectControlGroups`, `RestrictSUIDSGID`, `PrivateDevices`,
`SystemCallArchitectures=native`, `RestrictAddressFamilies=AF_UNIX AF_INET
AF_INET6`. **Do not set `PrivateTmp`** on the worker (tmux sockets live in
`/tmp`; a private `/tmp` would hide tmux from host `tmux ls` and from a
re-attach) and **not `ProtectHome`** (the agent's workspace and config are in
`/home/ubuntu`). Web can take `ProtectSystem=full`.
**Evidence:** read of the three units; `systemctl cat` matches the files.
**Fix direction:** apply the safe subset per unit above. Owner: Claude Code.

## Host findings (separate from the product)

### H-5-01 · Medium · Verified · public listeners
**Where:** `ss -ltnp` on `0.0.0.0`/`[::]`.
**What:** besides the product's 80/443, the host exposes, on all interfaces:
`111` (rpcbind), `631` (CUPS), `2222` (alt SSH), `22` (SSH), `19999`
(Netdata), and `50001`–`50004`. These belong to other software, not Remote
Orchestrator.
**How it fails:** Netdata (19999) commonly ships with no authentication and
exposes host metrics/config; CUPS and rpcbind are known remote attack
surfaces. Any of these is reachable from the internet independent of the
product.
**Evidence:** `ss -ltnp` output (public rows above); process names need root
(OWNER ONLY) to attribute.
**Fix direction:** firewall 111/631/19999/50001–50004 unless needed; confirm
Netdata's auth. Owner: owner.

### H-5-02 · High · Verified · service user is over-privileged
**Where:** `id ubuntu` → groups `ubuntu, adm, cdrom, sudo, dip, lxd, docker`.
**What:** the user that runs the product's services **and the agent the
product drives** is in `sudo`, `docker`, and `adm`.
**How it fails:** the agent (or anyone who gets code execution as `ubuntu`)
can (a) read the setup token and any service log via `adm`/journal, (b)
`docker exec` into the Postgres container and read/write `ro_prod` directly —
bypassing the "control plane is the only component that talks to Postgres"
rule (`AGENTS.md`) — and (c) escalate to root via `sudo`/`docker`. This is
the deployment-side of the A5 finding ("nothing keeps the agent away from
host git/`gh` credentials").
**Evidence:** `id` output above; `systemctl status ro-control-plane` printed
the setup-token log line to the unprivileged `ubuntu` user (value not
recorded); `/home/ubuntu/.config/remote-orchestrator/` not created yet (worker
not enrolled); the units run as `User=ubuntu`.
**Fix direction:** run the worker/agent as a dedicated unprivileged user,
outside `sudo`/`docker`/`adm`; keep the control plane's DB role separate from
any host login. Owner: owner.

### H-5-03 · Info · Verified
Postgres 5432/5433 and all product ports bind loopback only; nothing about
the product is exposed except nginx 80/443. Good.

## OWNER ONLY commands (not run — for the owner to run)

- `journalctl -u ro-control-plane` — contains the one-time setup token (F-5-06).
- `sudo ufw status verbose` — confirm which public ports (H-5-01) are allowed.
- `sudo nginx -T` — dump the full live nginx config; the site file at
  `/etc/nginx/sites-available/cockpit.harshsaw.ca` was compared instead.
- `sudo ss -ltnp` — attribute the public ports to processes (H-5-01).
- Reading `/etc/remote-orchestrator/{control-plane,worker,backup,web}.env`
  — secrets (DB password, credentials). Modes confirmed as listed in 5.0.
- `sudo certbot renew --dry-run` / `sudo certbot certificates` — confirm
  renewal automation (cert expires 14 Jan 2027).
- A **restore test** into a scratch database from the newest dump (F-5-07).
- `sudo docker ps` / container restart policy for the Postgres container.

## Questions / not settled

- Is `/downloads/` intentional to be live before any release exists? It
  returns 403 (empty) — harmless, but the `ro-release` upload path was not
  exercised (no CI run yet).
- The live nginx site matches `main` while `/opt/remote-orchestrator/src` is
  at `b7561d8` and `/opt/remote-orchestrator/deploy` is older: which run
  produced the live site is not recorded on the host (F-5-03).
- How the worker is meant to be enrolled on this host once `/setup` is done
  (F-5-06/H-5-02) — `ro-worker` is disabled/inactive, config absent.
