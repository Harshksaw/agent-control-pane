# CI, releases and deploys on the VPS, without GitHub Actions

Status: approved by the owner, 18 Oct (D-036). Replaces the CI workflow
(`.github/workflows/ci.yml`), the release workflow (`release.yml`) and
D-033's deploy over SSH. Workers updating themselves (the rest of D-033)
is unchanged. §6, added 22 Oct (D-040): every green commit on `main`
deploys too.

## 1. Why

The repository is private, so GitHub Actions runs on the plan's monthly
minutes. On 18 Oct the owner said Actions "is done": "move away from
GitHub Actions … do all in house on the VPS". Both workflows were disabled on
18 Oct (`gh workflow disable`). GitHub stays the git host, the place for
pull requests and branch protection; nothing else runs there.

## 2. What runs where

```
GitHub (git, PRs, branch protection)
   ▲ commit statuses "Go", "TypeScript", "Python", "Protocol", "Generated code"
   │ fetch, list PRs and tags (one fine-grained token, polled every 30 s)
   │
VPS ──────────────────────────────────────────────────────────────────────
 ro-ci.service       (user ro-ci: token, no sudo but one rule)
   │ picks the next commit, posts statuses, keeps logs
   └─ sudo -u ro-ci-run ro-ci-check <check> <sha>
        (user ro-ci-run: no token, no secrets; runs the commit's code)
        └─ CI Postgres: container ro-ci-postgres, 127.0.0.1:5434, tmpfs
 ro-release.service  (user ro-release: signing key; owns /var/www/ro-downloads; no sudo)
   │ a new v* tag on main, its five checks green →
   │ build, smoke test, sign, publish; for a final: write the tag to a request file
   └─ ro-deploy-request.path (root) → ro-deploy <tag>   (D-033's wrapper, now local)
```

### 2.1 Checks (`ro-ci`)

- **What is checked:** the head of `main`, and the head of every open pull
  request into `main`, once per commit. Newest `main` first, then pull
  requests by last update. One commit at a time: the VPS has 4 cores and
  also runs production.
- **The five checks** are the jobs of the old `ci.yml`, by the same names,
  calling the same Task targets, so branch protection and the Taskfile stay
  the definition:

  | Status | Runs |
  |---|---|
  | Go | `task lint:go`, `task test:go` (with `RO_TEST_DATABASE_URL` on the CI Postgres) |
  | TypeScript | `pnpm install --frozen-lockfile`, `task lint:web`, `task test:web` |
  | Python | `uv sync --locked`, `task lint:python`, `task test:python` |
  | Protocol | `task proto:lint`; for a pull request also `task proto:breaking` against `main` |
  | Generated code | `task generate`, then `git diff --exit-code` |

- **Statuses:** each check posts `pending`, then `success` or `failure`,
  with a description: "passed in 1m38s" or the first failing line (140
  characters). `error` with "superseded by <sha>" when a pull request gets
  a newer head mid-run (the run stops), or "timed out" after 20 minutes.
- **Logs** stay on the VPS: `/var/lib/ro-ci/logs/<sha>/<check>.log`, kept
  14 days. They are not served on the web (test output can carry paths and
  environment). `ro-ci logs <sha> [check]` prints them; `journalctl -u
  ro-ci` has the summary.
- **Rerun:** `ro-ci run <sha>` checks a commit again (a flaky test).
- **Separation:** `ro-ci` holds the GitHub token, which can write commit
  statuses. The commit's own code (tests, Taskfile, scripts) runs as
  `ro-ci-run`, which cannot read the token, so a pull request cannot mark
  another commit green. `ro-ci`'s one sudo rule is to run
  `/opt/ro-ci/bin/ro-ci-check` as `ro-ci-run`. Neither user is in `sudo`,
  `docker` or `adm` (review F-01).
- **Workspace:** `ro-ci` keeps a bare mirror at `/var/lib/ro-ci/repo.git`
  (pull request refs included), fetched before each run with the token
  given to git by a credential helper that reads the token file, so the
  token never appears in a process list. The mirror is group-readable
  (`core.sharedRepository=group`, group `ro-ci-run`). `ro-ci-check` clones
  the commit from it locally into a fresh directory per check, removed
  afterwards, so `ro-ci-run` needs no credentials. Go, pnpm and uv caches
  persist under `/var/lib/ro-ci-run/cache`. `ro-ci-check` starts its check
  in a new process group with an empty environment; a TERM passed on by
  sudo stops the whole group.
