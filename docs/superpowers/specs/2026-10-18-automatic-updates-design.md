# Automatic updates: production deploy and worker self-update

> **Superseded in part by D-036 (18 Oct):** GitHub Actions is retired. Releases are
> built, signed, published and deployed on the VPS (`infra/ci/`, spec
> `2026-10-18-in-house-ci-design.md`) with a signing key made there. The deploy
> over SSH below (`ro-deploy` user, forced key, `deploy-access`) was never set
> up and is removed; `ro-deploy` itself stays. Workers updating themselves is
> unchanged.

**Status:** Approved by the owner (D-033)
**Date:** 2026-10-18

## 1. Goal

Pushing a release tag is the only step. When `v1.2.3` is tagged on `main`:

1. CI builds, signs and publishes the packages (as today, plus a signature).
2. CI deploys that tag to production over SSH.
3. Production restarts, so every worker reconnects. The control plane's
   welcome now says `server_version: v1.2.3`.
4. Each worker older than that downloads `v1.2.3`, checks the signature,
   replaces its own binary and restarts. tmux, and the agent in it, keep
   running.

Nobody re-runs `install.sh` or `infra/deploy/install.sh update` by hand.

```
git push origin v1.2.3
      │
      ▼
 release.yml ── build ── smoke ── publish (sign SHA256SUMS, rsync, LATEST)
                                      │
                                      ▼
                                   deploy ──ssh──▶ ro-deploy (forced command)
                                                    │ backup, update, health
                                                    ▼
                                            control plane restarts
                                                    │ workers reconnect
                                                    ▼
                                   WorkerWelcome{server_version: v1.2.3}
                                                    │
                                                    ▼
                    ro-worker: newer + final + signed ─▶ swap binary, re-exec
```

## 2. Choices (owner, 18 Oct)

| Question | Choice | Instead of |
|---|---|---|
| How production deploys | CI pushes over SSH after publishing | a timer on the server that polls `LATEST` |
| How a worker trusts an update | ed25519-signed `SHA256SUMS`, public key built into `ro-worker` | checksums over HTTPS only |
| When a worker updates | automatically, unless a supervised run is active; `RO_AUTO_UPDATE=off` opts out | idle only, or a dashboard button |

## 3. Production deploy from CI

### 3.1 Server side

- A new system user **`ro-deploy`**: no password, no shell login, not in
  `sudo`, `docker` or `adm`.
- Its one SSH key is restricted in `~ro-deploy/.ssh/authorized_keys`:
  `restrict,command="sudo /usr/local/sbin/ro-deploy" ssh-ed25519 …`.
  Whatever command the client asks for, this runs; the requested tag
  arrives in `SSH_ORIGINAL_COMMAND`, which the forced command passes as
  `ro-deploy`'s one argument (`sudo` would drop it from the environment):
  `command="sudo -n /usr/local/sbin/ro-deploy \"$SSH_ORIGINAL_COMMAND\""`.
- `/etc/sudoers.d/ro-deploy`:
  `ro-deploy ALL=(root) NOPASSWD: /usr/local/sbin/ro-deploy` and nothing
  else.
