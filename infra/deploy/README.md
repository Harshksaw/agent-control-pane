# Deploying on a domain

Files for the deploy in
[`docs/superpowers/plans/2026-10-14-deploy-on-domain.md`](../../docs/superpowers/plans/2026-10-14-deploy-on-domain.md):
nginx in front of the control plane and the dashboard on one host name,
systemd units for all three processes, and a nightly database backup.
The plan's choices P1–P6 are the owner's; these files assume the proposed
answers and use `ro.example.com` where the host name goes.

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
sudo -E bash infra/deploy/install.sh deploy-access 'ssh-ed25519 AAAA… ci-deploy'   # once: CI deploys releases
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
(`RO_DEPLOY_REF=v1.2.3`), otherwise `0.0.0-dev+<commit>`. A healthy deploy
of a release writes it to `/opt/remote-orchestrator/DEPLOYED`.

## Deploys from CI (D-033)

After a final release is published, the release workflow's `deploy` job
runs `ssh ro-deploy@<host> v1.2.3`. `ro-deploy` has no password and is not
in `sudo`, `docker` or `adm`; its one key is forced to
`sudo -n /usr/local/sbin/ro-deploy "$SSH_ORIGINAL_COMMAND"`, and sudoers
lets it run that and nothing else. `ro-deploy` (root-owned, from this
directory) deploys only a version that is `vX.Y.Z`, equals
`/var/www/ro-downloads/LATEST`, is on `main`, and is not already in
`DEPLOYED`. It takes a backup, runs that release's own `install.sh update`,
and if that fails, deploys the version in `DEPLOYED` again. It never
restores the database. It logs to the CI job and the journal
(`journalctl -t ro-deploy`).

Set up once:

```sh
ssh-keygen -t ed25519 -N '' -C ci-deploy -f deploy-key
sudo RO_HOST=cockpit.harshsaw.ca bash infra/deploy/install.sh deploy-access "$(cat deploy-key.pub)"
gh secret set DEPLOY_SSH_KEY --env production < deploy-key && shred -u deploy-key
```

Until `DEPLOY_SSH_KEY` is set, the deploy job is skipped with a warning.
A deploy by hand is `sudo /usr/local/sbin/ro-deploy v1.2.3` (the same
checks), or `install.sh update` as before.

## Release downloads (D-020)

CI publishes release packages to `/downloads/` on this host
(`.github/workflows/release.yml`). nginx serves `/var/www/ro-downloads/`.
CI uploads as the `ro-release` account, whose only SSH key is forced to
`rrsync -wo -no-del /var/www/ro-downloads`: the key can write new files
there and do nothing else (no shell, no reads, no deletes, no `..`).
Checked on this host, 15 Oct.

```sh
sudo apt-get install -y rsync
sudo useradd --system --create-home --home-dir /var/lib/ro-release --shell /bin/sh ro-release
sudo install -d -o ro-release -g ro-release -m 0755 /var/www/ro-downloads
ssh-keygen -t ed25519 -N '' -f release-key       # private half → GitHub secret RELEASE_SSH_KEY
# /var/lib/ro-release/.ssh/authorized_keys (0600, owner ro-release):
command="/usr/bin/rrsync -wo -no-del /var/www/ro-downloads",restrict ssh-ed25519 AAAA… github-actions release upload
```

`RELEASE_SSH_KNOWN_HOSTS` is `<host> ` followed by the first two fields of
`/etc/ssh/ssh_host_ed25519_key.pub` (`ssh-keyscan` returned nothing here).

### Publishing a release by hand

Until the CI workflow can be pushed (it needs a token with `workflow`
scope), a release is built and published from this host:

```sh
scripts/release/build.sh v0.1.0 https://ro.example.com/downloads dist
scripts/release/smoke.sh v0.1.0 dist          # installs from a local server; checks a tampered tarball is refused
sudo -u ro-release cp -r dist/v0.1.0 /var/www/ro-downloads/
sudo -u ro-release cp dist/install.sh /var/www/ro-downloads/install.sh
echo v0.1.0 | sudo -u ro-release tee /var/www/ro-downloads/LATEST
```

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
   the dev `compose.yaml` sets no restart policy), create the role and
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