- **Database:** `ro-ci-postgres`, its own container with data on tmpfs,
  started by a root systemd unit. Never the container that hosts `ro_prod`
  (review F-20). The test database is created by the same
  `01-test-database.sql` compose uses.
- **Toolchains** are root-owned and read-only under `/opt/ro-ci/toolchain`:
  Go (the version in `go/go.mod`), Node 22 with pnpm (corepack), uv, buf,
  Task, golangci-lint v2.14.0 (pinned, as in `ci.yml`). Not under
  `/home/ubuntu`, so the units can use `ProtectHome=yes`.
- **Production comes first:** both CI units run with `Nice=10`,
  `CPUWeight=20`, `IOWeight=20`, `MemoryMax=8G`, `TasksMax=2048`,
  `ProtectSystem=full` (not `strict`: sudo writes under `/run` and
  `/var`), `ProtectHome=yes` and `PrivateTmp=yes`. The checks run inside
  `ro-ci.service`'s cgroup and mount namespace (sudo does not leave
  them), so the limits and `ProtectHome` cover a commit's code too.

### 2.2 Releases (`ro-release`)

Cutting a release does not change: `git tag v1.2.3 && git push origin
v1.2.3` on a commit in `main`.

- `ro-release` (`ro-ci release`) keeps its own mirror and polls tags every
  30 s. A tag `vX.Y.Z` or `vX.Y.Z-rc1` that is on `main`, has all five
  statuses `success`, and is not yet under `/var/www/ro-downloads/` is
  released by `ro-release-build`. Tags go out in version order: one whose
  checks are still running holds back newer ones (a commit tagged without
  ever being checked needs `ro-ci run SHA`). A tag that may never go out
  (not on `main`, a failed check) or whose release failed is marked
  failed in `/var/lib/ro-release/logs/<tag>.failed` and not tried again
  until `ro-ci release-retry <tag>`.
- Steps, as the old `release.yml`: `scripts/release/build.sh`,
  `scripts/release/smoke.sh`, sign `SHA256SUMS` with
  `/etc/ro-release/signing.key` (`ro-release`, 0600) through
  `ro-release-sign`, verify it against the keys built into the code, then
  publish into `/var/www/ro-downloads/<tag>/` (written beside it, then
  renamed in) without ever replacing a published version. A final release
  newer than `LATEST` then replaces `install.sh` and, last, `LATEST`; an
  older one changes neither and is not deployed.
- A final release is then deployed. The deploy needs root and `/home`
  (the app is built as `ubuntu`), which `ro-release`'s sandbox hides, so
  `ro-release` gets no sudo at all: it writes the tag to
  `/var/lib/ro-release/deploy-request`, and the root path unit
  `ro-deploy-request.path` starts `ro-deploy-request`, which passes on
  only a final release tag (and echoes nothing else it read) to
  `ro-deploy`. `ro-deploy` keeps its checks (on `main`, equal to
  `LATEST`), backup and rollback, and the result goes to the root-owned
  `/var/lib/ro-deploy/result`, which `ro-release-build` waits on (30
  minutes at most).
- Logs: `/var/lib/ro-release/logs/<tag>.log` and `journalctl -u
  ro-release`.

### 2.3 The signing key

The GitHub secret `RELEASE_SIGNING_KEY` cannot be read back, so the VPS
gets a **new key**. `go/internal/worker/update/keys.go` swaps the GitHub
key's public half for the new one. No worker trusts the old key yet (it
first ships in v0.4.0, which is not cut), so nothing is lost. The owner
copies the private key off the VPS once and keeps it offline: if the VPS
is lost, a new key means every worker needs one manual re-run.

### 2.4 GitHub's side

- **One fine-grained token,** owned by the owner, for this repository
  only: Commit statuses read and write, Contents read, Pull requests read,
  Metadata read; one year. At `/etc/ro-ci/github-token`, `root:ro-gh`,
  0640, with `ro-ci` and `ro-release` in `ro-gh`.