- **`/usr/local/sbin/ro-deploy`** (root-owned, 0755, installed by the
  deploy script's `update` and `app` stages from `infra/deploy/ro-deploy`):
  1. Reads the tag from its argument. Refuses anything that is not
     `vMAJOR.MINOR.PATCH` (no pre-release suffix).
  2. Refuses unless the tag equals `/var/www/ro-downloads/LATEST`: only a
     published final release can be deployed, and never an older one.
  3. Refuses unless `git merge-base --is-ancestor <tag> origin/main` in
     `/opt/remote-orchestrator/src` after a fetch.
  4. Takes `flock /run/ro-deploy.lock`, so two deploys never overlap.
  5. Does nothing (exit 0) if `/opt/remote-orchestrator/DEPLOYED` already
     names this tag, so re-running the job is safe.
  6. Takes a backup (`systemctl start ro-backup.service`; a failed backup
     fails the deploy).
  7. Runs `RO_DEPLOY_REF=<tag> infra/deploy/install.sh update`.
  8. On success writes the tag to `DEPLOYED`. On failure (build, migration
     or health check), redeploys the tag in `DEPLOYED` the same way and
     exits non-zero, so the CI job fails. The database is never restored
     automatically: migrations are additive, so the previous code runs on
     the new schema. Restoring the backup stays a manual step.
  9. Logs to the journal (`systemd-cat -t ro-deploy`) and to stdout, which
     CI shows.
- The deploy build stamps its version (closes review F-31):
  `fetch_and_build` passes `-ldflags "-X …/version.Version=<tag> -X
  …/version.Commit=<sha>"` when the ref is a tag, and
  `0.0.0-dev+<sha>` otherwise. The control plane's `server_version` is
  then the deployed tag.

### 3.2 CI side

A third job in `.github/workflows/release.yml`:

```yaml
deploy:
  needs: publish
  if: github.event_name == 'push' && !contains(github.ref_name, '-')
  environment: production
  steps: ssh -i key ro-deploy@$HOST "$VERSION"
```

- Runs after `publish`, so the packages a worker will ask for exist before
  the control plane announces the new version.
- Only on a tag push of a final release. A manual run never deploys.
- Secrets in the new `production` environment: `DEPLOY_SSH_KEY`. The
  known-hosts secret and `RELEASE_SSH_HOST` are reused. Required reviewers
  can be added to `production` later to make a deploy wait for a click.

### 3.3 What GitHub can do with the key

Run `ro-deploy` with a tag. That deploys a final release that is already
published, is on `main`, and is the newest. It cannot run other commands,
pick a branch, or roll back to an old version. Anyone who can push a tag
to `main` can already publish packages that every new machine installs,
so this adds no new class of access.

## 4. Signed releases

- A release signing key: **ed25519**, from Go's standard library (no new
  dependency).
- `go/cmd/ro-release-sign` (run with `go run`; not in the release
  packages):
  - `keygen` prints a new private key (base64 seed) and its public key.
  - `sign <version> <SHA256SUMS>` writes `SHA256SUMS.sig`: the base64
    signature over `"ro-release-v1\n" + version + "\n" + <SHA256SUMS bytes>`.
    Binding the version means a signed list for one version cannot be
    served as another.
- The private key is the secret `RELEASE_SIGNING_KEY` in the `downloads`
  environment. The `publish` job signs before uploading. The build job
  never sees it.
- The public key is committed in `go/internal/worker/update/keys.go` as a
  list, so a new key can be added a release before the old one is
  dropped.
- `install.sh` keeps checking `SHA256SUMS` only; POSIX sh has no portable
  ed25519 tool (macOS's LibreSSL lacks it). The first install trusts HTTPS,
  as today; every update after that is signature-checked.

## 5. Worker self-update

### 5.1 When

On every `WorkerWelcome`, the worker compares `server_version` with its own
`version.Version`. It updates when **all** hold:

- both parse as semver, and the server's is a final release (no suffix)
  and strictly newer. A worker never downgrades;
- its own version is not a dev build (`0.0.0-dev…`): `task dev` and
  tests never update themselves;
- `RO_AUTO_UPDATE` is not `off`;
- the binary's directory is writable by the worker's user (§5.4);
- no supervised execution is active on this worker. If one is, it checks
  again when the execution ends;
- the version is not in the state file's `failed` list (§5.3).

The control plane restarts on every deploy, so every connected worker
reconnects and gets the new `server_version` within seconds. No new
protocol field is needed: `server_version` has been in `WorkerWelcome`
since v1. A worker that was offline catches up on its next connect.

**Changed by D-040 (22 Oct):** production now also runs builds of `main`
(`0.0.0-dev+<sha>`), so the release offered is no longer the control
plane's own version. The welcome carries `worker_release` (field 6,
feature `worker_release`): the newest published final release in the
deployed code, stamped at build time. A worker compares that, by the rules
above, and falls back to `server_version` only when the feature is not
listed. See §6.4 of `2026-10-18-in-house-ci-design.md`.

