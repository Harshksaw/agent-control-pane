# Worker control panel: versions, "Check for update" and "Update now" — Design

Date: 2026-10-29. Decision: D-056 (amends D-055). Status: W-1 to W-7 built
(the owner asked for the whole feature in one go, so Claude Code built the
UI too, instead of the D-017 default); W-8 specified in `2026-10-30-worker-controls-design.md` (D-057).
The owner asked on 29 Oct for a panel in the workspace sidebar that shows
versions and lets them control the worker: check for an update, update,
and later change or restart the agent. "Full" was chosen over the
read-only first step. **Who builds each task is the owner's call; the
splits below are the D-017 defaults, not assignments.** The owner chose Claude
Code for all of W-1 to W-7.

## 1. Why

The Explorer showed "Update this worker to browse files" and the owner had
no way to see the worker's version, what the server offers, or why nothing
was happening. Today a worker looks for an update only in its welcome
(`Updater.Offer`, once per connection), so the owner cannot ask it to look
again, and has no access to the machines to read its log.

## 2. What exists

- `Worker.worker_version` is in the API. The control plane's own version
  is in `/health`.
- The worker's `Updater` (`go/internal/worker/update`) already decides
  everything that matters: newer final release only (`wanted`), the
  signature check, `Busy()` waiting with a retry, `ErrNotWritable` for
  root installs, and a "failed before" state that stops a loop.
  `RO_AUTO_UPDATE=off` removes the updater.
- Nothing reports any of that back. Reasons are only log lines.

## 3. The panel (per worker, workspace sidebar)

1. **Versions:** "Worker v0.3.0 · Server offers v0.4.0", plus a state chip:
   `up_to_date`, `update_pending` (will install), `waiting_for_run`,
   `auto_update_off`, `not_writable`, `failed_here` (a version that rolled
   back), `downloading`, `restarting`, `unknown` (an older worker that
   reports none of this).
2. **Capabilities:** the features the worker negotiated (file browser,
   agents it can run). This replaces "Update this worker to browse files"
   with the real reason, and links to the panel.
3. **Actions:** *Check for update* and *Update now* (§4). Disabled with
   the reason when the worker is offline, up to date, or old enough to
   know neither.
4. **Later:** change or restart the agent (D-035 exists), auto-update
   on/off per worker, restart the worker. Each is its own control message
   and its own decision.

## 4. Behaviour of the two buttons

- **Check for update** asks the worker to run the same steps as a welcome
  (`Offer`) now, and report the outcome. It never installs by itself
  unless auto-update is on.
- **Update now** is the same but installs even when auto-update is off, if
  the worker's binary is writable. It is the owner's explicit consent for
  that one update.
- **The dashboard never sends a binary or a version to install.** The
  worker always updates to the release the control plane offers, verifies
  the ed25519 signature itself, refuses a downgrade or a dev build, and
  waits while a supervised run is active (the owner sees
  `waiting_for_run`). This is D-033's trust model unchanged.
- **Failure is a result, not a hang.** The worker answers with its state;
  the control plane gives up after a timeout and the panel says "no answer".

## 5. Protocol and API (additive only)

- **Worker protocol:** a control-plane to worker `UpdateCommand`
  (`mode`: check or update, plus a request id) and a worker to
  control-plane `UpdateStatus` (state, current version, offered version,
  reason). Both new fields and messages; no renumbering. The worker also
  sends its `UpdateStatus` in its hello and after any change, so the panel
  is right without a click. A worker without the capability
  (`update_control` in features) is shown as `unknown`.
- **Control plane:** `POST /api/v1/workers/{id}/update-check` and
  `/update` (owner only, session required, rate limited to one in flight
  per worker); `Worker` gains `offered_version`, `update_state`,
  `update_reason`, `auto_update`. OpenAPI and `@ro/api-client` regenerate.
- **Data:** nothing persisted beyond the live connection, except ledger
  events `worker.update_checked` and `worker.update_requested` (no
  binaries, no URLs). **No new table.**
- **Releases:** the offered version is the control plane's `server_version`
  as it is today.

## 6. Security

- Owner-only, like every worker change. A worker only acts on a command
  over its own authenticated connection.
- The command carries no URL, version or file. A compromised control plane
  can already offer a release, but not an unsigned one: signature
  verification stays on the worker and the key is built into the binary.
- "Update now" does not bypass `Busy`, the downgrade rule or the failed
  version rule. Overriding those is out of scope.

## 7. Tasks

| # | Task | Default side |
|---|---|---|
| W-1 | Protocol: `UpdateCommand`, `UpdateStatus`, `update_control` feature. `buf breaking` green | Claude Code |
| W-2 | Worker: report state from `Updater`; handle the command; tests incl. busy, off, not writable, failed | Claude Code |
| W-3 | Control plane: relay, two routes, `Worker` fields, ledger events, OpenAPI, api-client | Claude Code |
| W-4 | e2e: check and update with a fake release server, including the busy case | Claude Code |
| W-5 | Sidebar panel: versions, chip, capabilities, the two buttons, states | Gemini or Codex |
| W-6 | Replace "Update this worker…" with the panel's reason | Gemini or Codex |
| W-7 | Docs: how updating works and what each state means | Claude Code |
| W-8 | Auto-update on/off, restart worker, end all agents: `2026-10-30-worker-controls-design.md` (D-057). Agent change and restart were already in each tab's menu (P8) | Claude Code (D-037) |

W-5 and W-6 build against W-3's contract and need nothing from the worker.

## 8. Open questions

- Should "Update now" be allowed when auto-update is off? (Proposed: yes,
  it is explicit consent for one update.)
- Should the panel also show the VPS release state (published, signed)?
  Proposed: no; the control plane only knows what it serves.