- **Branch protection:** the five required checks are bound to the GitHub
  Actions app today (`app_id` 15368), which statuses from a token do not
  satisfy. At cut-over they become "any source" (the `contexts` list),
  keeping the same names and `strict`.
- **Removed at cut-over:** both workflow files; the secrets
  `RELEASE_SSH_KEY`, `RELEASE_SSH_KNOWN_HOSTS`, `RELEASE_SIGNING_KEY`; the
  variables `RELEASE_DOWNLOAD_URL`, `RELEASE_SSH_HOST`; the `downloads`
  environment; `ro-release`'s SSH key for CI. D-033's SSH deploy path
  (`ro-deploy` user, forced key, `deploy-access` stage) was never set up,
  so it is deleted, not migrated.

## 3. Until it is live

PRs cannot pass branch protection while nothing reports the five checks.
Until cut-over (task C5), whoever opens a PR runs the same checks on the
VPS (`task lint`, `task test` with `RO_TEST_DATABASE_URL`, `task generate`
then `git diff --exit-code`) and says so in the PR; the owner merges with
an admin override. No release is cut until C5.

## 4. Tasks (Claude Code; one PR each, C5 by the owner and Claude Code)

- [x] C1 `go/cmd/ro-ci` and `go/internal/ci`: the GitHub client (open PRs
      into `main`, the `main` head, tags, statuses), the scheduler (order,
      once per commit, supersede, rerun), the runner that calls
      `ro-ci-check` through sudo, statuses and log retention, `ro-ci run`
      and `ro-ci logs`. Tests against a fake GitHub (`httptest`) and a
      fake runner.
- [x] C2 `infra/ci/ro-ci-check`: mirror fetch, worktree at the commit,
      the environment (CI Postgres URL, caches, toolchain `PATH`), one
      check with a 20-minute limit, clean-up. pytest tests in the style of
      `infra/deploy/tests`.
- [x] C3 `ro-ci release` and `release-retry` (run as `ro-release`), the
      tag gate in version order, `infra/ci/ro-release-build` (build, smoke
      test, sign, verify, publish without overwriting, `LATEST` last and
      never backwards, the deploy request), `ro-deploy-request` with its
      path unit, `ro-release.service`, and the installer's release part (a
      new signing key; prints its public half). Tests with fakes for each
      step; a real pre-release run on the VPS.
- [x] C4 `infra/ci/install.sh` (root; its own script, not a stage of
      the deploy installer, which needs `RO_HOST` and builds the app):
      `ro-ci`, `ro-ci-run` and `ro-gh`, the pinned toolchains with their
      published checksums, `ro-ci-postgres`, `ro-ci.service`, the sudo
      rule (checked with `visudo -c`), the token read from stdin, and
      checks of the separation. `ro-release`'s part (its sudo rule, the
      signing key, its unit) comes with C3. Installer tests.
- [ ] C5 Cut-over: the owner makes the token and runs `install.sh ci`;
      `keys.go` gets the new public key; protection moves to any source;
      a no-op PR shows five green statuses; the workflow files, secrets,
      variables and the `downloads` environment are removed; v0.4.0 is the
      first release cut on the VPS. `AGENTS.md`, `infra/deploy/README.md`
      and `docs/install.md` updated.

## 5. Ruled out

- **A self-hosted GitHub runner:** free, and the least work, but still
  GitHub Actions; the owner chose to leave it.
- **Another hosted CI** (GitLab, Buildkite, Drone cloud): the same minutes
  problem elsewhere.
- **A webhook into the VPS:** a public endpoint to secure for a 30-second
  saving; polling needs nothing inbound.
- **Running the commit's code as the user that holds the token,** or as
  `ubuntu`.
- **The `ro_prod` Postgres container for tests.**

## 6. Deploying `main` (D-040, 22 Oct)

The owner's choice: every new commit on `main` deploys to production once
its five checks are green; `vX.Y.Z` tags keep cutting releases as in §2.2.

```
ro-release (every 30 s)
  1. a tag ready?  → ro-release-build → request "vX.Y.Z"   (§2.2, unchanged)
  2. otherwise: main's head (ro-release's mirror)
       not asked for before, all five statuses success?
       → request "<40-hex commit>" → wait for "ok|failed|skipped|retry <commit>"
root: ro-deploy-request.path → ro-deploy-request → ro-deploy <ref>
```