### 5.2 How

New package `go/internal/worker/update`:

1. **Download** from `<download base>/<version>/`:
   `SHA256SUMS`, `SHA256SUMS.sig`, then
   `remote-orchestrator_<version>_<os>_<arch>.tar.gz`. The download base is
   `RO_DOWNLOAD_URL` if set, else the server URL in the credential plus
   `/downloads`. HTTPS only, except to loopback (tests).
2. **Verify** the signature against the built-in keys, then the tarball's
   sha256 against its line in `SHA256SUMS`. Any mismatch: log, give up on
   this version until the next restart, keep running.
3. **Stage** `ro-worker` and `ro` from the tarball into the binary's own
   directory as `.ro-worker.new` / `.ro.new` (same filesystem, so the swap
   is an atomic rename).
4. **Pre-flight:** run `.ro-worker.new version`; it must exit 0 and print
   the expected version. This catches a wrong architecture or a broken
   file before anything is replaced.
5. **Swap:** copy the running binary to `ro-worker.prev`, write the state
   file (`pending`), then `rename(.ro-worker.new, ro-worker)` and the same
   for `ro`. Linux and macOS both allow replacing a running executable
   this way.
6. **Restart:** close the connection with a normal close frame (as on any
   clean stop), then `syscall.Exec` the binary path with the
   same arguments and environment. The PID stays the same, so systemd, a
   `nohup` shell or a terminal all keep tracking it. tmux and the agent
   are untouched (`KillMode=process`, and the worker never kills its tmux
   session on exit). Viewers see the stream drop and reconnect, as on any
   worker restart.

Steps 1–4 run in the background; the worker keeps streaming until the
swap.

### 5.3 State and rollback

`$RO_WORKER_STATE_DIR/update.json`:

```json
{"status": "pending", "from": "v0.4.0", "to": "v0.4.1", "attempts": 1,
 "at": "2026-10-20T10:00:00Z", "failed": ["v0.4.1-bad"]}
```

- On start, a worker that finds `pending` for its own version counts an
  attempt. When it registers with the control plane, it sets `done` and
  logs `updated from vA to vB`.
- If it finds `pending` with 3 attempts and still has not registered
  (it crashed, or could not complete a handshake, three times), it
  renames `ro-worker.prev` back over `ro-worker`, adds the version to
  `failed`, and re-execs the old binary. systemd's `Restart=on-failure`
  supplies the retries; a worker run by hand that crashes simply stops,
  and the next start rolls back.
- A version in `failed` is never retried automatically. A manual
  `install.sh` run clears the list.
- `ro-worker.prev` is kept for one manual rollback:
  `ro-worker rollback` swaps it back and records the current version as
  failed.

### 5.4 Where the binary lives

- A user install puts the binaries in `~/.local/bin`, which the worker can
  write. Those workers update with no change.
