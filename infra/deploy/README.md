# Deploying on a domain

Files for the deploy in
[`docs/superpowers/plans/2026-10-14-deploy-on-domain.md`](../../docs/superpowers/plans/2026-10-14-deploy-on-domain.md):
nginx in front of the control plane and the dashboard on one host name,
systemd units for all three processes, and a nightly database backup.
The plan's choices P1–P6 are the owner's; these files assume the proposed
answers and use `ro.example.com` where the host name goes.
[`containers.md`](containers.md) records every Docker container on the
VPS, including production's database.

```text
browser ─https─▶ nginx :443 ─┬─ /api/     ─▶ control plane 127.0.0.1:8180  (REST + terminal WebSocket)
ro-worker ─wss─▶             ├─ /worker/  ─▶ control plane 127.0.0.1:8180  (worker WebSocket)
                             └─ /         ─▶ Next.js       127.0.0.1:3000  (pages)
```

| File | Installs to |
|---|---|
| `nginx/ro.conf` | `/etc/nginx/sites-available/<host>`, linked into `sites-enabled` |
| `systemd/ro-control-plane.service` | `/etc/systemd/system/` |
| `systemd/ro-web.service` | `/etc/systemd/system/` |
| `systemd/ro-worker.service` | `/etc/systemd/system/` |
| `systemd/ro-backup.service`, `ro-backup.timer` | `/etc/systemd/system/` |
| `ro-backup.sh` | `/opt/remote-orchestrator/bin/` |
| `env/*.env.example` | `/etc/remote-orchestrator/*.env`, permissions below, edited |

## Rules these files keep

- **Only nginx listens publicly.** The control plane, the dashboard (`RO_WEB_HOST=127.0.0.1`)
  and PostgreSQL bind loopback.
- **nginx replaces `X-Forwarded-For`** with the real peer. The per-IP login
  and join limits trust the nearest non-loopback hop. Every `proxy_set_header`
  is at server level: nginx copies them into a location only if that location
  sets none of its own, so a single location-level `Upgrade` header would drop
  the replacement and pass a forged address through. `check.sh` refuses that.
- **`/api/` goes straight to the control plane**, not through Next's rewrite,
  which passes a client's `X-Forwarded-For` on unchanged.
- **A revoked worker stops**: `ro-worker` exits 3 and `RestartPreventExitStatus=3`
  keeps systemd from restarting it. `KillMode=process` leaves tmux, and the
  agent in it, running across worker restarts.
- **No setup token in the environment**: the control plane prints a one-time
  token at first start (`journalctl -u ro-control-plane`).

## Check

```sh
infra/deploy/check.sh
```

This tests the nginx site in a throwaway configuration (self-signed
certificate, loopback ports; the live nginx is untouched), verifies the
systemd units, syntax-checks the scripts, and runs installer regression
tests with Python 3. The tests use temporary files and fake host services.

## Install with the script

`install.sh` runs the steps below in three stages. It was used for the
first install at `cockpit.harshsaw.ca` (D-019) on 15 Oct.

```sh
export RO_HOST=cockpit.harshsaw.ca
sudo -E bash infra/deploy/install.sh app          # build, database, services, backups; no DNS needed
sudo -E bash infra/deploy/install.sh tls          # once DNS points here: certificate, nginx site, port 3000 closed
sudo -E bash infra/deploy/install.sh worker CODE  # after /setup and Add worker
sudo -E bash infra/deploy/install.sh update       # later: pull main, rebuild, migrate, restart
```

`app` creates its own database role and database (`ro_prod`) with a
generated password, written only to `/etc/remote-orchestrator/control-plane.env`
(0600, root). `tls` checks DNS at the zone's own name server and refuses an
AAAA record (this host serves IPv4 only). Each stage prints its checks.
If nginx rejects the new site, `tls` restores the previous configuration
and stops before changing firewall rules. Worker startup and restart
failures also fail their stage; an inactive worker stays stopped during
an update.

The build stamps its version: the release tag when `RO_DEPLOY_REF` is one
(`RO_DEPLOY_REF=v1.2.3`), otherwise `0.0.0-dev+<commit>`. It also stamps
the release the control plane offers workers (D-040): the newest final
release that is part of the commit, published under
`/var/www/ro-downloads/`, and not newer than `LATEST`. A healthy update
writes what runs to `/opt/remote-orchestrator/DEPLOYED` (one line: the
release tag, or the full commit) and `DEPLOYED_INFO` (`ref`, `commit`,
`version`, `worker_release`, `deployed_at`).

## Releases and deploys (D-036)

Releases are built, signed, published and deployed on this host; GitHub
Actions is not used. `infra/ci/install.sh` sets it up and
`infra/ci/README.md` describes it. In short: push a tag `vX.Y.Z` on a
commit in `main`. Once that commit's five checks are green, `ro-release`
builds and smoke-tests it, signs `SHA256SUMS`, publishes it under
`/var/www/ro-downloads/` (nginx serves it at `/downloads/`), moves
`install.sh` and then `LATEST`, and asks for the deploy. A root path unit
runs `ro-deploy` with the tag.

