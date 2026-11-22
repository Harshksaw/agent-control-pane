# CI, releases and deploys on this host

GitHub Actions is retired (D-036). GitHub is the git host and keeps pull
requests and branch protection; everything else runs here. Design:
`docs/superpowers/specs/2026-10-18-in-house-ci-design.md`.

| Unit | User | What it does |
|---|---|---|
| `ro-ci.service` | `ro-ci` | Checks the head of `main` and of every open pull request into `main`, one commit at a time, and posts the five statuses (Go, TypeScript, Python, Protocol, Generated code). TypeScript includes the dashboard's browser tests (`task test:web:ui`, D-059); Chromium is cached under `/var/lib/ro-ci-run/cache/ms-playwright`. A commit's own code runs as `ro-ci-run`, which has no token. |
| `ro-release.service` | `ro-release` | Releases each `v*` tag on `main` once its five checks are green: build, smoke test, sign, publish, then asks for the deploy. Tags the head of `main` for release itself when it changed what workers download (D-085). Between releases, asks for a deploy of the head of `main` once its five checks are green (D-040). |
| `ro-deploy-request.path` | root | Runs `ro-deploy` with the tag or commit `ro-release` asked for. |
| `ro-ci-postgres` (container) | | The tests' Postgres, 127.0.0.1:5434, data on tmpfs. Never the one with `ro_prod`. |

## Install, or update after a change here

From an up-to-date checkout of `main`, as root. The first run asks for the
GitHub token on stdin:

```sh
sudo RO_HOST=cockpit.harshsaw.ca bash infra/ci/install.sh
```

The token is fine-grained, for this repository only: Commit statuses read
and write; Contents, Pull requests and Metadata read. It lives in
`/etc/ro-ci/github-token` (`root:ro-gh`, 0640). To replace it, delete that
file and run the installer again.

The first run makes the release signing key, `/etc/ro-release/signing.key`
(`root:ro-release`, 0640), and prints its public half, which must be in
`go/internal/worker/update/keys.go` before a release is cut (this host's
key, made 28 Oct, is there). **Copy the key
off this host once**: if it is lost, a new key means every worker needs one
manual re-run of the installer.

## Day to day

```sh
journalctl -fu ro-ci -u ro-release              # what is being checked or released
sudo -u ro-ci /opt/ro-ci/bin/ro-ci logs <sha> [go|typescript|python|protocol|codegen]
sudo -u ro-ci /opt/ro-ci/bin/ro-ci run <sha> [<pr>]   # check a commit again (a flaky test)
```

Logs are kept 14 days under `/var/lib/ro-ci/logs/<sha>/`. A check has 20
minutes. A newer push to a pull request stops the run for the older one.

## Deploying `main` (D-040)

Every commit on `main` goes to production once its five checks are green;
nothing to do by hand. `ro-release` looks at the head of `main` whenever no
tag is ready, and asks root to deploy it. Root's `ro-deploy` deploys a
commit only if it is still the head of `main` and what runs is part of it,
with the same lock, backup and rollback as a release. When `main` moves on
during the checks, only the newest head deploys. A red head is never
deployed; re-running its checks (`ro-ci run <sha>`) and turning them green
deploys it.

```sh
journalctl -fu ro-release                          # "deploying main", "deployed main"
journalctl -t ro-deploy                            # the deploy itself
cat /opt/remote-orchestrator/DEPLOYED_INFO         # what runs: ref, commit, version, worker_release
sudo cat /var/lib/ro-release/logs/main-deploy      # the last head asked for, and the answer
```

A build of `main` is `0.0.0-dev+<commit>`; workers stay on the newest
release it contains, which the control plane offers them, and move only
when a tag is released. A head that changed worker code is tagged and
released instead (D-085, below).

What happens to a head that does not go out:

| Root's answer | Means | Then |
|---|---|---|
| `retry` | Nothing changed: the fetch or the backup failed, a deploy by hand held the lock, or root did not see the commit as the head yet | Asked for again after 1, 2, 4, 8, 15 min; after 6 asks, `gave-up` |
| `failed` | The update failed, and the previous deploy was put back | Not tried again; the next commit on `main` is |
| no answer in 150 min | The deploy service hung or was killed | Asked once more, then `timeout` |
| `skipped` | Main deploys are off on this host | Not asked for again |

To deploy the head now (after a fix outside the repository, after
`gave-up`, or after switching back on): `sudo /usr/local/sbin/ro-deploy
<full sha>`.

Time limits: `ro-deploy` gives the lock 10 minutes, the fetch 5, the
backup 20 and each `install.sh update` 25 (a rollback is a second one); a
step that runs over is ended and the previous deploy put back. The
service's own limit (100 minutes, then 30 to stop) is never what ends a
deploy, and if it ever is, `ro-deploy` still puts the previous deploy
back. Limits that would not fit the service's are refused. If root cannot
write its answer, `ro-deploy-request.service` fails with an ERROR in
`journalctl -u ro-deploy-request` (ro-release only sees no answer). `ro-release` waits 150 minutes for an answer. A deploy by hand,
`ro-deploy` or `install.sh update`, takes the same lock (`/run/ro-deploy.lock`).

**Switch it off** in `/etc/remote-orchestrator/deploy.env`, read on every
deploy (no restart):

```sh
sudo sed -i 's/^RO_DEPLOY_MAIN=.*/RO_DEPLOY_MAIN=off/' /etc/remote-orchestrator/deploy.env
```

