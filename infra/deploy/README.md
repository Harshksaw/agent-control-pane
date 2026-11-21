# Deploying on a domain

Files for the deploy in
[`docs/superpowers/plans/2026-10-14-deploy-on-domain.md`](../../docs/superpowers/plans/2026-10-14-deploy-on-domain.md):
nginx in front of the control plane and the dashboard on one host name,
systemd units for the control plane and the dashboard, each under its own
user, and a nightly database backup.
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
| `systemd/ro-backup.service`, `ro-backup.timer` | `/etc/systemd/system/` |
| `ro-backup.sh` | `/opt/remote-orchestrator/bin/` |
| `env/*.env.example` | `/etc/remote-orchestrator/*.env`, `0600 root`, edited |
| nvm's `node` | `/opt/remote-orchestrator/node/bin/node`, copied at each build |
| `systemd/ro-web-standalone.conf` | `/etc/systemd/system/ro-web.service.d/standalone.conf`, once `build-user` has run (D-083) |
| nvm's corepack (`pnpm`) | `/opt/remote-orchestrator/node/lib/corepack`, once `build-user` has run |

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
- **A body is 1 MiB at most, except the context slot's upload** (D-069):
  `POST /api/v1/workers/{id}/context` may carry 51 MiB, streamed to the
  control plane unbuffered, which caps a file at 50 MiB and refuses before
  reading any of it. That one regex location sets no header of its own.
  `TestUploadThroughNginx` (`go/internal/controlplane/api`) runs this file in a
  throwaway nginx, as `check.sh` does, and checks it: a 50 MiB file arrives
  unchanged over HTTP/2 and HTTP/1.1, a refusal arrives as the control plane's
  answer, every other route still answers 2 MiB with nginx's 413, and the
  access log keeps no folder or file name. The route's query carries both, so
  its location logs `ro_no_query` (`$uri`, not the request line) instead of
  nginx's default format; Better Stack's traffic log does not see uploads,
  which the control plane's metrics count (D-071).
- **Each service has its own user** (CB6, D-061): `ro-control-plane`,
  `ro-web` and `ro-backup`, system users with no login and no home, in none
  of `sudo`, `docker` or `adm`. The units sandbox them (`ProtectSystem=strict`,
  `ProtectHome`, no capabilities): only `ro-backup` writes, to
  `/var/backups/remote-orchestrator`. `ubuntu` keeps `sudo` for the owner
  and builds (the checkout uses its GitHub sign-in); nothing runs as it.
- **Backups read, nothing more**: `ro-backup` dumps over TCP as the role
  `ro_backup`, which may read `ro_prod` only, with `pg_dump` 17 from
  PostgreSQL's apt repository; no `docker exec`.
- **A worker on this host is an ordinary worker**: the worker's root
  installer runs the agent as `ro-agent`, with `ro-run` for supervised runs
  (`install.sh worker CODE`), never as `ubuntu`.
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
sudo -E bash infra/deploy/install.sh users        # once, on a host installed before CB6
```

`app` creates its own database role and database (`ro_prod`) with a
generated password, written only to `/etc/remote-orchestrator/control-plane.env`
(0600, root), then the service users, the backup role and the units, as
`users` does. `tls` checks DNS at the zone's own name server and refuses an
AAAA record (this host serves IPv4 only). Each stage prints its checks.
If nginx rejects the new site, `tls` restores the previous configuration
and stops before changing firewall rules. Worker startup and restart
failures also fail their stage; an inactive worker stays stopped during
an update.

**A deploy never changes nginx.** When `nginx/ro.conf` changes, the owner
applies it by running `tls` again, **after the commit is deployed**: `tls`
installs the copy under `/opt/remote-orchestrator/deploy/`, which only a
deploy refreshes, so run before one it reinstalls the old site. It skips a
certificate that exists, checks DNS again, keeps a copy of the live site,
installs the new one, puts the copy back if `nginx -t` fails, and reloads
nginx gracefully. The context slot's location must be live before its
browser section ships (C6); until then an upload over 1 MiB gets nginx's 413.

```sh
cat /opt/remote-orchestrator/DEPLOYED          # the merged commit, or a release that holds it
sudo RO_HOST=cockpit.harshsaw.ca bash /opt/remote-orchestrator/deploy/install.sh tls
head -c 2097152 /dev/zero | curl -s -o /dev/null -w '%{http_code}\n' -X POST --data-binary @- \
  https://cockpit.harshsaw.ca/api/v1/workers/x/context   # 401 or 403: past nginx; 413 means the old site
