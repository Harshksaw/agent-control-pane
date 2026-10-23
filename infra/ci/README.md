# CI, releases and deploys on this host

GitHub Actions is retired (D-036). GitHub is the git host and keeps pull
requests and branch protection; everything else runs here. Design:
`docs/superpowers/specs/2026-10-18-in-house-ci-design.md`.

| Unit | User | What it does |
|---|---|---|
| `ro-ci.service` | `ro-ci` | Checks the head of `main` and of every open pull request into `main`, one commit at a time, and posts the five statuses (Go, TypeScript, Python, Protocol, Generated code). A commit's own code runs as `ro-ci-run`, which has no token. |
| `ro-release.service` | `ro-release` | Releases each `v*` tag on `main` once its five checks are green: build, smoke test, sign, publish, then asks for the deploy. Between releases, asks for a deploy of the head of `main` once its five checks are green (D-040). |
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
`go/internal/worker/update/keys.go` before a release is cut. **Copy the key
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
when a tag is released.

A commit that failed to deploy is not tried again; the next commit on
`main` is. To deploy the head now (after a fix outside the repository, or
after switching back on): `sudo /usr/local/sbin/ro-deploy <full sha>`.

**Switch it off** in `/etc/remote-orchestrator/deploy.env`, read on every
deploy (no restart):

```sh
sudo sed -i 's/^RO_DEPLOY_MAIN=.*/RO_DEPLOY_MAIN=off/' /etc/remote-orchestrator/deploy.env
```

Each new head is then answered "skipped" in the journal. Releases still
deploy. `on` turns it back on from the next commit. To stop `ro-release`
asking at all, `sudo systemctl edit ro-release` and add
`Environment=RO_RELEASE_DEPLOY_MAIN=off` under `[Service]`.

## Cutting a release

```sh
git tag v1.2.3 && git push origin v1.2.3          # on a commit in main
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