### 6.1 Who asks

`ro-release`, not `ro-ci` and not a new timer. It already polls every 30 s,
holds the token, reads statuses, and owns the request file root acts on.
Asking for both kinds of deploy from one loop, tags first, means a release
deploy and a main deploy are never in flight at once, and the request file
has one writer. `ro-ci` stays out: it runs pull requests' code inside its
own cgroup. A separate 5-minute timer would be a second writer racing
`ro-release` and slower than the poll that already exists.

`ro-release` keeps the last head it asked for, the answer, how many times
it asked and when it may ask again, in `/var/lib/ro-release/logs/main-deploy`
(`<sha> <outcome> <asks> <not-before>`). A red or pending head is not
recorded and is looked at again on the next pass, so `ro-ci run <sha>` that
turns a flaky check green deploys it. After an answer (added 22 Oct, D-041):

- `ok`, `failed`, `skipped`: final for that head; the next commit is asked for.
- `retry` (root changed nothing): asked for again after 1 min, doubling up
  to 15 min; after 6 asks in all, `gave-up`, final.
- no answer within 150 minutes (longer than the service may run, stop
  included): asked for once more; a second silence is `timeout`, final.

### 6.2 What root checks (`ro-deploy <commit>`)

Before anything else: exactly one argument, `^[0-9a-f]{40}$`; `deploy.env`
readable with `RO_HOST`; `RO_DEPLOY_MAIN` `on` (the default) or `off` (exit
75, `skipped`, nothing done); the time limits whole seconds. Then, under
`/run/ro-deploy.lock` (10 minutes to get it, else `retry`), after fetching
only `main` and, for a release, that tag (both forced, so a tag moved
upstream cannot fail the fetch; a fetch failure is `retry`):

| Case | Result |
|---|---|
| The deployed ref (in `DEPLOYED`) names this commit | `ok`, nothing done |
| Not the head of `origin/main` | `retry` (76): main moved on, or this fetch is behind |
| `DEPLOYED` names something that cannot be found | refused |
| The deployed commit is not part of this one | refused: it would go back or sideways |
| Otherwise | backup (a failure is `retry`), that commit's `install.sh update`, record; on failure the previous ref again |

