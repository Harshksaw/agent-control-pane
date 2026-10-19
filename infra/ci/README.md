# CI, releases and deploys on this host

GitHub Actions is retired (D-036). GitHub is the git host and keeps pull
requests and branch protection; everything else runs here. Design:
`docs/superpowers/specs/2026-10-18-in-house-ci-design.md`.

| Unit | User | What it does |
|---|---|---|
| `ro-ci.service` | `ro-ci` | Checks the head of `main` and of every open pull request into `main`, one commit at a time, and posts the five statuses (Go, TypeScript, Python, Protocol, Generated code). A commit's own code runs as `ro-ci-run`, which has no token. |
| `ro-release.service` | `ro-release` | Releases each `v*` tag on `main` once its five checks are green: build, smoke test, sign, publish, then asks for the deploy. |
| `ro-deploy-request.path` | root | Runs `ro-deploy` with the tag `ro-release` asked for. |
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

## Cutting a release

```sh
git tag v1.2.3 && git push origin v1.2.3          # on a commit in main
```

Tags go out in version order. A tag on a commit that was never checked
(not a head of `main` or a pull request since this CI started) waits: run
`ro-ci run <sha>` for it. A pre-release (`v1.2.3-rc1`) is published but
changes neither `install.sh` nor `LATEST` and is not deployed.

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
