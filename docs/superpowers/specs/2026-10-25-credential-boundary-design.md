# Credential boundary for supervised runs (#41-2, F-01)

Status: **approved 25 Oct (D-049),** with question 1 answered "run user
only". CB1's spike is done but for its real-`ro-run` repeat on the VPS;
CB2 (the run user, `ro-worker setup-run-user`) merged in #146 (1 Nov); CB3
(the executor runs agents as `ro-run`) merged in #147; CB4 (the protocol
value and the control plane's choice) merged in #148; CB5 merged in #149
(2 Nov). The run user's backstop, found not to hold while testing CB5, is
fixed by a kill timer per execution (below, under CB5). CB6 is built
(D-061; the owner applies it with `install.sh users`). CB7 (docs) is done. Left: CB1's
real-`ro-run` repeat on the VPS.

## 1. Goal

A supervised run gives an agent a task and walks away (`docs/product.md`).
Before any real-agent run (A0), the agent must not be able to use the
owner's authority or escape its stop. Today it can do both:

- **Credentials.** D-045 strips the worker's ambient variables, but the
  agent runs as the worker's user, so the files and sockets stay in reach:
  `~/.ssh`, `~/.config/gh/hosts.yml`, `~/.git-credentials`, the worker's
  `rowk_` secret, the owner's tmux server (commands typed there run outside
  the scope with the full environment), the user manager (by setting
  `XDG_RUNTIME_DIR` itself), and the worker's `/proc/<pid>/environ`.
- **The stop (new, §3).** A same-user agent can move itself into another
  of the user's cgroups and survive a stop that the executor then reports
  as verified.
- **The host (F-01).** On the production VPS every service, and the worker
  if it ran there, is `ubuntu`, which is in `sudo`, `docker` and `adm`.

The fear this kills: **⚠ irreversible damage** (a push, a token used, the
host owned) and **■ wedged and can't stop it**.

## 2. What already exists

- D-026: one systemd user scope per execution; host isolation is labelled
  "not a sandbox".
- D-045: the agent's environment minus a denylist; interactive terminals
  untouched; "not a credential boundary".
- Design §7: `ISOLATION_HOST` (worktree, shared `.git`) and
  `ISOLATION_CONTAINER` (Milestone C, `git clone --no-local`).
- Design §8: a per-execution agent config directory (`CLAUDE_CONFIG_DIR`,
  `CODEX_HOME`) holding a copy of the provider sign-in; the copy is TODO
  (A0).
- `scripts/install.sh` run as root creates `ro-agent` (no sudo, lingering)
  and runs the worker as that user.

## 3. Facts checked on the VPS (25 Oct)

Ubuntu 24.04.3, kernel 6.17 (aarch64), systemd 255, git 2.43, sudo with
`env_reset` and `use_pty`.