Between releases, every commit on `main` whose five checks are green is
deployed the same way (D-040): `ro-release` asks for the commit, and the
path unit runs `ro-deploy <full sha>`.

`ro-deploy` (root-owned, from this directory) deploys:

- a release `vX.Y.Z` that equals `/var/www/ro-downloads/LATEST`, is on
  `main`, and is not already in `DEPLOYED`. If the deployed commit already
  contains it (main went out first), that commit is built again instead,
  so workers are offered the release and the site never goes back;
- a full 40-hex commit that is the head of `origin/main` after a fetch,
  and contains what runs. Not the head (yet): nothing done (exit 76,
  "retry"), as for a failed fetch or backup or a held lock.
  Main deploys are off with `RO_DEPLOY_MAIN=off` in
  `/etc/remote-orchestrator/deploy.env`.

It takes a backup, runs that ref's own `install.sh update`, and if that
fails, deploys the ref in `DEPLOYED` again. It never restores the
database. It logs to the journal (`journalctl -t ro-deploy`). A deploy by
hand is `sudo /usr/local/sbin/ro-deploy v1.2.3` or
`sudo /usr/local/sbin/ro-deploy <full sha>` (the same checks), or
`install.sh update`, which takes the same lock (`/run/ro-deploy.lock`),
so it waits for a deploy ro-deploy is running and the reverse. By hand,
Ctrl-C does not stop a running `install.sh update` under ro-deploy (it
runs under `timeout`, in its own process group): ro-deploy lets that step
finish or time out (25 minutes), puts the previous deploy back if it
failed, and then exits. Before the update, Ctrl-C stops it with nothing
changed. After a
rollback to a ref from before D-040, `ro-deploy` puts its own copy back in
`/usr/local/sbin`, since that ref's would refuse commits.

A published version is never overwritten: bump the version instead.

### Installing a worker

The user guide is `docs/install.md`. In short, run this on the new machine,
as the user the agent should run as (not root):

```sh
curl -fsSL https://ro.example.com/downloads/install.sh | sh -s -- --code XXXX-XXXX
```

It installs `ro` and `ro-worker` into `~/.local/bin`, and `tmux` if it is
missing. It checks the agent's CLI and sign-in, joins with the code, starts
the `ro-worker` systemd user service, and waits until the worker has
registered. `install.sh` (and `LATEST`) can be republished without a new
version.

## Install by hand (after the auth stack has merged, D-014)

1. DNS A record for the host name to the VPS.
2. Database: make the PostgreSQL container come back after a reboot
   (`docker update --restart unless-stopped remote-orchestrator-postgres-1`;
   it predates the dev `compose.yaml`'s own project, `ro-dev`, and must never
   be recreated: see [`containers.md`](containers.md)), create the role and
   database, then `RO_DATABASE_URL=… /opt/remote-orchestrator/bin/control-plane migrate up`.
3. Build: `go build -o /opt/remote-orchestrator/bin/ ./cmd/...` from `go/`; check out
   the repository at `/opt/remote-orchestrator/src` and run
   `RO_CONTROL_PLANE_URL=http://127.0.0.1:8180 pnpm --filter web build` there.
4. Copy the env examples to `/etc/remote-orchestrator/` and fill them in.
   Keep `control-plane.env` owned by `root:root`, mode `0600` (it holds the
   database password). Set `web.env`, `worker.env`, and `backup.env` to
   `root:ubuntu`, mode `0640`, so enrollment as `ubuntu` can source the
   worker's environment, matching the scripted installation.
5. Install the units, `systemctl daemon-reload`, `systemctl enable --now ro-control-plane ro-web`.
6. nginx, certificate first: `sudo certbot certonly --nginx -d <host>` while
   the site is **not** yet installed. certbot's nginx plugin runs `nginx -t`,
   which fails on a site whose certificate files don't exist yet, and a
   failing config would take the other sites down with it on the next
   restart. Then replace `ro.example.com` in `nginx/ro.conf`, install and
   link it, and `sudo nginx -t && sudo systemctl reload nginx`.
7. Open `https://<host>`; it goes to `/setup`. Use the token from the journal.
8. Add worker on the dashboard, then on the worker machine, **as the user
   the service runs as and with the service's environment file** (so `join`
   writes the credential where the service reads it):
   `set -a; . /etc/remote-orchestrator/worker.env; set +a`, then the shown
   `ro-worker join …`. Then
   `systemctl enable --now ro-worker`. Stopping the service leaves tmux and the
   agent running (`KillMode=process`); `tmux kill-session -t ro-main` ends them.
9. `systemctl enable --now ro-backup.timer`; run `ro-backup.service` once and
   check the `.dump` file. Restore: `pg_restore -d <database> <file>`. A
   failed or tiny dump fails the unit and is never kept, and old dumps are
   removed only after a good one.