Root trusts `ro-release` that the checks passed, as it does for a release
(where `LATEST` is `ro-release`'s). What root fetches itself bounds that
trust: only the head of `main`, merged under branch protection, can be
deployed.

### 6.3 A release and main together

`ro-deploy vX.Y.Z` keeps its checks (final, `LATEST`, on `main`). When the
deployed commit already contains the tag's commit, deploying the tag would
take the site back, so `ro-deploy` builds the deployed commit again instead;
that build offers workers the new release (§6.4). If `DEPLOYED_INFO` already
says that commit offers the tag, it does nothing. When the tag *is* the
deployed commit, it is built again as the release, so `DEPLOYED` reads
`vX.Y.Z`; main's next request for that commit is then a no-op. No order of
events flips the site between two commits.

### 6.4 What workers are offered

A build of a commit reports `0.0.0-dev+<commit>`, and workers never follow
a dev build (D-033). So the control plane no longer offers workers its own
version: `WorkerWelcome.worker_release` (field 6, listed with the feature
`worker_release`) carries `version.WorkerRelease`, which `install.sh`
stamps at build time as the newest final release that is part of the
commit, published under `/var/www/ro-downloads/<tag>/SHA256SUMS`, and not
newer than `LATEST`. A worker is therefore never sent to a release it
cannot download or that is newer than the control plane's code. A worker
reads `worker_release` only when the feature is listed and otherwise falls
back to `server_version`; `server_version` stays the build's own version.
Release tarballs (`scripts/release/build.sh`) stamp their own version.

### 6.5 Records

- `/opt/remote-orchestrator/DEPLOYED`: one line, the ref `ro-deploy`
  redeploys if the next deploy fails: `vX.Y.Z` or a full commit.
- `/opt/remote-orchestrator/DEPLOYED_INFO`: `ref=`, `commit=`, `version=`,
  `worker_release=`, `deployed_at=`. Written by `install.sh`; `ro-deploy`
  writes it when an older ref's `install.sh` did not.
- `/var/lib/ro-deploy/result`: root's last answer, `ok|failed|skipped|retry
  <ref>`, written beside and renamed in. The folder must be root's own
  (`ro-deploy-request` refuses otherwise); the CI installer makes it afresh.

### 6.6 Switching it off

`RO_DEPLOY_MAIN=off` in `/etc/remote-orchestrator/deploy.env` (the CI
installer adds `RO_DEPLOY_MAIN=on` once). Read on every deploy; no restart.
Each new head is then answered `skipped` once and not asked for again;
after switching back on, the next commit deploys, or deploy the head now
with `sudo ro-deploy <sha>`. To stop `ro-release` asking at all:
`RO_RELEASE_DEPLOY_MAIN=off` in its unit (`systemctl edit ro-release`).
Releases deploy either way.

### 6.7 Time limits and interruptions (D-041)

`ro-deploy` bounds each step itself: the lock 10 minutes, the fetch 5, the
backup 20, each `install.sh update` 25 (`RO_DEPLOY_*_TIMEOUT` in
`deploy.env`; refused unless a step is at most 1620 s and lock + fetch +
backup + 2 × (step + 60) at most 5700 s, inside the service's limits). An
update that runs over is ended and the previous ref
deployed again, so a hang ends in a rollback. `ro-deploy-request.service`
allows 100 minutes to start and 30 to stop, more than those steps
together; if its limit is ever reached, systemd's TERM ends the running
`install.sh`, and `ro-deploy` (and `ro-deploy-request`, which waits for it
and still writes the answer) puts the previous ref back first. Its
journal pipeline (tee, systemd-cat) ignores TERM, INT and HUP, so that
output cannot kill it with SIGPIPE, and a broken pipe is handled, not
fatal. A TERM, INT or HUP before the update (lock, fetch, backup) ends in
`retry`: nothing changed, even when the signal also killed a git command
whose answer would have meant a refusal. By hand, Ctrl-C does not reach
an `install.sh` running under `timeout` (its own process group): the step
finishes or times out first, then the rollback if it failed. A dropped SSH
session (HUP) is handled the same way: the update finishes, or is put back. `ro-release`
waits 150 minutes, longer than the service may run, so it never writes a
request while one runs (a path trigger then would be dropped).
`ro-release-build` answers `retry` for a tag the same way: asked again after
1, 2, 4 minutes, then the release is marked failed.

`install.sh app` and `update` take the same lock, so a deploy by hand and
an automatic one never overlap. Every `ro-deploy` (D-033's and D-040's
too) holds it on fd 9 and runs `install.sh` with that fd open;
`install.sh` goes on when its fd 9 is the lock file and `flock -n 9`
succeeds (the same open file), and otherwise waits, so an unrelated holder
always blocks it.

A rollback to a ref from before D-040 installs that ref's `ro-deploy`,
which refuses commits. `ro-deploy` keeps a copy of itself and puts it back
when the installed one has a lower `RO_DEPLOY_API` (no such line, as in
D-033's and D-040's, counts as lower; a test keeps the line in the
shipped file). When the release path
rebuilds the deployed commit and that fails, there is no other build to go
back to: it builds that commit once more as it ran before.

### 6.8 Known limits

- A failed main deploy is not retried for that commit; the next commit
  on `main` is, or `sudo ro-deploy <sha>` by hand.
- A tag deploy whose rebuild of the deployed commit fails twice leaves the
  site needing attention, as any double failure does.

Tests: `go/internal/ci/deploy_test.go` (gate, coalescing, answers,
retry backoff and bounds, silences, tags before main),
`infra/deploy/tests/test_ro_deploy.py` (commit input, ordering, the switch,
release over main, rollback, moved tags, retry cases, step timeout, TERM,
keeping itself),
`infra/deploy/tests/test_install.py` (`offered_release`, records),
`infra/ci/tests/test_ro_release_build.py` (`ro-deploy-request` for
commits, symlinks, folder owner, TERM; tag retries), gateway and daemon tests, and the e2e self-update test against a
dev control plane that offers a release.