| # | Probe | Result |
|---|---|---|
| S1 | Unprivileged user namespaces | Blocked: `kernel.apparmor_restrict_unprivileged_userns=1`; `unshare --user` refused. `bwrap` absent, and no AppArmor profile allows it |
| S2 | Stop a scope (worker user's manager) holding `sudo -u nobody sleep` | Both processes killed: systemd kills the cgroup, whatever the uid |
| S3 | Same-user process moves itself into another leaf scope of the user | **Moved; survived the stop of its own scope** |
| S4 | Other-user process (`nobody`) tries the same | Refused |

S3 is a hole in today's `ISOLATION_HOST`: the verified-stop check sees an
empty scope. A target is easy to find (the worker's own service cgroup, a
tmux scope).

CB1, the same day, with `nobody` standing in for `ro-run` and the worker's
group membership simulated (`setpriv --regid`):

| # | Probe | Result |
|---|---|---|
| S5 | Line-delimited JSON-RPC through `sudo -n -u nobody -- env -i …` over pipes, 5 rounds up to 80 KB | Works; no tty despite `use_pty`; the agent sees only the allowlisted variables |
| S6 | Worker owns a `2770` dir whose group it is **not** in | The kernel drops setgid; new files lose the group. **The worker user must be in `ro-runs`** |
| S7 | Agent's git in a clone owned by the worker | "dubious ownership" until `safe.directory = *`; then commits, files `0660` group `ro-runs` |
| S8 | Worker runs `git status` **inside** the clone after the agent set `core.fsmonitor` | **The agent's command ran as the worker** |
| S9 | Worker fetches from the clone with `--upload-pack` run as the run user, after the agent planted hooks, `uploadpack.packObjectsHook`, `core.fsmonitor`, and locked its new objects `0600` | Fetch works; nothing fired; diffs computed in the worker's own repository fire nothing either |
| S10 | Remove a run directory | The worker cannot (the agent can make its dirs `0700`); the run user can |

## 4. Options

| Option | Files and sockets | Stop | Cost |
|---|---|---|---|
| bubblewrap / user namespaces | hidden | as today (S3 open unless PID ns + cgroup ns) | needs a root-installed AppArmor profile on Ubuntu ≥ 23.10 (S1); not on every distro |
| Landlock (+ seccomp) | file reads limited; pathname Unix sockets (tmux) not covered on most kernels | S3 open | per-kernel ABI checks; network rules coarse |
| Container, rootful Docker | hidden | complete | the worker needs `docker` = root (F-01 again) |
| Container, rootless Podman | hidden | complete | Milestone C; image per agent; arm64 image work |
| **Separate run user** | kernel permissions: other user's 0700/0750 dirs, sockets, `/proc/<pid>/environ` | **complete, and S3 closed** (S2, S4) | root once, at install; a sudoers line |

**Recommended: a separate run user now** (Part A), rootless containers stay
Milestone C. It needs no kernel features, works on every Linux with sudo,
and closes the stop hole as a side effect.

## 5. Part A: the run user

### 5.1 Users and the one privilege

- **Worker user** (`ro-agent` from the root installer, or whoever ran the
  installer): runs `ro-worker`, interactive terminals and the Home agent,
  exactly as today.
- **Run user** `ro-run`, created by the installer as root: no login shell
  password, no sudo, not in `docker`/`adm`, primary group `ro-runs`.
- **The worker user is also in `ro-runs`** (S6), so the runs root's setgid
  holds and the worker can read what the agent writes. The group is used
  only under the runs root.
- **One sudoers line**, `/etc/sudoers.d/ro-run` (0440, `visudo -c`
  checked):

  ```text
  ro-agent ALL=(ro-run:ro-runs) NOPASSWD: ALL
  ```

  The worker user may run anything *as `ro-run`*, never as root. That is
  the safe direction: `ro-run` holds less than `ro-agent`. Nothing lets
  `ro-run` act as `ro-agent`.

### 5.2 Starting the agent

The scope stays in the worker user's manager (D-026); inside it:

```text
systemd-run --user --scope … -- sudo -n -u ro-run -g ro-runs -- \
  /usr/bin/env -i <allowlist> <agent> <args>
```

- **Environment: an allowlist,** now that it sits on a real boundary
  (D-045 left this open): `PATH`, `LANG`/`LC_*`, `TERM`, `HOME` and
  `TMPDIR` (§5.3), the provider variables D-045 keeps, and the adapter's
  `AgentSpec.Env`. `sudo`'s `env_reset` already clears the rest.
- The recorded PID is `sudo`'s; a stop kills the whole cgroup (S2), and the
  agent cannot leave it (S4).
- `sudo` runs from the worker with pipes, not a terminal, so `use_pty` does
  not apply (S5).

### 5.3 The run's files

- **Runs root** `RO_RUNS_DIR`, default `/var/lib/remote-orchestrator/runs`,
  created by the installer: owner `ro-agent`, group `ro-runs`, mode `2770`
  (setgid). Outside the worker's home and state directory, so the `rowk_`
  secret is never next to a run.
- Per execution, `<id>/`: `repo/` (the clone), `home/` (the agent's `HOME`:
  no `.ssh`, no `gh`, no git credentials), `tmp/` (`TMPDIR`),
  `agent-config/` (design §8's copy, files `0640`).
- **A clone, not a worktree** (as design §7's container column):
  `git clone --no-local --single-branch --branch <base>` by the worker,
  `core.sharedRepository=group`. The agent never sees the source
  repository's hooks, other branches or object store, which today's
  worktree exposes.
- **The worker never runs git inside a run's clone** (S8): the clone's
  config and attributes are the agent's, and `core.fsmonitor`, diff and
  filter drivers or a pager there run as whoever runs git. Every read goes
  through a fetch.
- **Results back:** the worker fetches the run's commits into a repository
  it controls, with the clone's side run as the run user (S9):

  ```text
  git -C <source> fetch --upload-pack="sudo -n -u ro-run -- git upload-pack" \
    <run>/repo +refs/heads/*:refs/ro/<id>/*
  ```

  Anything the agent configured in the clone then runs only with the
  agent's own rights. Diffs (D-024) are computed in the worker's
  repository, never in the clone. The branch `ro/<id>` the owner sees is
  created there from the fetched ref.
- **Clean-up** runs as the run user (`sudo -n -u ro-run rm -rf <run>`),
  since the agent can make its files unremovable by the worker (S10).
- **git ownership:** the clone's top directory is owned by `ro-agent`, so
  the agent's git sees "dubious ownership" (S7). `ro-run`'s global config
  gets `safe.directory = *` (git 2.43 has no path-prefix form); harmless
  for a user that only ever works in runs.

### 5.4 What it does and does not keep out

Out of reach for the agent:

- the worker user's home, state directory and `rowk_` secret;
- the owner's and the worker's git, SSH and `gh` credentials;
- the worker's tmux server (`/tmp/tmux-<uid>` is `0700`);
- the worker user's manager and bus (`/run/user/<uid>` is `0700`);
- the worker's `/proc/<pid>/environ` (another uid);
- other cgroups: it cannot leave its scope (S4) or signal the worker.

Still in reach, said plainly in "What this does not protect you from":

- **the network**, and so its own provider token (design §8);
- **world-readable files** on the host;
- **other runs on the same worker:** they share `ro-run` and the group, so
  one run can read another's clone and credential copy. All runs on a
  worker belong to one account (one owner). Per-run users are later work.

### 5.5 Where it is offered

- **Linux with systemd and sudo, installed as root.** The worker reports a
  new isolation, `ISOLATION_RUN_USER` (additive, field value 3), once its
  self-check passes: `sudo -n -u ro-run true`, the runs root's owner and
  mode, and `ro-run` not in `sudo`/`docker`/`adm`.
- **Installed as an ordinary user, or macOS:** only `ISOLATION_HOST`.
  `ro-worker setup-run-user` (run with sudo) adds the run user later.
- **Owner decides (§9, open question 1):** whether `ISOLATION_HOST`
  remains available for supervised runs at all. Recommendation: no
  real-agent run on `ISOLATION_HOST`; it stays for tests and the fake
  agent, labelled "same user: not a boundary, stop not guaranteed".
- **Interactive terminals and the Home agent are unchanged:** the owner
  works there with the worker user's environment on purpose (D-045,
  D-046).

### 5.6 Smaller fixes that go with it

- `prctl(PR_SET_DUMPABLE, 0)` in `ro-worker` at start, so same-user
  processes (interactive agents) cannot read its environment or memory
  through `/proc` (D-045's follow-up).
- `ISOLATION_HOST` end reports: after S3 the executor cannot claim a
  verified stop for a same-user agent. Report "verified (scope only)", or
  unverified, per the owner's answer to question 1.

## 6. Part B: the production host (F-01)

The VPS runs the hosted control plane and dashboard; a worker there is the
owner's own.

- `ro-control-plane` and `ro-web` under their own system users
  (`ro-control-plane`, `ro-web`), not in `sudo`, `docker` or `adm`.
- The control plane's Postgres role owns only `ro_prod`; no host login
  uses it; the database's superuser password is not on disk for any
  service user.
- A worker on the VPS is installed through the root installer, so it runs
  as `ro-agent` with `ro-run` (Part A), never as `ubuntu`.
- `ro-backup` as its own user with read access to the database dump role
  only.
- `ubuntu` keeps `sudo` for the owner's administration; nothing the
  product runs uses it.

Owner tasks (host), with Claude Code writing the units and
`infra/deploy/install.sh` changes.

## 7. Tasks

- [ ] CB1 Spike on the VPS, recorded in §3. **Done 25 Oct with `nobody`
      (S5–S10):** pipes through `sudo`, clone, fetch back, `safe.directory`,
      group modes, clean-up. **Left:** repeat with a real `ro-run` (needs
      root: the owner creates the user, or CB2 does), OAuth refresh on a
      copied Claude/Codex sign-in (design §8; needs a real sign-in), and
      S3/S4 with the real executor (CB3's tests).
- [x] CB2 `scripts/install.sh` as root: create `ro-run`, `ro-runs`, the
      runs root and the sudoers line; `ro-worker setup-run-user` for later.
      Tests in `infra/deploy/tests`.
      Done 1 Nov, with one implementation: `ro-worker setup-run-user`
      (`go/internal/worker/runuser`), which `install.sh` runs as root from
      a copy it downloaded and checked itself, never the one in the
      worker's home, which that user (and the worker's self-update) can
      replace. Changes from §5:
      - **The sudoers file is `ro-run-<worker user>`,** so a second worker
        user on a machine would not overwrite the first's. One runs root
        serves one worker user, though: a second is refused, before its
        groups change, until it is given its own `--runs-dir`.
      - **`ro-run` has no home** (`/nonexistent`, `nologin`): every run sets
        its own `HOME` (§5.3). So `safe.directory = *` cannot sit in
        `ro-run`'s global config: CB3 passes it in the run's environment
        (`GIT_CONFIG_COUNT`) or the run home's `.gitconfig`.
      - **Group membership takes a new session:** a user's service manager
        keeps the groups it started with. The root installer sets up the
        run user before linger starts the manager. `setup-run-user` on a
        running worker says so, and CB3's self-check must find `ro-runs`
        among the worker process's own groups (`getgroups`), not only in
        `/etc/group`.
      - **Refusals:** a run user that is root, the worker's user, outside
        `ro-runs`, or in a privileged group (`sudo`, `wheel`, `admin`,
        `adm`, `docker`, `lxd`, `libvirt`, `disk`, `shadow`,
        `systemd-journal`, `root`); a runs root under a folder anyone but
        root may write, a symlink, or another user's.

      Tests: Go, with a fake machine and the real `visudo` (not
      `infra/deploy/tests`, which tests the server installer). Checked in
      a Debian 12 container with a release built from the branch: the
      root install, a second run that changes nothing, a second worker
      user refused, and a `ro-run` in `sudo` refused; `sudo -n -u ro-run`
      works for the worker's user and `sudo -n true` does not.
- [x] CB3 Executor: `RunUserContainment` (clone, homes, allowlist env,
      `sudo` wrap, fetch back, cleanup), the self-check, hello advertises
      `ISOLATION_RUN_USER`. Race-clean tests; Linux-only tests for S3/S4.
      Done 1 Nov as `executor.RunUser` (`go/internal/worker/executor/runuser.go`),
      chosen per execution by `Dispatch.Isolation = run_user`, around the
      same systemd scope; the self-check is `runuser.Check`, wrapped by
      `executor.ProbeRunUser`, which also needs a scope per execution with
      verified stops. Changes from §5:
      - **The run user makes its own clone.** The worker creates `ro/<id>`
        in the source repository at the base, copies that one branch into a
        bare seed in the run's folder (`git clone --bare --no-local
        --single-branch --no-tags`), and `ro-run` clones the seed and drops
        its `origin`; the seed goes. So the agent owns every file of its
        repository and can `chmod` them, and the worker never writes in it.
        No `core.sharedRepository`.
      - **`safe.directory` only for the seed, in a global config file**
        given by `GIT_CONFIG_GLOBAL`: git drops `-c` and `GIT_CONFIG_COUNT`
        for the `upload-pack` it starts in another repository (found with
        the real `ro-run`). The agent's own clone is `ro-run`'s and needs
        none.
      - **The environment's values never go on a command line**, which
        every user reads in `/proc`: sudo passes the inherited variables by
        name (`--preserve-env=<names>`, allowed since the sudoers command
        is `ALL`), and `env(1)` after sudo sets only what the run owns and
        is not secret: `HOME`, `TMPDIR` (glibc drops it through a setuid
        program), `PATH`, the config directory and `RO_EXECUTION_ID`. The
        allowlist (`inherited` in `env.go`): locale and terminal, proxies
        and CA bundles, and the providers' prefixes (`ANTHROPIC_`,
        `CLAUDE_CODE_`, `OPENAI_`, `AZURE_OPENAI_`, `CODEX_`, `OPENCODE_`,
        `AWS_`, `GOOGLE_`, `GEMINI_`, `VERTEX_`, `CLOUD_ML_`, `OPENROUTER_`,
        `OLLAMA_`), minus D-045's denylist; plus the adapter's `Env`.
      - **The agent's program is resolved by the worker and must be
        runnable by `ro-run`**, checked before the start: one installed in
        the worker's home is refused with that reason. For A0: `npx`,
        `node` and the adapters must be installed system-wide, and `npx`'s
        cache is per run (`HOME`).
      - **Fetch back** updates `refs/heads/ro/<id>` alone, forced, from
        the clone's `ro/<id>` (not every branch into `refs/ro/<id>/*`). If
        it fails (the agent deleted its branch), the clone is kept and
        named in the end report's `worktree`; its home, temporary files and
        config are removed. Otherwise the whole run's folder is removed as
        `ro-run`, then as the worker (the seed's leftovers). A folder
        already at a new run's place is never used, collected or removed.
      - **A restarted worker collects a run** (fetch back, removal) once
        its end is verified; an unverified one is left.
      - **The hello:** feature `isolation_run_user`, listed with
        `managed_runs` by an executor whose `RunUser()` is true. Nothing
        lists it yet: the executor is not wired to the connection (A4),
        where `ProbeRunUser` runs at start.
      - `Started` carries the isolation. `KindSystemdScope` moved to every
        platform.

      Not done, for later tasks: the credential copy readable by the run
      group (A0), and the approval policy classifying paths against the
      clone (A7).

      Tests: the whole path with a fake sudo (the test binary, passing on
      only the preserved names) in CI; and, with a real `ro-run` made by
      `ro-worker setup-run-user`, `RO_TEST_RUNS_DIR` set and lingering on,
      `TestRealRunUserKeepsTheWorkerOut` (the agent runs as `ro-run`, cannot
      read a worker's file or `/proc/<worker pid>/environ`, cannot move
      itself into the worker's cgroup (S4), and its commit comes back) and
      `TestRealRunUserStopIsVerified` (an agent with a `setsid` child, both
      ignoring SIGTERM: the scope's stop reaches them, though the worker
      cannot signal them, and is verified, S2). Both passed on 1 Nov in a
      throwaway Debian 12 container booted with systemd (git 2.39, sudo
      1.9.13), as were the executor and supervisor suites there. The VPS
      itself has no `ro-run` yet (owner's step).
- [x] CB4 Protocol: `ISOLATION_RUN_USER = 3` (additive, `buf breaking`
      clean); control plane accepts and prefers it; API and UI label.
      Done 1 Nov:
      - **Protocol:** `ISOLATION_RUN_USER = 3`, and `ISOLATION_HOST` says it
        is for tests and the mock agent only. The golden dispatch
        (`claude-code`) now carries `ISOLATION_RUN_USER`, decoded in Go,
        TypeScript and Python.
      - **Gateway:** a connection gets the run user when its hello lists
        `isolation_run_user` beside a negotiated `managed_runs`;
        `Registry.RunUser(worker)` says so, and `Send` refuses a run-user
        dispatch to any other connection (`ErrFeatureNotNegotiated`), as it
        refuses every execution message without `managed_runs`.
      - **The choice:** `execution.ChooseIsolation(agentType, runUser)` in
        `go/internal/domain/execution`: the run user whenever the worker
        has it; without it a real agent is refused with
        `ErrIsolationUnavailable` and how to fix it; only the mock agent
        (`MockAgentType`, tests) falls back to `ISOLATION_HOST`.

      **Changes from the task:** there is no runs service (A8), runs API
      (A9) or runs UI (B2, B3) to carry it yet, so:
      - A8 calls `ChooseIsolation` with `Registry.RunUser` when it
        dispatches, and must store the choice on the execution, since a
        dispatch is re-sent on every hello and must not change: a column
        (`executions.isolation`), with `state-model.md` amended then. Until
        then the ledger has it from the `Started` event.
      - The API's and UI's label go with A9 and B2/B3: the run's isolation
        on the run, and the worker's ability on the New run form ("needs
        `sudo ro-worker setup-run-user`"). Nothing is added to the worker
        read model now, since no worker lists `managed_runs` before A4.
      - The worker still accepts `ISOLATION_HOST` for any agent; refusing
        it for real agents is CB5, with the end reports.
- [x] CB5 `PR_SET_DUMPABLE` in `ro-worker`; `ISOLATION_HOST` end reports
      per question 1. Done 1 Nov:
      - **`PR_SET_DUMPABLE` = 0** in the worker (`ro-worker` with no
        command) and in `ro-worker join`, before the secret is read. A
        process of the same user can no longer read their
        `/proc/<pid>/environ` or memory, or ptrace them; tested from outside
        (`TestWorkerIsNotDumpable`, which fails without the call).
        `/proc/<pid>/stat` stays world-readable, so the Home socket's peer
        check is unchanged, and `execve` makes tmux and the agents dumpable
        again. `ro-worker mcp`, `ui` and the rest are left as they are.
      - **Question 1, on the worker:** a dispatch for `ISOLATION_HOST`
        (said or empty) is refused for any agent but the mock one.
      - **`ISOLATION_HOST` never reports a verified stop.** A stop the scope
        verified is reported `unverified`, with `termination_note` saying
        why (S3). A restarted worker's recovery of a host execution is
        therefore recorded silently (F12), with its outcome (the backstop's
        `limit_reached` included), and its scope released at once; only a
        reboot still verifies a host end. The run user's are verified as
        before: `TestRealRunUserRestartedWorkerReportsAVerifiedEnd` (a
        worker SIGKILLed mid-run, restarted: `worker_restarted`, verified,
        the run collected) passed in the Debian 12 container.
      - A failed start keeps what the containment says of it.

      **Found while testing: the run user's backstop does not hold.** When
      a scope reaches `RuntimeMaxSec`, the user manager SIGTERMs and
      SIGKILLs its processes one by one with kill(2), which it may not do
      to another user's: `sudo` (the worker's) dies, the scope is marked
      failed with `Result=timeout`, and the run user's agent and children
      live on in its cgroup. Seen with the executor in the container
      (systemd 252), and on the VPS (systemd 255) with `sudo -n -u nobody`
      in a user scope. S2 still holds: a stop the worker makes reaches them,
      through `cgroup.kill`, which the worker's user may write for its own
      scopes (checked on the VPS).

      **Fixed (2 Nov): a kill timer per execution.** Once the scope has
      started, the worker starts a transient user timer,
      `<prefix><execution id>-kill`, that fires at `RuntimeMaxSec` plus
      `TimeoutStopSec` and writes the scope's `cgroup.kill`, which reaches
      every process in it, whoever it runs as. It needs no worker process.
      A transient timer unloads itself once fired, and
      `CollectMode=inactive-or-failed` unloads its service even when the
      cgroup was already gone. `Release` disarms it sooner. A timer that
      cannot be started fails the start, like a scope that cannot. The run
      user also needs `cgroup.kill` itself (Linux 5.14 or later):
      `Capability.CgroupKill`, which `ProbeRunUser` requires. The one gap
      left: a worker that dies between the scope's start and the timer's
      start leaves only systemd's backstop, until it is restarted and
      recovers the scope. `TestRealRunUserBackstopEndIsReported` (a worker
      SIGKILLed, nobody restarting it before the deadline: the agent and
      its children are dead, the scope failed with `Result=timeout`, then a
      restarted worker reports `limit_reached` / `wall_clock`, verified)
      passed in the Debian 12 container as the real `ro-run`.
- [x] CB6 Part B units and `infra/deploy/install.sh`; owner applies them.
      **Built 2 Nov (D-061):** `ro-control-plane`, `ro-web` and `ro-backup`
      as system users in none of `sudo`, `docker`, `adm`; sandboxed units;
      the dashboard on the deploy's own `node`; backups as the read-only role
      `ro_backup` over TCP with `pg_dump` 17 (PostgreSQL's apt repository);
      the superuser's password rotated, root-only; environment files
      root-only. The owner runs `install.sh users` once; until then `update`
      leaves the units alone. A failed switch puts the old units back
      (`users-undo` later). A VPS worker comes from the root installer
      (`ro-agent`, `ro-run`); `ro-worker.service` as `ubuntu` is gone.
      Checked in a Debian 12 container with systemd against a throwaway
      PostgreSQL 17: each service as its user, `/login` 200, API 401, a dump
      with every table's data; `ro_backup` refused writes and the old dev
      database; the old superuser password refused; no service could see
      `/home`, write `/opt` or read another's environment file.
      Builds stay as `ubuntu` (private repository, its GitHub sign-in).
- [x] CB7 Docs: "What this does not protect you from", the install page.
      **Done 2 Nov** (`b1a803b`): `docs/architecture/failure-model.md` and
      `docs/install.md`.

## 8. Out of scope

- Egress filtering, and keeping the provider token secret from the agent.
- Per-run users, and isolation between runs of one worker.
- macOS run users.
- Containers (Milestone C stays as designed, rootless).
- Interactive terminals and the Home agent as a boundary.

## 9. Decisions to record if approved

1. **Supervised real-agent runs need `ISOLATION_RUN_USER`;** `ISOLATION_HOST`
   is for tests and the fake agent, and no longer reports a verified stop.
   *(Owner's choice; the alternative keeps `ISOLATION_HOST` for real runs
   with a "same user" label.)*
2. A separate run user, entered by a sudoers line that allows only
   `ro-run`, is the credential boundary; user namespaces, Landlock and
   rootful Docker are ruled out for it.
3. Runs work in a `--no-local` clone under `RO_RUNS_DIR`, and their branch
   is fetched back; the source repository is never shared with the agent.
4. The run's environment becomes an allowlist.
5. Production services run under their own users, none in `sudo`,
   `docker` or `adm` (F-01).
