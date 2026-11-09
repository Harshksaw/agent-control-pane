# Failure model

What can fail, how each failure is noticed, what happens, and what is and
isn't guaranteed. It covers the transport that exists today (workers,
terminal sessions) and the supervised runs proposed in
`docs/superpowers/specs/2026-10-15-supervised-runs-design.md`, marked
**(proposed)** until the owner approves them.

The rule behind every answer: **the control plane must not be a dependency
of the work.** Losing it loses control and visibility for a while, never the
work itself, and never the limits on the work. A corollary added after
review: **the worker must not be a dependency of the limits either.** The
wall-clock limit is enforced by systemd, so it holds even if `ro-worker`
dies.

## Terms

- **Intent:** what someone asked for, recorded at once (e.g. "cancel this
  run"; a human's approval click). It is never an error to ask twice. It
  takes effect when the worker applies it.
- **Observation:** what a worker confirmed happened (e.g. "this execution's
  cgroup is empty").
- **Last heard:** when the control plane last heard from an execution's
  worker, kept in memory and renewed by every heartbeat (every 10 s).
  It decides only what is *shown*: no word for 2 minutes means
  "unreachable", which is not an outcome.
- **One writer:** in v1 only the worker an execution was dispatched to can
  report on it, with its live credential. A retry, later, is a new
  execution with a new id, so old and new can't be confused.

## Failures

### F1. The control plane restarts (seconds to minutes)

| | |
|---|---|
| Noticed by | Workers: their connection drops. Browsers: requests fail. |
| Today | Workers reconnect with backoff, and open sessions are ended on start (`RecoverAfterRestart`). tmux keeps every terminal running. Open browser tabs reconnect and re-attach. |
| Runs (proposed) | Executions carry on. Their limits are enforced on the worker and by systemd, and their policy on the worker. Events are buffered (fsync'd) and replayed from `last_contiguous_seq + 1` after reconnect. The reconnect sequence re-sends pending dispatches and cancels (design §4). "Last heard" starts fresh after the restart, so the restart itself never shows anything as unreachable for long, and never makes anything `lost`. |
| Guaranteed | No work or limit depends on the control plane being up. No event the worker buffered is lost, up to the buffer bound (F9). |
| Not guaranteed | Approvals can't be *answered* by a human while it is down. They keep waiting until their expiry (F7). |

### F2. A worker's connection drops briefly (network blip)

| | |
|---|---|
| Noticed by | The control plane: no heartbeat within the session timeout (30 s). The worker: a read or write fails, or no heartbeat ack arrives. |
| Today | The worker session ends as `disconnected`. The worker reconnects and opens a new session, which supersedes the old one. Terminal tabs get the offline frame, then re-attach. Since #33, connections register in the order their sessions were opened. |
| Runs (proposed) | Same as F1 from the execution's point of view. A blip under 2 minutes doesn't even show as "unreachable". |
| Guaranteed | A blip never restarts an agent or a terminal, and never denies an approval. |

### F3. A worker is unreachable (crash, machine off, long partition)

| | |
|---|---|
| Noticed by | The control plane: nothing heard for 2 minutes. |
| Runs (proposed) | Shown as **unreachable**, which is not final. Only after the execution's deadline plus a grace period (default 5 min) plus the 5 s stop window is it recorded as `lost`, with `termination = unverified`. By then the work has ended on its own, even if the worker died: the scope's `RuntimeMaxSec` + `TimeoutStopSec` on the host, the in-container `timeout -k` in a container. This doesn't hold in the labelled process-group fallback. |
| If the worker comes back | It sends its buffered events and, if the execution finished meanwhile, its end report. Both are **accepted**, marked `received_late`, and the true outcome replaces `lost`. The timeline shows that it was late. |
| Guaranteed | An unreachable worker never blocks the control plane, and its true record is never thrown away. |
| Not guaranteed | Knowing the outcome before the worker returns. If the machine never returns, the run stays `lost`, termination unverified. |

### F4. The worker process dies or restarts, machine still up

| | |
|---|---|
| Today | tmux keeps terminal agents alive. The new worker re-announces and re-attaches. |
| Runs (proposed) | The executions' scopes keep running without the worker, under their `RuntimeMaxSec`, so the deadline still holds. v1 does not re-adopt a running ACP agent: the stdio pipe died with the old process. On start, the worker reads its execution records. A record from another machine (its `machine_id` differs) is left alone: that is a copied state directory (F12). Otherwise the worker finds each scope and stops it with the F5 escalation, after confirming the `RO_EXECUTION_ID` tag in the process-group fallback, and reports each as ended with `outcome = failed`, `stop_reason = worker_restarted`, `termination = verified` and the worktree kept. A scope the backstop already stopped is reported as `limit_reached` / `wall_clock` instead (F6): systemd keeps a timed-out scope as failed with `Result=timeout` until it is reset (checked on this VPS, 15 Oct), and on the container path `timeout` exits 124, or 137 after `-k`. If the machine rebooted since (the record's `boot_id` differs), every process is gone, and the end is reported as `worker_restarted` with `termination = verified`. If the scope is simply not found on an unchanged boot, the worker reports nothing and logs it; the run becomes `lost` (F3). This one end report per execution is the recovery end report: the restarted process is a new instance, and F12 allows it only this report. The worker resets the scope once its end report is acknowledged. Whether ACP `loadSession` could resume them is a later question (both adapters advertise it; the spike didn't exercise it). |
| If the worker never restarts | Nothing supervises the executions any more, but `RuntimeMaxSec` still ends them at their deadline. The run becomes `lost` after the grace period (F3). The worker's systemd unit restarts it on failure (`infra/deploy`, #39), but not after exit 3 (revoked): see F11. |
| Guaranteed | No execution runs past its deadline, whatever happens to the worker. |

### F5. The agent ignores cancel, or spawns children

| | |
|---|---|
| Noticed by | The worker: no end of turn within the grace period after the ACP `session/cancel`. |
| Runs (proposed) | Bounded escalation, all on the worker: ACP `session/cancel` (plus pending permission requests answered as cancelled) → 10 s → stop the execution's scope (SIGTERM to the cgroup) or `docker stop` → 5 s → SIGKILL to the cgroup or `docker kill` → verify that the cgroup is empty or the container gone. Only then `termination = verified`. If verification fails, the end is reported as `unverified` with the leftover PIDs, never as a clean stop. |
| Guaranteed | Everything the agent started is gone, in a container or in the execution's own scope on the host. On this VPS (15 Oct), stopping a scope killed a `setsid` child, which escapes its process group. The ACP spike showed neither SDK's own stop is enough: Coder kills only the agent, Caelis its process group. |
| Not guaranteed (no systemd, e.g. macOS) | In the process-group fallback, a child that left the group can survive. Such runs are labelled, and their stops reported as unverified. |

### F6. A limit is reached

| | |
|---|---|
| Wall clock | Enforced twice: by the worker's monotonic timer (the clean path, F5), and by a backstop that needs no worker: systemd's `RuntimeMaxSec` with `TimeoutStopSec=5s` on the scope, or `timeout -k 5s` as the container's entrypoint. A process ignoring SIGTERM is SIGKILLed at most 5 s later (checked on this VPS). Then `outcome = limit_reached`, `stop_reason = wall_clock`, **recorded by the worker**: at once on the clean path, and after a restart if the backstop fired first (F4). If the worker never returns, nobody records it: the run is `lost` (F3), although its deadline held. |
| Tokens | Only if the adapter reports usage (not yet seen live; plan task A0). Checked as reports arrive, so it can overshoot by up to one model turn. Labelled "best effort". |
| Money | No ceiling in v1. Cost is shown only if reported. A real ceiling needs a provider-side hard cap or enforcement on the model request path. |

### F7. An approval is never answered

| | |
|---|---|
| Runs (proposed) | One rule: a request waits until its expiry (default 30 min), whether or not the control plane is reachable. A request raised while the control plane is away is queued and sent on reconnect. At expiry the worker answers **deny** (fail closed) and records it. A human's click is an intent: if it arrives after expiry it is shown as "too late", and the worker's answer is the record. |
| Guaranteed | No request that was *asked* is allowed without an answer. |
| Not guaranteed | That the agent asks. ACP permission is cooperative, so on the host the policy is advisory (design §6). Container isolation enforces through mounts. |

### F8. A duplicate, stale or conflicting message

| | |
|---|---|
| Dispatch | The execution id is the dispatch id. The worker writes and fsyncs its execution record before starting any process, and answers a repeat with that record's state (`accepted`, `running`, or `ended` + the end report). Nothing starts twice. |
| Events | The control plane accepts only `last_contiguous_seq + 1`. A repeat with identical content is ignored. **A repeat with different content is an integrity error:** recorded and shown on the run, never silently dropped. This can happen if a power loss lost a sent-but-unsynced event, which fsync-before-send prevents. |
| Wrong sender | A report about an execution from any worker but its own is refused. So is a report from a superseded connection of the right worker: only the current connection is routed (#33). A report from a worker process other than the one that accepted the execution is refused too, except one recovery end report from a restarted instance of it (F12). |
| Gap over accepted events | After a lost ack, a gap may cover seqs already stored. Stored events are kept; the gap applies only past `last_contiguous_seq`. |

### F9. The worker's event buffer fills (control plane away for long)

| | |
|---|---|
| Runs (proposed) | The buffer is bounded per execution (default 10,000 events or 8 MiB, on disk in the execution directory). When it's full, the worker replaces a run of the oldest tool-progress events with one `gap` event that **covers their seq range**. It never drops approval, limit, cancel or end events. The control plane advances past the gap, so replay stays contiguous, and the timeline says what is missing. |

### F10. The database fails

| | |
|---|---|
| Today | API requests fail with 500. The gateway refuses *new* worker connections until it can check credentials. Open terminals keep streaming, since tmux and the bridge don't need the database for bytes. |
| Runs (proposed) | Executions carry on, and workers keep buffering, since acks stop. "Last heard" is in memory and heartbeats still arrive, so a database outage never marks a connected execution unreachable or lost. Ingest resumes when the database returns. |

### F11. A worker or its credential is revoked mid-run

| | |
|---|---|
| Today | The gateway closes the connection, and the worker exits 3 on its next connect. Its systemd unit does not restart it. |
| Runs (proposed) | Revoking a worker first records a cancel intent for its executions. On the exit-3 path the worker runs the F5 escalation for every execution it holds before exiting. If it can't, `RuntimeMaxSec` still ends them. They become `cancelled` if the worker reported, else `lost` after the grace period. |

### F12. One worker identity runs on two machines

| | |
|---|---|
| Today | The state-directory lock is a host-local `flock`. A copied state directory (a restored backup, a cloned VM) carries the same worker id and credential to a second machine. Both pass the gateway's checks, and each new connection replaces the other's, as two processes on one host did before the lock (seen 12 Oct). An execution on the replaced side keeps running while its reports are dropped. |
| Runs (proposed) | Each `ro-worker` process picks a random `instance_id` at start and sends it in its hello (a new field). A hello from the **same** instance replaces the current connection, as today: a reconnect keeps its executions. A hello from a **different** instance is refused while the current connection is live, and retries every few seconds for a minute, then with backoff. It gets in once the old connection has gone: at once after a clean shutdown (the worker says goodbye), and after a crash once the heartbeat timeout ends the old connection. The worker page shows "a second copy of this worker is trying to connect". Each execution records the instance that accepted it, and the `machine_id` and `boot_id` of that process's host in the worker's own record. Events and reports from any other instance are refused, with one exception: **the recovery end report.** A restarted instance may send one `ExecutionEnded` for an execution an earlier instance accepted, once the gateway has let it in (so the earlier connection is gone), and only on the same machine: an end it verified itself (it stopped the scope, found the scope's `Result=timeout`, or saw a new `boot_id`), or the end the accepting instance (or an earlier restarted one) had recorded before it stopped, relayed unchanged with that end's termination (D-064). Identical repeats of that one end are allowed. The control plane records that instance as the execution's recovering instance and refuses anything else from it. A copy on another machine fails the `machine_id` check and reports nothing (F4). |
| Guaranteed | One process speaks for a worker identity at a time, on any number of machines. An execution's events come only from the process that runs it; its end comes from that process or, after a restart on the same machine, from one recovery report: an end the restarted process verified, or the end the accepting process (or an earlier restarted one) recorded (D-064). |
| Not guaranteed | Which copy wins: the first one connected keeps the identity. If the other copy gets in during a long partition, the first copy's executions still end at their deadline (F6), but go unreported and become `lost` (F3). |
| Cost | After a crash, a restarted worker waits up to the heartbeat timeout before it reconnects. This applies to terminal sessions too. |

## What this does not protect you from

Stated plainly, as `docs/product.md` asks:

**The run user is the boundary, and only for supervised runs (D-049).** A
supervised real agent runs as `ro-run`, a second user with no sudo, in its
own clone of one branch. That keeps out the worker user's home, its state
directory and `rowk_` key, your git, SSH and `gh` credentials, your tmux
server, the worker user's systemd manager, the worker's
`/proc/<pid>/environ`, and every other cgroup. It does not keep out:

- **The network.** A run can reach anything the machine can, and so it can
  send its own provider token anywhere. Nothing filters egress.
- **World-readable files** on the machine, as for any user.
- **Other runs on the same worker.** They all run as `ro-run` with the same
  group, so one run can read another's clone and its copy of the provider
  sign-in. All runs on a worker belong to one owner. Per-run users are later
  work.
- **The run's own sign-in and what comes with it (D-077).** The agent can
  read the provider token it runs on and send it anywhere. A copied sign-in
  has no refresh token, so it cannot outlive its access token or touch your
  own sign-in, but it is a live token until then. A setup-token
  (`ro-worker sign-in claude-code`) or an API key read by an agent is a
  long-lived credential: a setup-token works for about a year, a key until
  it is revoked, wherever it was sent. `ro-worker sign-in claude-code
  --remove` only removes the token from the worker; to make a leaked one
  useless, revoke it in your claude.ai account settings (a key, in its
  provider's console). The worker deletes the copied sign-in file it wrote,
  where it wrote it, at every end of its run, a restarted worker's
  included, even when it keeps the run's folder; a copy the agent moved
  elsewhere is not tracked (it could send the token anywhere anyway). Claude brings your
  account's synced plugins and skills into the run, and Codex its bundled
  skills; the claude.ai connectors are kept out.
- **Commands the agent does not ask about.** Claude Code runs commands it
  judges safe without asking, so approvals never see them; Codex writes
  files through shell commands, so a policy on paths cannot see its writes.
- **The agent's cancel ends the turn, not the work.** ACP's
  `session/cancel` ends the agent's turn but leaves the commands it started
  running (A0). They end because a run's cancel, like every end of a run,
  then stops its whole scope (D-026); nothing short of that does.
- **What you merge.** The run's branch comes back through a fetch, and the
  worker never runs git inside the run's clone. But a hook, a build script
  or a CI file in that branch runs with *your* rights once you check it out
  or merge it. Review it as you would a stranger's pull request.

**Where there is no boundary:**

- **Interactive terminals and the Home agent** run as the worker's user, with
  its environment (D-045, D-046). That is on purpose: you work there. Such an
  agent can do anything that user can: read the worker's key
  (`credential.json`), your sign-ins and keys, and reach the network.
  `ro-worker` is not dumpable, so they cannot read its memory or environment
  through `/proc`, but its files are theirs.
- **Host isolation** (`ISOLATION_HOST`) runs the agent as the worker's user
  in a worktree that shares the repository's `.git`. It is for tests and the
  mock agent only. The control plane never chooses it for a real agent, and
  the worker refuses it for one. A machine without the run user (macOS, or
  Linux installed without root and without `sudo ro-worker setup-run-user`)
  gets no supervised real-agent runs. Containers (Milestone C) are not
  built yet.
- **Approvals are advisory.** The agent decides when to ask.
- **The production host is the operator's.** The hosted services run under
  their own users, none in `sudo`, `docker` or `adm`, only once the operator
  has applied that stage (`infra/deploy/README.md`). Builds still run as the
  administrator user, so a compromised build dependency reaches root there.

**Limits and the record:**

- **Token and money limits are not hard ceilings.** Wall clock is.
- **The record is not tamper-evident in v1.** Whoever controls the
  database can edit it.
- **Verified stops need Linux with systemd** and lingering, or the worker
  as a delegated system service, and for a run user Linux 5.14 or later
  (`cgroup.kill`). A run user's stop is verified: it cannot leave its scope,
  and the scope's stop reaches it whatever it runs as. **A host stop is
  never reported verified,** since an agent of the worker's own user can
  move itself into another of that user's cgroups and survive it. On macOS,
  stops are reported as unverified.
- **One gap in the backstop.** A worker that dies between starting a run's
  scope and arming its kill timer leaves only systemd's own limit, which
  cannot kill the run user's processes. The run then lives until the worker
  is restarted and recovers it.
