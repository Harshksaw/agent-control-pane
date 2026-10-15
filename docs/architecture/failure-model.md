# Failure model

What can fail, how each failure is noticed, what happens, and what is and
isn't guaranteed. It covers the transport that exists today (workers,
terminal sessions) and the supervised runs proposed in
`docs/superpowers/specs/2026-10-15-supervised-runs-design.md`. Those parts
are marked **(proposed)** until the owner approves them.

The rule behind every answer: **the control plane must not be a dependency
of the work.** Losing it loses control and visibility for a while, never the
work itself, and never the limits on the work.

## Terms

- **Intent:** what someone asked for, recorded at once (e.g. "cancel this
  run"). It is never an error to ask twice.
- **Observation:** what a worker confirmed happened (e.g. "every process of
  this execution is gone").
- **Lease:** how long the control plane keeps believing an execution is
  alive without hearing from its worker. It is renewed by every report, and
  the default is 2 minutes.
- **Fencing:** refusing work reports about an execution that has already
  ended. The execution id is the fencing token, because an execution is
  never handed to a second owner.

## Failures

### F1. The control plane restarts (seconds to minutes)

| | |
|---|---|
| Noticed by | Workers: their connection drops. Browsers: requests fail. |
| Today | Workers reconnect with backoff, and open sessions are ended on start (`RecoverAfterRestart`). tmux keeps every terminal running. Open browser tabs reconnect and re-attach. |
| Runs (proposed) | Executions carry on: the worker enforces the wall-clock deadline and the approval policy locally. Events are buffered on the worker, then replayed after reconnect from the control plane's `last_seq`, with duplicates dropped. Lease expiry is judged only after the control plane has been up for one full lease period, so its own downtime never makes a run "lost". |
| Guaranteed | No work or limit depends on the control plane being up. No event the worker buffered is lost, up to the buffer bound in F9. |
| Not guaranteed | Approvals that need a human cannot be answered while it is down. They wait up to their expiry, then are denied (F7). |

### F2. A worker's connection drops briefly (network blip)

| | |
|---|---|
| Noticed by | The control plane: no heartbeat within the session timeout (30 s). The worker: a read or write fails, or no heartbeat ack arrives. |
| Today | The worker session ends as `disconnected`. The worker reconnects and opens a new session, which supersedes the old one. Terminal tabs get the offline frame, then re-attach. Since #33, connections register in the order their sessions were opened. |
| Runs (proposed) | Same as F1 from the execution's point of view: it keeps running and replays its events. The lease survives a blip shorter than 2 minutes. |
| Guaranteed | A blip never restarts an agent or a terminal. |

### F3. A worker is lost (crash, machine off, long partition)

| | |
|---|---|
| Noticed by | The control plane: the lease expires (2 minutes with no report, judged as in F1). |
| Runs (proposed) | The execution ends with `end_reason = lost` and **`termination = unverified`**. The run's outcome is `lost`. Nothing is retried automatically in v1. |
| If the worker comes back | Its reports on that execution are refused (fencing). On reconnect the control plane tells it the execution has ended. The worker then stops whatever is left of it (F5), keeps the worktree and branch, and reports what it found as an orphan event, without reviving the run. |
| Guaranteed | A lost worker never blocks the control plane, and never writes over a later decision. |
| Not guaranteed | That the agent actually stopped while the worker was unreachable. The worker's local deadline still holds (F6), but nothing can confirm it until the worker returns. The review page says "termination unverified". |

### F4. The worker process restarts (crash or upgrade), machine still up

| | |
|---|---|
| Today | tmux keeps terminal agents alive. The new worker re-announces and re-attaches. |
| Runs (proposed) | v1 does not re-adopt a running ACP agent after a worker restart: the stdio pipe to the adapter died with the old process. On start, the worker finds its unfinished executions in its state directory, stops their process groups or containers (F5 escalation), and reports each as ended with `end_reason = worker_restarted` and `termination = verified`, keeping the worktree. Whether ACP `loadSession` could resume them is an open question for the spike, not a v1 promise. |
| Guaranteed | No execution keeps running unsupervised after its worker restarts. |

### F5. The agent ignores cancel, or spawns children

| | |
|---|---|
| Noticed by | The worker: no end of turn within the grace period after the ACP `session/cancel`. |
| Runs (proposed) | Bounded escalation, all on the worker: ACP `session/cancel` (and resolve pending permission requests as cancelled) → 10 s → SIGTERM to the execution's process group (or `docker stop` for a container) → 5 s → SIGKILL (or `docker kill`) → verify that no process of the group remains (or the container is gone). Then `termination = verified`. If verification fails, the end is reported with `termination = unverified` and the leftover PIDs, never as a clean stop. |
| Guaranteed | Everything the agent started is gone, whether in a container or in the execution's own systemd user scope on the host (a cgroup). Stopping a scope killed a `setsid` child on this VPS (15 Oct). The ACP spike showed neither SDK's own stop is enough: Coder kills only the agent, and Caelis kills its process group. |
| Not guaranteed (host, no user systemd) | In the process-group fallback, a child that called `setsid` or double-forked out of the group can survive. Such runs are labelled, and termination is reported as unverified if leftovers are found. |

### F6. A limit is reached

| | |
|---|---|
| Wall clock | Enforced by the worker's own timer from the dispatch. The control plane isn't needed. The same path as cancel (F5), with `outcome = limit_reached` and `stop_reason = wall_clock`. |
| Tokens | Only if the adapter reports usage (spike results). It is checked as reports arrive, so it can overshoot by up to one model turn. Labelled "best effort". |
| Money | No ceiling in v1. Cost is shown only if the adapter reports it. A real ceiling needs a provider-side hard cap or enforcement on the model request path. |

### F7. An approval is never answered

| | |
|---|---|
| Runs (proposed) | Each request has an expiry (default 30 minutes). On expiry, or if the control plane can't be reached when the policy says "ask a human", the worker answers **deny** (fail closed), records it, and the agent carries on or stops as it chooses. |
| Guaranteed | Nothing that needed approval is done without it. |

### F8. A duplicate or stale message

| | |
|---|---|
| Dispatch | The execution id is the dispatch id. A worker that already holds that execution answers "accepted" again and starts nothing new. |
| Events | `(execution_id, seq)` is unique. A replay after reconnect inserts only what is new. Out-of-order arrival is impossible within one connection. Across connections, replay starts from `last_seq + 1`. |
| Stale worker | Reports on an ended execution are refused (fencing, F3). |

### F9. The worker's event buffer fills (control plane away for long)

| | |
|---|---|
| Runs (proposed) | The buffer is bounded per execution (default 10,000 events or 8 MiB, on disk in the execution directory). When full, the worker drops the oldest tool-progress events but **never** approval, limit, cancel or end events. It records a `gap` event naming how many were dropped, so the timeline says so instead of looking complete. |

### F10. The database fails

| | |
|---|---|
| Today | API requests fail with 500. The gateway refuses new worker connections until it can check credentials. Open terminals keep streaming, since tmux and the bridge don't need the database for bytes. |
| Runs (proposed) | Workers keep running and buffering, as in F1. The control plane retries ingest. |

### F11. A worker or its credential is revoked mid-run

| | |
|---|---|
| Today | The gateway closes the connection, and the worker exits 3 on its next connect. |
| Runs (proposed) | Revoking a worker first records a cancel intent for its executions. They end as `cancelled` if the worker acts on it before the connection closes, else as `lost` (F3). |

## What this does not protect you from

Stated plainly, as `docs/product.md` asks:

- **Host isolation is not a sandbox.** An agent running on the host can
  do anything its user can: read your files, use your network, reach other
  machines. Its own cgroup makes a stop complete, but it confines nothing.
  Use container isolation for anything you would not run yourself.
- **Token and money limits are not hard ceilings.** Wall clock is.
- **The record is tamper-evident, not tamper-proof.** Someone who controls
  both the database and the worker can rewrite both. Someone who controls
  only one is detected.
- **Provider credentials live on the worker.** Anyone who controls the
  worker machine controls them. The control plane never sees them.
