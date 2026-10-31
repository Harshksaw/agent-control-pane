# Worker controls: auto-update on/off, restart worker, end all agents — Design

Date: 2026-10-30. Decision: D-057. Status: **approved 30 Oct**; the owner
accepted all three proposals in §8. W-8a to W-8e built (backend and e2e, #121);
W-8f and W-8g built (panel and docs). This is W-8 of
`2026-10-29-worker-control-panel-design.md`.

On 30 Oct the owner chose three controls for the worker panel: an auto-update
switch, a worker restart and an "end all agents" button. Changing an agent and
restarting one were already built (each tab's menu, P8,
`apps/web/app/components/workspace/agent-menu.tsx`), so they are not part of
W-8.

## 1. Why

- **Auto-update** can be turned off only by setting `RO_AUTO_UPDATE=off` on
  the machine. The owner has no access to the machines (D-056 §1), so they
  cannot hold a worker on its version while they test a release on another.
- **Restart worker:** a worker that seems stuck (for example, it keeps saying
  `unknown` or stops reporting projects) can be restarted only over SSH today.
  Agents run in tmux and survive a restart (parallel-agents spec §4.3), so
  restarting the worker is cheap.
- **End all agents:** ending ten tabs one at a time takes ten menus and ten
  confirmations.

## 2. What exists

- `UpdateCommand` (control plane to worker, field 16) with `MODE_CHECK` and
  `MODE_INSTALL`, and `UpdateStatus` (worker to control plane, field 16),
  which carries `auto_update`. They are relayed by
  `go/internal/controlplane/updates` with one command in flight per worker.
  Its waiter race was fixed in #120.
- `update.Config.AutoUpdateOff` is read once, from `RO_AUTO_UPDATE`.
- `daemon.ErrRestartForUpdate` leads to `reexec` (`go/cmd/ro-worker/reexec_unix.go`).
  On other platforms `reexec` returns an error and leaves the restart to the
  service manager.
- `terminals.Commands.End` ends one live session. It refuses with `ErrBusy`
  while that slot has a request pending.
- The `update_control` feature is offered only when the worker can replace
  its binary (`cfg.Binary != ""`).

## 3. Auto-update on/off

**The setting lives on the worker,** in a file `auto-update` in its state
directory (`RO_WORKER_STATE_DIR`), holding `on` or `off`. The worker owns it.
The control plane keeps nothing, so **no new table**. It survives restarts and
updates, and it goes away when the state directory does.

**Precedence:**

1. `RO_AUTO_UPDATE=off` on the machine always wins. It locks auto-update off,
   and the switch shows *Off — set on the machine* and is disabled. The
   person at the machine outranks the dashboard.
2. Otherwise the file decides.
3. With no file, auto-update is on (D-033's default).

**Protocol (additive):**

- `UpdateCommand.Mode` gains `MODE_AUTO_UPDATE_ON = 3` and
  `MODE_AUTO_UPDATE_OFF = 4`. The worker writes the file (by rename), changes
  the updater's setting at once, and answers with the `UpdateStatus` that
  follows. Turning it on also runs a check, as a welcome would, so a pending
  release starts to install.
- `UpdateStatus` gains `bool auto_update_locked = 7`, true when
  `RO_AUTO_UPDATE=off` is set.
- A new feature, `auto_update_setting`, is offered with `update_control`. An
  older worker shows the switch disabled, with the reason "update this worker
  first".

**API:** `PUT /api/v1/workers/{id}/update/auto` with `{"enabled": bool}`, next
to the existing `/update/check` and `/update/install`. It returns the new
update state, or `409 locked` when the machine has `RO_AUTO_UPDATE=off`.
`Worker.update` gains `auto_update_locked`. It uses the same relay and the
same one-in-flight rule as the update routes. Two new ledger events:
`worker.auto_update_requested` records `requested` before the command is sent,
and `worker.auto_update_changed` records the worker's answer once it comes
(`enabled` as the worker reports it, `requested`, `locked`); with no answer,
only the request is recorded (#121 LOW-3). A setting file that is there but
cannot be read counts as off, and the status's reason says so (#121 LOW-2).

**Update now** keeps working while auto-update is off (D-056 unchanged).

## 4. Restart worker

**Protocol (additive):**

- A new control-plane-to-worker message `WorkerRestart { string request_id = 1; }`
  on `ControlPlaneMessage` field 17.
- A new worker-to-control-plane message
  `WorkerRestartReply { request_id = 1; bool accepted = 2; string reason = 3; }`
  on `WorkerMessage` field 18.
- A new feature, `worker_restart`, offered only on unix, where `reexec`
  works.

**Worker:** if a supervised execution is running (`Busy()`), it refuses with
"a run is active". Otherwise it answers `accepted`, and then cancels its run
context with a new `ErrRestart`, which `main.go` handles like
`ErrRestartForUpdate` (stop, then `reexec` the same binary). tmux sessions are
untouched: the new process re-attaches every `ro-*` session and announces it,
as after an update. Browser terminals see the stream close and reconnect, as
they do after an update.

**Control plane:** `POST /api/v1/workers/{id}/restart` returns `202` with
`{"request_id"}` once the worker has accepted, `409 busy` with the reason
when it refuses, and `504` after 10 s without an answer. At most one restart
per worker per 60 s (`429`), so a script or a double-click cannot put a worker
into a loop. A new ledger event `worker.restart_requested`.

**The panel** shows *Restarting…* until the worker's `last_connected_at` is
later than the moment it accepted, then *Restarted*. The control plane
already tells the new process from the old one by its `instance_id`, which
the API does not need to expose. If it is not back within 60 s, the panel
says "not back after 60 s; it may need a look on the machine".

**Not included:** restarting a worker that does not answer. A hung worker
cannot take a command; a fix for that belongs on the machine (systemd
watchdog), not here.

## 5. End all agents

**Control plane only. No protocol change.**
`POST /api/v1/workers/{id}/terminals/end-all` calls `Commands.End` for each
live session the account owns on that worker. It answers
`{"ended": [request ids], "skipped": [{"session_id", "reason"}]}`. A slot
with a request already pending is skipped as `busy`, not failed. The worker
being offline is `409` with nothing sent. A new ledger event
`worker.end_all_requested` records the counts, on top of the
`terminal_session.end_requested` events per session that each `End` already
writes.

**The main slot is ended too**, exactly as ending its tab does
today. It starts again on Start again or after a worker restart (§4.4 of the
parallel-agents spec).

**The panel:** an *End all agents (N)* button that asks first: "End N agents
on <worker>? Their terminals close; the folders are not touched." The button
is disabled with N = 0 or while the worker is offline.

## 6. Security

- All three are owner-only, need a session, and follow the same ownership
  check as every other worker change. A worker acts only on a command that
  comes over its own authenticated connection.
- No command carries a path, a binary, a URL or a version. The restart re-execs
  the binary already on disk. The switch writes one word into the worker's
  own state directory.
- The machine's `RO_AUTO_UPDATE=off` cannot be overridden from the dashboard.
- The restart limit (one a minute) and the busy refusal stop the dashboard
  from interrupting a supervised run or from looping a worker.
- Nothing parses terminal output, and nothing records input. "End all" uses
  the existing end path unchanged.

## 7. Tasks

Claude Code builds all of W-8, the UI included (D-037).

| # | Task | Done |
|---|---|---|
| W-8a | Protocol: the two new modes, `auto_update_locked`, `WorkerRestart`, `WorkerRestartReply`, the two features. `buf breaking` green | [x] |
| W-8b | Worker: the `auto-update` state file and precedence, live change in `Updater`; tests for locked, on, off and file missing | [x] |
| W-8c | Worker: `WorkerRestart`, busy refusal, `ErrRestart` to `reexec`; test that tmux sessions are re-announced | [x] |
| W-8d | Control plane: the three routes, `update.auto_update_locked`, rate limit, ledger events, OpenAPI, `@ro/api-client` | [x] |
| W-8e | e2e: toggle (including locked), restart with a session that survives, end all with one slot busy | [x] |
| W-8f | Panel: the switch, Restart worker, End all agents, every state in words; vitest and Playwright | [x] |
| W-8g | Docs: the guide's updating page and a new "Controlling a worker" section | [x] |

As built (W-8a to W-8e), beyond the text above:

- `UpdateInfo` also carries `can_set_auto_update` and `can_restart`, from
  the worker's connection, so the panel can disable each control for an
  older worker (or a Windows one, for restart) without guessing.
- The worker also refuses a restart, with "an update is being installed",
  while it downloads or swaps in a release.
- The switch answers `502 not_saved` when the worker could not write its
  setting (it then changes nothing). A setting file holding neither `on`
  nor `off` is reported in the worker's log and read as no file (on).
- The restart's request id uses the update requests' `ureq_` prefix; the
  limit of one a minute counts a restart the worker accepted, or one it
  did not answer in time, but not a refusal or one that never reached it.
- End all also skips, without failing, a tab that ended meanwhile
  (`not_live`) or whose worker went away meanwhile (`worker_offline`).

As built (W-8f, W-8g):

- The three controls sit in the worker panel of #118, now titled *Worker
  control*, in the rail and in the Details tab. A followed restart is kept by
  the page, so it survives the panel moving between the two.
- *Restarted* shows once the worker is online with a `last_connected_at`
  later than the one the panel saw before it sent the restart: the server's
  times are compared with each other, not with the browser's clock, which
  may be off.
- `ApiError` in `@ro/api-client` carries `retryAfterSeconds`, so a `429`
  says how long to wait; the panel also keeps Restart worker disabled for the
  minute after a restart it saw accepted.
- The switch shows *downloading* beside it while a release downloads, and
  says that turning it off does not stop it (#121's LOW-4).
- The guide is `docs/install.md`: "Updating a worker" gains the switch, and a
  new "Controlling a worker" section covers restart and end all.

W-8a to W-8e first in one PR, then W-8f and W-8g in a second.

## 8. Questions the owner answered (30 Oct)

1. **Precedence:** `RO_AUTO_UPDATE=off` on the machine locks the switch. **Chosen.**
2. **Restart during a supervised run:** refused. **Chosen.**
3. **End all and the main slot:** ended too. **Chosen.**