- **A root install (#61) already does the same:** run as root, `install.sh`
  creates `ro-agent` and runs itself again as that user *before* installing
  anything, so the binaries land in `~ro-agent/.local/bin`, owned by
  `ro-agent`. Nothing root runs points at them. (Checked while building
  this; an earlier draft of this section said otherwise.)
- With `RO_ALLOW_ROOT=1` the worker runs as root from `/usr/local/bin` and
  can replace its own binary.
- A worker whose directory is not writable logs once per connection
  `auto-update unavailable: <dir> is not writable; re-run install.sh` and
  keeps running. The dashboard's "out of date" marker (U17) shows it.

### 5.5 Configuration

| Variable | Default | Meaning |
|---|---|---|
| `RO_AUTO_UPDATE` | `on` | `off` turns self-update off on this machine |
| `RO_DOWNLOAD_URL` | server URL + `/downloads` | where packages come from; `install.sh` writes it into `worker.env` |

### 5.6 What the control plane records

When a worker connects with a `worker_version` different from the one
stored for it, the control plane appends a ledger event
`worker.version_changed` (`from`, `to`). No new table or column:
`workers.worker_version` already exists. The dashboard can show the event
in the worker's activity.

## 6. Rollout

- The release that contains the updater (planned **v0.4.0**) is the last
  one a worker needs by hand: workers on v0.3.0 or older have no updater,
  so each is re-run once with the install command. Root installs also
  move their binaries then (§5.4).
- Production gets automatic deploys once `ro-deploy` and its key are set
  up (task D3). Until then, deploy by hand as now.

## 7. Tasks

Claude Code does all of these except U17 (Gemini or Codex). One PR per
group.

**Deploy (PR 1)**
- [x] D1 The deploy build stamps the version from the tag (F-31).
- [x] D2 `infra/deploy/ro-deploy`: tag checks, lock, idempotence, backup,
      update, health, redeploy of `DEPLOYED` on failure; installed by the
      `app` and `update` stages. Tests for the tag checks with a fake
      `git` and `install.sh`.
- [x] D3 A `deploy-access` stage that creates `ro-deploy`, its sudoers
      file and a forced-command `authorized_keys` from a public key given
      on the command line. The owner runs it once and puts the private key
      in the `production` environment.
- [x] D4 `release.yml` `deploy` job (final tags only, `production`
      environment).

**Signing (PR 2)**
- [x] S1 `go/cmd/ro-release-sign` (keygen, sign, verify) with tests; the
      `publish` job signs `SHA256SUMS` and verifies it against the built-in
      key; the served `.sig` is checked after upload.
- [x] S2 Generate the key, store `RELEASE_SIGNING_KEY` (environment
      `downloads`), commit the public key in `keys.go`.

**Worker (PR 3)**
- [x] W1 `internal/worker/update`: semver compare, download, verify,
      stage, pre-flight, swap, state file, rollback. Tests against an
      `httptest` server with a test key: good update, bad signature, bad
      checksum, wrong version from pre-flight, downgrade refused, dev build
      refused, unwritable directory, rollback after three attempts.
- [x] W2 Daemon wiring: `OnWelcome` starts a check; defer while an
      execution is active; `daemon.Run` returns `ErrRestartForUpdate`;
      `main` re-execs. `RO_AUTO_UPDATE`, `RO_DOWNLOAD_URL`;
      `ro-worker rollback`.
- [x] W3 `install.sh`: `RO_DOWNLOAD_URL` in `worker.env`; a re-run
      clears `update.json` (and so `failed`). Root installs needed no
      change (§5.4).
- [ ] W4 Control plane: `worker.version_changed` event on connect;
      `naming.md` lists it. (Its own PR: `UpsertWorker` must return the
      previous version in both stores.)
- [x] W5 E2E (`internal/e2e/update_test.go`, in one process): a `v0.0.1`
      worker connects to a control plane announcing `v0.0.2`, updates from
      a locally served signed release, and reconnects as `v0.0.2` with the
      same terminal session. The `syscall.Exec` itself is not covered.

**UI (Gemini or Codex)**
- U17 (spec 2026-10-18 dashboard §11) already shows workers out of date.
  With this design it can read the control plane's own version instead
  of `/downloads/LATEST`; a worker that stays behind for more than a few
  minutes is one that cannot update (§5.4) or opted out.

## 8. Not in scope

- Windows (no release target yet).
- Staged rollouts (a percentage of workers first). Every worker updates
  on reconnect; add a gate here if a bad release ever gets through.
- Updating the agent CLIs (Claude Code, Codex, OpenCode). They update
  themselves or are updated by their own installers.
- Restoring the database automatically after a failed deploy.