Each new head is then answered "skipped" in the journal. Releases still
deploy. `on` turns it back on from the next commit. To stop `ro-release`
asking at all, `sudo systemctl edit ro-release` and add
`Environment=RO_RELEASE_DEPLOY_MAIN=off` under `[Service]`.

### First install: checklist

The first deploy after `install.sh` takes production from what runs now
(v0.3.0, 17 Oct) straight to the head of `main`, migrations included.

1. Check the backups work before turning anything on:
   `sudo systemctl start ro-backup.service && sudo ls -lt /var/backups/remote-orchestrator/ | head -3`
   (`~ubuntu/backups/remote-orchestrator/` before `install.sh users`, CB6)
   (a fresh `.dump` of a sensible size). `ro-deploy` takes another one
   first, and refuses to deploy if that fails.
2. To control when the jump happens, put `RO_DEPLOY_MAIN=off` in
   `/etc/remote-orchestrator/deploy.env` before running `install.sh`, then
   deploy by hand when ready: `sudo /usr/local/sbin/ro-deploy <head sha>`.
   Set it back to `on` afterwards.
3. Watch the first one: `journalctl -fu ro-release -t ro-deploy`. It ends
   with "deployed <sha>" or "back on <ref>".
4. Check `cat /opt/remote-orchestrator/DEPLOYED_INFO`, sign in at the
   dashboard, and check a worker reconnects.
5. If it went wrong: switch it off (below). `ro-deploy` has already put the
   previous ref back; the database keeps the new migrations (restore the
   backup by hand only if needed: `infra/deploy/README.md`).

### Left over from D-033

D-033's SSH deploy was never set up, but this host has a `ro-deploy`
system user (uid 995) from that time. `infra/ci/install.sh` no longer
trusts `/var/lib/ro-deploy` (it is made afresh, root-owned). Remove the
rest by hand, checking each first:

```sh
getent passwd ro-deploy                       # the user, and its home
sudo ls -l /etc/sudoers.d/                    # a D-033 rule naming ro-deploy?
sudo cat ~ro-deploy/.ssh/authorized_keys      # its forced-command key, if any
sudo find / -xdev -user ro-deploy 2>/dev/null # anything else it owns
sudo rm -f /etc/sudoers.d/<the ro-deploy rule> && sudo visudo -c
sudo userdel -r ro-deploy                     # the user, its home and key
```

## Cutting a release

Releases cut themselves (D-085). When the head of `main` is green on all
five checks and changed something a worker downloads since the newest
final release on `main`, `ro-release` pushes the next patch tag on it
(`v0.8.0` → `v0.8.1`), then releases that tag like any other. "Something a
worker downloads" is `go/` (the `ro` and `ro-worker` binaries), `protocol/`,
`scripts/install.sh` and `scripts/release/`, less what neither binary
builds from: the control plane, CI, `ro-release-sign`, tests and
`testdata` (`ci.WorkerFacing`; a Go test fails if a worker package is ever
left out). A head that changed only the dashboard, docs, infra or the
control plane deploys as a commit (below) and cuts no release.

It never moves or deletes a tag, and it waits while any tag is unreleased.
The number follows the highest version on `main`; the changes are counted
from the newest release that went out, so a worker change whose release
failed is picked up by the next tag. It needs a final release on `main` to
count from, so the first is tagged by hand, and it stops while the newest
version on `main` is a pre-release (`v1.3.0-rc1`): the next one is by hand.
A minor or major version is always by hand, **on the head of `main`** (a
tag on an older commit than a newer release would put older code out
under a higher number):

```sh
git fetch origin && git tag -a v1.3.0 -m v1.3.0 origin/main && git push origin v1.3.0
```

**Setup, once.** The installer makes `/etc/ro-release/deploy-key`
(`root:ro-release`, 0640) and prints its public half. On GitHub: the
repository's Settings, Deploy keys, Add deploy key, paste it, and tick
"Allow write access". A deploy key belongs to this repository only and
cannot get past `main`'s branch protection, so the most it can do is push a
tag or a branch; the CI token stays read-only. The push checks GitHub's
host against `/etc/ro-release/github_known_hosts`, which the installer
reads from `https://api.github.com/meta`. Until the key is added, each push
fails with a warning in `journalctl -u ro-release` and is tried again every
15 minutes, and the head still deploys as a commit.

**Switch it off:** `sudo systemctl edit ro-release`, add
`Environment=RO_RELEASE_AUTO_TAG=off` under `[Service]`. Without a deploy
key it is off by itself.

```sh
journalctl -u ro-release | grep 'auto release'    # tagged, or why not
```

Tags go out in version order. A tag on a commit that was never checked
(not a head of `main` or a pull request since this CI started) waits: run
`ro-ci run <sha>` for it. A pre-release (`v1.2.3-rc1`) is published but
changes neither `install.sh` nor `LATEST` and is not deployed.

If `main` already went out past the tagged commit, the release does not
take the site back: the deployed commit is built again, so the control
plane offers workers the new release.

```sh
journalctl -fu ro-release                          # the release
sudo cat /var/lib/ro-release/logs/v1.2.3.log       # its full log
journalctl -t ro-deploy                            # the deploy
```

A release that fails is marked and not tried again until:

```sh
sudo -u ro-release env RO_CI_LOG_DIR=/var/lib/ro-release/logs RO_CI_MIRROR=/var/lib/ro-release/repo.git \
  /opt/ro-ci/bin/ro-ci release-retry v1.2.3
```

A release that published and then failed (the deploy, say) picks up where
it stopped: the published files are checked against their signature and
sums, never rebuilt or replaced.