```

The build stamps its version: the release tag when `RO_DEPLOY_REF` is one
(`RO_DEPLOY_REF=v1.2.3`), otherwise `0.0.0-dev+<commit>`. It also stamps
the release the control plane offers workers (D-040): the newest final
release that is part of the commit, published under
`/var/www/ro-downloads/`, and not newer than `LATEST`. A healthy update
writes what runs to `/opt/remote-orchestrator/DEPLOYED` (one line: the
release tag, or the full commit) and `DEPLOYED_INFO` (`ref`, `commit`,
`version`, `worker_release`, `deployed_at`).

### Moving an install from before CB6 (owner)

Until this runs, the services stay as `ubuntu`: `update`, and so every
automatic deploy, leaves the installed units alone and says so. Run it once
a commit with CB6 is deployed (it needs that build's `node` copy):

```sh
sudo RO_HOST=cockpit.harshsaw.ca bash /opt/remote-orchestrator/deploy/install.sh users
```

It takes the deploy lock, then:

1. creates `ro-control-plane`, `ro-web` and `ro-backup`, and fails if any
   is in a group that reaches root;
2. installs `postgresql-client-17` from apt.postgresql.org (a new apt
   source, `/etc/apt/sources.list.d/pgdg.list`);
3. rotates the cluster superuser `ro`'s password, once, to a random one in
   `/etc/remote-orchestrator/postgres-superuser.env` (0600 root). The old
   one is in `/tmp/opencode/ro-fresh/.env`, which every user here can read.
   Anything that logs in as `ro` with a password needs the new one;
   `docker exec … psql -U ro` needs none;
4. keeps a copy of the units, `web.env` and `backup.env` in
   `/etc/remote-orchestrator/before-service-users/`;
5. creates the role `ro_backup` (read only, `ro_prod` only) and rewrites
   `backup.env` for it; copies the dumps from `~ubuntu/backups/remote-orchestrator`
   to `/var/backups/remote-orchestrator` (the old ones stay until you remove
   them);
6. makes every environment file `0600 root`, and points `web.env`'s `PATH`
   at the deploy's `node`;
7. installs the units, restarts the control plane and the dashboard, checks
   `/api/v1/workers` (401) and `/login` (200), and runs a backup as
   `ro-backup`. If any of that fails it puts step 4's copies back and the
   services run as `ubuntu` again;
8. removes a stopped `ro-worker.service` (a worker as `ubuntu`), and prints
   who runs what.

Then sign in at the dashboard and check a worker reconnects. Running it
again is safe: it keeps the superuser's password and gives `ro_backup` a
new one. To go back later: `sudo RO_HOST=… bash /opt/remote-orchestrator/deploy/install.sh users-undo`
(the users, the role and the new backup directory stay). Once moved, don't
deploy a ref from before CB6 by hand: its units would run the dashboard
through nvm's `pnpm`, which `web.env` no longer names, and `ro-deploy`
would put the current ref back.

### Building as `ro-build` (owner, D-083)

Until this runs, production is built as `ubuntu`, which has passwordless
sudo and docker, so any install script in the dependency tree runs as root
in effect. Run it once the services have their own users (the stage above):

```sh
sudo RO_HOST=cockpit.harshsaw.ca bash /opt/remote-orchestrator/deploy/install.sh build-user
```

It takes the deploy lock, then:

1. creates `ro-build`: a system user with no login, home
   `/var/lib/ro-build` (its Go and pnpm caches), and fails if it is in a
   group that reaches root;
2. writes `/etc/remote-orchestrator/build-user`. From then on, `update`
   (and so every automatic deploy) builds this way;
3. deploys what runs now (`/opt/remote-orchestrator/DEPLOYED`) built by
   `ro-build`:
   - `ubuntu` fetches as before; `git archive` of the commit goes into
     `/var/lib/ro-build/work/<commit>`, written by `ro-build`;
   - `ro-build` runs `go build` and `pnpm install`/`next build` there, in a
     transient unit: no new privileges, the system read only but its home,
     its own `/tmp`; no process of it outlives the build;
   - root installs the binaries root-owned (0755) into
     `/opt/remote-orchestrator/bin`, and the dashboard's standalone server
     into `/opt/remote-orchestrator/web/<commit>`, root-owned, with
     `web/current` pointing at it. It refuses a link among the binaries
     or one out of the dashboard's tree. The newest three dashboards are
     kept;
   - `ro-web` runs `node apps/web/server.js` from `web/current` (a unit
     drop-in), and migrations run as `ro-control-plane`, not root.
4. If that deploy fails, it removes the file, builds as `ubuntu` and
   deploys again, and exits non-zero.

The first build downloads the Go toolchain, modules and the pnpm store
afresh into `ro-build`'s home (a few minutes); later ones are cached.

Then check: the dashboard signs in; `stat -c '%U %a %n' /opt/remote-orchestrator/bin/* /opt/remote-orchestrator/web/current/apps/web/server.js`
shows `root`; `systemctl show -p WorkingDirectory ro-web` names
`web/current`. To go back: `sudo rm /etc/remote-orchestrator/build-user`,
then `sudo RO_HOST=… bash /opt/remote-orchestrator/deploy/install.sh update`
(it removes the drop-in and builds as `ubuntu`; `bin/` goes back to
`ubuntu`). `ro-build` and its home stay.

What it does not fix: a poisoned dependency still poisons the binaries and
the dashboard, which run as their service users; this closes the path from
the build to root, not into the app. `ubuntu` keeps its sudo.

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

The user guide is `docs/install.md`. On this host, `install.sh worker CODE`
runs the installer below as root, which sets up `ro-agent` and `ro-run`. In
short, run this on the new machine, as the user the agent should run as
(not root), or as root to have it set that user up:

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
4. Users: `useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin`
   for `ro-control-plane`, `ro-web` and `ro-backup`. Copy nvm's `node` to
   `/opt/remote-orchestrator/node/bin/node`. Copy the env examples to
   `/etc/remote-orchestrator/` (directory `0750 root:root`, files `0600
   root:root`; systemd reads them) and fill them in. For `backup.env`,
   create the role `ro_backup` as `install.sh`'s `backup_role` does, install
   `postgresql-client-17`, and make `/var/backups/remote-orchestrator`
   (`0700 ro-backup`).
5. Install the units, `systemctl daemon-reload`, `systemctl enable --now ro-control-plane ro-web`,
   and `touch /etc/remote-orchestrator/service-users` so `update` keeps
   installing them.
6. nginx, certificate first: `sudo certbot certonly --nginx -d <host>` while
   the site is **not** yet installed. certbot's nginx plugin runs `nginx -t`,
   which fails on a site whose certificate files don't exist yet, and a
   failing config would take the other sites down with it on the next
   restart. Then replace `ro.example.com` in `nginx/ro.conf`, install and
   link it, and `sudo nginx -t && sudo systemctl reload nginx`.
7. Open `https://<host>`; it goes to `/setup`. Use the token from the journal.
8. Add worker on the dashboard, then, as root on the worker machine, the
   shown `curl … | sh` command: it sets up `ro-agent` and `ro-run` and
   starts the worker as `ro-agent`'s user service (`docs/install.md`).
9. `systemctl enable --now ro-backup.timer`; run `ro-backup.service` once and
   check the `.dump` file in `/var/backups/remote-orchestrator`. Restore:
   `pg_restore -d <database> <file>`. A failed or tiny dump fails the unit
   and is never kept, and old dumps are removed only after a good one.
