# Install CodeBurn from the dashboard — Design

Date: 2026-11-22. Decision: D-089 (amends D-053). Backend and UI by Claude
Code (D-081). Status: **built** in the PR that adds this file. The owner
asked on 22 Nov for "an option, a click button, to install, so at least in
that workspace we can have it", and took both defaults: the workspace's
Usage section only, and allowed while a supervised run is active.

## 1. Goal

Claude Code's plan windows (5-hour, weekly) come only from CodeBurn
(D-058). D-053 made CodeBurn optional and installed only by a terminal
answer to `install.sh`, so most workers never get it, and the dashboard can
only show a command to run by hand. This adds a button that installs it on
that worker.

## 2. What it does

- **Where:** the workspace's Usage section (Details tab), where the hand-run
  command was: under "No plan limits" for Claude Code on the worker's own
  reader, and in the "Usage needs CodeBurn" and "not one this worker reads"
  notices. Not on the fleet card.
- **What runs:** on the worker, as its own user,
  `npm install --global --prefix ~/.local --ignore-scripts --no-audit
  --no-fund --loglevel=error codeburn@0.9.29`, at most 3 minutes. The
  version is `usage.CodeBurnVersion` in `ro-worker`, the line the reader
  knows (`0.9.`). CodeBurn has no install scripts; `--ignore-scripts` keeps
  any dependency's from running. Node is never installed.
- **Consent:** the click, after a confirmation that names the command, the
  machine and the user.
- **Refused by the worker, with its reason:** npm not on PATH; the version
  already installed; an install already running. Offered at all only where
  CodeBurn would be read: not with `RO_USAGE=off`, `RO_USAGE_QUOTA=off` or
  `RO_USAGE_READER=native` (the worker does not list the feature).
- **After it:** the worker reads usage again at once (`Hook.ReadNow`), so
  the plan limits appear within seconds. The reader looks for CodeBurn in
  `~/.local/bin` first, so an older copy earlier on the PATH (a sudo install
  in `/usr/local/bin`, say) cannot hide the one installed, and finds it
  there when the service's PATH does not list it.
- **Update:** over an older or unknown CodeBurn the same button reads
  "Update CodeBurn to 0.9.29".
- **Without npm:** no button; the section says why and keeps the command.

## 3. Contract

- Protocol (additive): `ControlPlaneMessage.usage_reader_install = 21`
  (`UsageReaderInstall{request_id}`), `WorkerMessage.usage_reader_status =
  22` (`UsageReaderStatus{request_id, state, installed_version,
  offered_version, npm_available, refused, reason}`), feature
  `usage_reader_install`, negotiated on top of `usage` with update control
  on the control plane.
- The worker answers a request at once: `INSTALLING`, or `refused` with its
  reason (nothing on the worker changed, so the control plane does not keep
  a refusal as the status). It reports the end (`INSTALLED`/`FAILED`) with
  the same request id, made from what that install found, and its status
  after every welcome. An end that arrives as the first answer (the
  `INSTALLING` one was lost) counts as taken, and is recorded.
- `POST /api/v1/workers/{id}/usage/reader/install`: 202 `{request_id}` once
  taken; 409 `refused` (detail: the worker's reason), `not_supported`,
  `worker_offline`; 503, 504 as the other worker controls. Owner only.
- `Worker.usage_reader` on `GET /api/v1/workers/{id}`: state (`unknown`,
  `idle`, `installing`, `installed`, `failed`), installed and offered
  versions, `npm_available`, the failure's reason. Held in memory with the
  connection, like `update`; never stored.
- Ledger: `worker.usage_reader_install_requested` (account, request,
  version) before the command is sent, and
  `worker.usage_reader_install_ended` (outcome) once per install asked
  since the control plane started.

## 4. What never leaves the worker

npm's output (logged locally, its last 2 KB on a failure), paths, the
home folder. A failure's reason is fixed words: "npm failed (exit code
N); the worker's log has its output", "npm took longer than 3m0s", "npm
finished, but CodeBurn 0.9.29 is not found…".

## 5. Risk kept

CodeBurn's dependencies are version ranges, resolved by npm at install
time, as with the installer's path today. `--ignore-scripts` stops code from
running at install; CodeBurn's code still runs every five minutes after.
Pinning its whole tree (a lockfile or hashes shipped in `ro-worker`) is left
for later.

## 6. Review

A challenger review (D-037) before the PR found, and this PR fixes: the
page could say "installing" forever after a worker restart (it now
believes any report newer than the one it was clicked on); an update over
an older CodeBurn earlier on the PATH could never succeed (lookup order);
a closing status could carry a retry's state (the end is captured before
another install may start); an end could be taken for a refusal (the
explicit `refused` flag replaced `accepted`); `--version` ran twice before
the answer (a cached version); the open question lost its version while
asking; after a failure with npm gone, neither a button nor the command
showed.

## 7. Tests

- Worker (`internal/worker/usage/install_test.go`): the npm arguments; no
  npm; the version already there; an older version updated; npm failing
  (its output stays out of the status); the timeout; one install at a time;
  an end missed while offline reported on the next connection;
  `CanInstallReader`; `LookPathOrLocal`. Hello lists the feature only when
  it can install.
- Control plane (`internal/controlplane/updates/usagereader_test.go`): taken
  and its end recorded once; a failure shown; a refusal changes no status;
  refused before sending (owner, offline, not supported, queue full); the
  connection going; the route's 202 and 409s.
- Dashboard: `lib/usage-reader.test.ts`; the browser suite
  `test_worker_usage_ui.py` asks, confirms, follows installing to the plan
  limits, shows a refusal, Update over an old version, no npm, and 390 px.
