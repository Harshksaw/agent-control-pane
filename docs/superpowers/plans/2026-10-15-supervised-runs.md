# Supervised runs: task plan

**Status: proposal, waiting on the owner's approval of the design**
(`docs/superpowers/specs/2026-10-15-supervised-runs-design.md`) and of the
state-model section. No task starts before then, except M0, which is done.

Every task names the fear it kills (**$** spending, **⚠** damage, **?**
can't tell what happened, **■** can't stop it) and how it is verified. UI
tasks are for Gemini or Codex (D-017), built against the contract in the
backend tasks.

Milestones, in order of payoff:
- **A:** one supervised run works end to end on the host, from the API.
- **B:** reach it from the dashboard on localhost, in ten minutes.
- **C:** container isolation.
- **D:** token budgets, if the spike allows them.

## M0: evidence

- [x] **ACP compatibility spike** (#40). Both Go SDKs pass the 22-cell mock
  matrix, and both real adapters pass the handshake. Recommendation:
  Caelis. Neither SDK guarantees the process tree is gone. Fear: all.
- [x] **A0. Real-prompt run (needs the owner's go-ahead: it spends model
  quota).** **Done 8 Nov** at the owner's go-ahead:
  `docs/research/2026-11-08-a0-real-prompt.md`, decided as D-077. Both
  adapters run on a cut-down sign-in with no refresh token; refresh rotation
  was answered by design, not tested. One small prompt per adapter in a scratch repository. Record:
  the tool-call `kind` and path fields (for policy classification),
  `usage_update` and `PromptResponse.usage`, how the turn ends on
  `session/cancel`, and whether an isolated `CLAUDE_CONFIG_DIR` /
  `CODEX_HOME` holding only credentials keeps the user's plugins and MCP
  servers out. Also check:
  - pinning the session mode through `configOptions`, and that the
    adapter reports the mode back;
  - whether the adapter can run with a repository's own agent settings
    (`.claude/settings.json`) not loaded;
  - what an OAuth token refresh does to the copied credentials and to the
    owner's own CLI login.

  Fear: ⚠ $ ■. Verify: transcripts redacted as in #40, and the spike's
  RESULTS updated.
- [x] **A0b. The run's sign-in (D-077).** `executor.Credentials` built for
  Claude Code and Codex: the sources in order, the cut-down copies, the
  expiry check against the run's limit, refusal `sign_in_unavailable`
  (protocol `REASON_SIGN_IN_UNAVAILABLE = 7`), group-readable files under the
  run user, `ro-worker sign-in claude-code`, Claude's connectors off
  (`ENABLE_CLAUDEAI_MCP_SERVERS=false`, `strictMcpConfig`), wired in the
  daemon. Docs: `docs/install.md` and the failure model's "not kept out".
  Fear: ⚠. Verify: unit tests with fixture homes (never the real ones), a
  dispatch refused for each missing or short-lived source, and the A0 probe
  re-run once against a worker built from the branch. Built and unit-tested
  (`internal/worker/signin`, executor tests with the mock as Claude and
  Codex); the probe re-run spends model quota and waits for the owner's
  go-ahead.

## Milestone A: one run, end to end, host isolation

- [x] **A1. Approve the model.** (Done 17 Oct: D-021–D-028.) The owner approves the state-model
  section and the decisions in design §13. Record them as D-0xx entries.
  Fear: all. Verify: DECISIONS.md entries, and the state-model status line
  changed from "proposal".
- [x] **A2. Domain types.** (Merged 17 Oct in #48.) `domain/execution`: AgentRun, Execution,
  outcomes and stop reasons, with state transitions as pure functions.
  `domain/approval`: ApprovalRequest and the typed policy, with
  `Classify(toolCall) → allow | deny | ask`. Fear: ■ ⚠. Verify: table tests
  for every legal and illegal transition, and policy tests per tool kind,
  including an unknown kind going to a human.
- [x] **A3. Migration and store.** (Merged 17 Oct in #48; scoping fixed in #85, D-038.) `00004_runs.sql`: agent_runs,
  executions and approval_requests; `events.subject_seq` with a partial
  unique index. Store methods, with the memory and Postgres contract suite.
  Fear: ?. Verify: contract tests on both stores:
  - only `last_contiguous_seq + 1` is accepted;
  - a gap event advances past its range;
  - commit, lost ack, compaction into a gap overlapping stored events,
    reconnect: stored events are kept and replay doesn't stall;
  - an identical repeat is ignored;
  - a different repeat is an integrity error;
  - a report from another worker, from a superseded connection of the
    same worker, or from another instance of it, is refused;
  - one recovery end report from a restarted instance is accepted and
    recorded as the recovering instance; a second one, or any event from
    it, is refused (failure model F12).
- [x] **A4. Protocol.** (Merged 17 Oct in #48.) `orchestrator.execution.v1` messages (design §4),
  oneof fields in worker.v1, the `managed_runs` feature, and `instance_id`
  in `WorkerHello`. The gateway refuses a hello from a different instance
  while the current connection is live (failure model F12). Fear: all.
  Verify: `buf breaking` clean; contract fixtures decoded in Go, TS and
  Python; old workers without the feature are never sent runs; two workers
  sharing one state directory in separate temp dirs (no shared lock):
  the second is refused and retries, never replaces the first, and gets in
  once the first says goodbye or times out.
  **A4 on the worker (2 Nov):** the protocol, `managed_runs`, `instance_id`
  and the gateway's refusal are on `main`; the worker side is split:
  - [x] **A4a. Reconnect backoff** (review A4-1, A4-2). A hello refused
    with `REASON_ANOTHER_INSTANCE_CONNECTED` retries every few seconds,
    not on the growing backoff, so a restarted worker gets in within
    seconds of the old connection ending (was up to ~65 s). Any other
    refusal but `REASON_UNAUTHORIZED` (a protocol version this control
    plane does not speak, an invalid hello) is retried at the longest
    backoff and logged as an error, instead of exiting: a worker without
    systemd would otherwise stay down. Verify: connection tests with a
    fake control plane.
  - [x] **A4b. The execution bridge** (review F-22, #87's follow-ups,
    D-062). A `connection.Hooks` that is the executor's `Sender`:
    `HeldExecutions` first after every welcome (an empty list too);
    `HeldExecutionsReply` → `Resume` (continue), `Cancel` (cancel), or
    stop-and-forget (unknown: the execution is stopped, its worktree kept,
    and once ended it is released without a report, so it is no longer
    held); `ExecutionDispatch` → `Dispatch` → `ExecutionAccepted` /
    `ExecutionRefused` with a typed reason; `ExecutionEventsAck` → `Ack`,
    and `EndAcked` on `end_recorded`; `ExecutionCancel` → `Cancel`, with
    `ErrRecovering` taken as accepted. Events and ends are sent only for an
    execution resumed or dispatched on the current connection; a send the
    queue refuses rewinds that execution to its acknowledged seq.
    `ApprovalDecision` waits for A7. The daemon builds the executor at
    start only with `RO_MANAGED_RUNS=on` (D-062), runs `ProbeRunUser`, and
    stops every execution with `StopRevoked` on the exit-3 path (F11).
    Verify: race-clean tests over a real connection to a fake control
    plane: dispatch, events, acks, end; reconnect with continue, cancel and
    unknown; a full queue; repeat dispatch; the revoke path.
    **Done:** `go/internal/worker/runbridge`; the executor gained
    `Forget`, `Replay`, `Acked`, `Busy` and typed refusal reasons; the
    worktrees live under `RO_EXECUTIONS_DIR` (default
    `~/.local/share/remote-orchestrator/executions`). Left for later: the
    protocol has no event kind for `mode_changed` or `cancel_requested`,
    which go out with no kind (their seq kept), and ACP reports cost but
    no token counts, so `Usage`'s token fields stay zero.

- [x] **A5. Worker executor: workspace and ACP.** (Merged 17 Oct in #48.)
  - A worktree and branch per execution.
  - An isolated agent config directory per execution (design §8).
  - The execution record written and fsynced before any process starts.
  - The ACP client on `caelis-labs/acp-go-sdk`, with the agent started by
    our launcher so we own its PID, and the session mode pinned and
    checked.
  - ACP updates (raw JSON for usage) translated into seq-numbered events,
    each fsynced to a bounded on-disk buffer before sending; gap events
    cover their range. Fear:
  ?. Verify: against the spike's mock agent, the event order is preserved,
  the buffer bound degrades with a `gap` event, and the buffer survives a
  worker restart.
- [x] **A6. Worker executor: stopping.** (Merged 17 Oct in #48 and #49.)
  - Every execution in its own systemd scope with `RuntimeMaxSec =
    duration + grace` and `TimeoutStopSec=5s` (process-group fallback,
    labelled, with an environment-tag check before any kill).
  - Lingering, or a delegated system service, checked at start; managed
    runs are advertised only then.
  - Cancel, deadline, revoke (the exit-3 path), the worker's own shutdown
    and an `unknown` execution all share one escalation: explicit
    `session/cancel` → stop the scope → kill → verify the cgroup is empty.
  - Unfinished executions are stopped on start (failure model F4); one
    the backstop already stopped (`Result=timeout`) is reported as
    `limit_reached`, and its scope reset after the ack. The execution
    record keeps the host's `machine_id` and `boot_id`: a record from
    another machine is left alone, and a new boot means the processes are
    gone. These are the recovery end reports (F12).

  Fear: ■. Verify:
  - the spike's non-cooperative mock agent with a `setsid` child: the
    scope stop leaves nothing, and `termination = verified`;
  - SIGKILL the worker mid-run: the scope still ends at `RuntimeMaxSec`,
    and the restarted worker reports `limit_reached` / `wall_clock`;
  - a child that ignores SIGTERM: the cgroup is empty within
    `RuntimeMaxSec + TimeoutStopSec`;
  - in the fallback, the child is reported as `unverified` with its PID.
- [x] **A7. Worker executor: approvals.** Policy evaluated locally; "ask"
  goes to the control plane (queued while it is away). One expiry rule:
  deny at expiry, never on a blip. A human's decision is applied only if
  the request is still pending, and the worker's answer is the record.
  Repositories carrying agent settings files are refused, unless A0 shows
  they can be ignored. Fear: ⚠. Verify: the mock agent's permission
  scenarios:
  - allow, deny, repeated, and cancelled while pending;
  - a 10 s blip during a pending request does not deny it;
  - a decision arriving after expiry is recorded as too late.

  **Done** (stacked on #156): `executor/approvals.go`, the bridge, and
  the runs service.
  - Every permission request is decided through `executor.Classify`
    (review A2-1 and A2-3 fixed on real tool calls: a committed symlink is
    followed, a path-less read or search goes to a person). Allow and deny
    are answered at once by `policy`; ask gets an `appr_` id and a 30 min
    expiry (`Config.ApprovalExpiry`), its `approval_asked` event is
    buffered, and it goes out as an `ApprovalAsked` of its own after the
    event and after each take-up. Only `allow_once` / `reject_once` are
    chosen; `Approver` and `DenyAll` are gone, and an unknown policy is
    refused at dispatch.
  - Expiry runs on the worker's clock (`Config.AfterFunc` in tests); a
    lost connection answers nothing. A decision is applied only while
    pending; a repeat of the applied one is ignored, any other after the
    answer is recorded once as `APPROVAL_OUTCOME_TOO_LATE` (protocol,
    additive). A stop or the agent withdrawing answers `cancelled`.
  - Control plane: decisions are sent again after every hello (the
    `HeldExecutions` continue) and at the next check after a full queue,
    the first click per request, while the request is pending; pending
    requests are closed as cancelled when the execution is lost, ends by a
    recovery end, or ends with its whole timeline stored
    (`Tx.CloseApprovalRequests`, contract case on both stores).
  - Agent settings: claude-code gets session/new `_meta`
    `settingSources: ["user"]` and `allowDangerouslySkipPermissions:
    false`, so the repository's `.claude/settings*.json` are not loaded
    and there is no bypass mode (checked 3 Nov without a prompt: the
    adapter then starts the Claude CLI with `--setting-sources=user` and
    no `--allow-dangerously-skip-permissions`, against
    `user,project,local` without it; A0 still to confirm with a real
    prompt); codex has no such option, so a base ref
    carrying `.codex/` is refused (`REASON_AGENT_SETTINGS`); OpenCode has
    no ACP adapter here.
  - Tests: `executor/approvals_test.go`, `runbridge/approvals_test.go`
    (10 s blip, expiry while away, too late), `runs/approvals_test.go`,
    `e2e/approvals_test.go` (HTTP allow, a decision while the worker is
    away, a worker restart while pending).
- [x] **A8. Control plane: runs service.**
  - Create run → choose the worker (v1: the owner names it) → dispatch.
  - Ingest events (contiguous, ack, integrity errors).
  - "Last heard" in memory, renewed by heartbeats; unreachable after
    2 min; `lost` only after deadline + grace; late reports accepted and
    marked.
  - The reconnect sequence (continue / cancel / unknown; re-send pending
    dispatches and cancels).
  - Cancel intent and approval routing.
  - **From #154's fourth challenge (D-064):** an `ExecutionEnded` identical
    to the stored end (ignoring the `recovery` flag), from the recovering
    instance or a later one on the same worker, is acknowledged with
    `end_recorded` and changes nothing. Today `domain/execution`
    `CheckSender` refuses a second end from the recovering instance and
    any end from a third instance (`storetest/runs.go` asserts both), so a
    lost `end_recorded` would leave the worker holding the execution
    forever. Update `domain/execution/doc.go` with it. Also: events that
    reach a connection before the execution's acceptance are dropped
    without closing the connection (the proto says so since #154).

  Fear: ■ ? ⚠. Verify: unit tests with a fake worker, and an end-to-end
  test in `go/internal/e2e` (as in #34) with the mock ACP agent:
  - create, run, approve, finish;
  - cancel mid-tool;
  - the deadline;
  - the control plane restarts mid-run, and events are replayed exactly
    once;
  - a database outage longer than 2 min doesn't make a connected run
    unreachable;
  - an unreachable worker returns after `lost`: its late report is
    accepted and replaces `lost`.

  **Done:** `go/internal/controlplane/runs`, the gateway's execution
  handler in `app.NewStack` (every welcome now lists `managed_runs`;
  workers still offer it only with `RO_MANAGED_RUNS=on`, D-062). No HTTP
  routes: A9 calls `Create`, `Cancel`, `Decide`, `Get`, `List`, `Events`.
  - The isolation is chosen once with `ChooseIsolation` and
    `Registry.RunUser` and stored, `executions.isolation` (migration
    00010, state model amended); a run needs the worker connected with
    `managed_runs`.
  - `end_recorded` per D-039; an identical repeated end is acked and
    changes nothing (D-064, `Execution.RepeatsEnd`, contract cases on
    memory and Postgres).
  - Events the store could not take (an outage, an early seq) are asked
    for again with an unsolicited `HeldExecutionsReply` continue from the
    stored seq, since the worker re-sends only after a reconnect.
  - The gateway tells the service of every heartbeat before it writes it
    (`ExecutionLiveness`), and keeps a connection whose heartbeat the
    store cannot record (from the old WIP, 2f114c3).
  - A worker reports a stop for its own shutdown as
    `cancelled`/`worker_shutdown`, which the domain now allows.

  Approvals only as far as A8 needs before A7: a request with an id is
  stored, the worker's answer recorded, a person's decision recorded as an
  intent and forwarded once. Left for A7: re-sending an undelivered
  decision, and closing the pending requests of an execution that ends
  lost or by a recovery end. Left open: revoking a worker does not yet
  record a cancel intent for its runs (F11), and removing a worker with an
  unended execution still answers `409` (D-060's "revisit in A8").
  e2e: `go/internal/e2e/runs_test.go`, the real control plane and worker
  (runbridge, executor, the mock ACP agent, process-group containment),
  all six cases above plus the worker restarted mid-run (its recovery
  end, D-064).
- [x] **A9. API.** `POST /api/v1/runs`, `GET /api/v1/runs`,
  `GET /api/v1/runs/{id}`, `GET /api/v1/runs/{id}/events`,
  `POST /api/v1/runs/{id}/cancel`, `POST /api/v1/approvals/{id}` (allow /
  deny). OpenAPI and the TS client regenerated. Ownership: another
  account gets 404 everywhere. Fear: ■ ⚠ ?. Verify: API tests, including
  ownership and idempotent cancel.

  **Done:** `runs.Endpoints` (`go/internal/controlplane/runs/routes.go`,
  paging in `pages.go`), registered in `api.Routes`; OpenAPI, the TS
  client's `createRun`, `listRuns`, `getRun`, `listRunEvents`,
  `cancelRun`, `decideApproval`; "Supervised runs (preview, API only)" in
  `docs/install.md`.
  - The run carries its isolation with a label (`run_user` a boundary,
    `host` "not a boundary"); the worker read model gains
    `supervised_runs` (`available`, `run_user`; null offline) for the
    New run form. Create answers `409` `worker_offline`, `not_supported`
    or `isolation_unavailable` (naming `sudo ro-worker setup-run-user`),
    `422 invalid_run`; it now also refuses a blank task, no base ref and a
    relative repository path, which the worker refused anyway.
  - Lists page with a cursor, the id of the last item, over the whole
    list, in the service; the store still returns whole lists. The
    timeline pages in stored order, not by the worker's seq alone, since
    the control plane's own events (cancel, decision, end) have none;
    each event carries its `seq` (null for those), a gap its range, and
    a kind this control plane does not know shows as `unknown`. Cancel
    and Decide write their event under the execution's row lock
    (`Tx.GetExecutionForUpdate`, taken before the run's), as the worker's
    events are, so ledger order is commit order per execution and a live
    reader misses nothing (D-066).
  - Cancel answers `202` with the run however often it is asked; the
    intent is recorded once and the cancel re-sent each time. A decision
    answers `202` with `delivered`.
  - Not done: idempotent create (the codebase has no idempotency keys);
    a list of pending approvals across runs for the B4 inbox; today's
    worker sends no approval request with an id before A7, so the
    decision route has nothing pending to act on yet.
  - Tests: `api/runs_test.go` (every route, ownership, validation,
    pagination, idempotent cancel, the worker read model, session and
    origin) and `e2e/runs_api_test.go` (a run over HTTP against the real
    control plane and worker).
- [x] **A10. Diff pull-through.** On request, the worker computes the diff
  (untracked, renames, binary, capped) and streams it in chunks over its
  existing connection, through the outbound queue, so heartbeats aren't
  starved. The control plane relays it without storing it and checks it
  against the recorded sha256. Fear: ?. Verify:
  - a test with each file kind;
  - truncation at the cap;
  - heartbeats keep flowing during a maximum-size diff;
  - a worker offline gives a clear error;
  - a changed diff is detected.

  **Done** in #158, fixed by the follow-up after #158's challenge (H1, H2,
  M1–M3 and the LOWs) and #159's (its two MEDIUMs and the LOWs):
  - **The canonical diff** (`worker/git/diff.go`): the branch against the
    base commit, read from the worker's own repository, never from a
    run's clone (S8). The two commits are resolved there (hardened
    `rev-parse`, no replace refs); the diff runs in an empty bare scratch
    repository made per diff, whose `objects/info/alternates` names the
    repository's object directory (`rev-parse --git-path objects`, so a
    worktree's common directory too). So the repository's config,
    `info/attributes`, replace refs and hooks are never read, and
    git-annex repositories diff. On top of that: an environment from an
    allowlist (PATH, HOME, TMPDIR and fixed values), no system or global
    config, the empty tree as the attribute source, `-c` settings for
    fsmonitor, hooks, pager, external diff and every `diff.*` key that
    shapes output, `LC_ALL=C`, every output option on the command line
    (`--full-index`). Files over 1 MiB show as binary
    (`core.bigFileThreshold`); the counts come from the same git run as
    the patch; on Linux each such git runs under a 1 GiB `RLIMIT_AS` set
    by `/bin/sh`'s `ulimit -v` before git starts, and at most
    `git.DiffSlots` (2) run at once in the worker, requests and
    end-of-run summaries alike. With the same git, the same two commits
    give the same bytes; a git upgrade can change them, and then a diff
    shows as changed.
  - **Only committed work comes back.** There is no end-of-run snapshot
    (#158 had one; its `git add` in the run user's clone ran the agent's
    clean filter as `ro-run` outside its stopped scope, H1). The agent's
    prompt ends with one fixed line, `executor.CommitReminder`: "When you
    finish, commit your work to the current branch; uncommitted changes
    are not kept." The worker runs no git in the clone after the agent
    starts, and the end report says nothing about uncommitted files.
  - **End report:** `EndReport.Diff` (base and head commits, files, lines,
    bytes, sha256), computed after the fetch back, sent as
    `ExecutionEnded.diff` and stored in `executions.diff_summary` (the
    column existed; no state-model change). A fetch back that failed
    records the base alone; a summary git cannot make, or that cannot get
    a diff slot within `SummaryTimeout` (2 minutes), records the head
    without a sha256: both show as `unrecorded`, never as a match. The
    fetch back's `upload-pack` runs with `pack.*` limits on its command
    line, over the clone's own config.
  - **Protocol** (additive): `DiffRequest` (control plane to worker) and
    `DiffReply`/`DiffError` (`orchestrator.worker.v1` fields 19 and 20),
    gated on a new feature `run_diffs` that rides on `managed_runs` (both
    sides list both). Parts are at most 48 KiB as whole messages; the last
    carries the whole diff's `DiffSummary` and `truncated`.
  - **Worker** (`worker/rundiff`): looks the execution up in its own
    record (unknown, not ended, no branch are typed errors), hashes all of
    git's output while keeping at most the cap (20 MiB), cuts a longer
    diff so that no hunk is broken (before the last hunk of the last file
    reached that has a whole hunk before it, else before that file), two
    diffs at once (else busy), and stops one on a `DiffRequest` with
    `cancel` set. Parts go on a new **bulk queue** that the connection's
    writer drains only when neither the control nor the data queue has a
    frame; a sender waiting for room wakes on the writer's signal
    (`connection.BulkHooks`), and stops with its connection.
  - **Control plane** (`runs.Diffs`, the gateway's `DiffsHandler`): joins
    the parts in memory (never stored, never logged), checks an untruncated
    diff's bytes against the worker's summary, compares that with the
    recorded summary (`matches`, `changed`, `unrecorded`), fails calls on
    a connection that goes (offline before any part, timeout after). A
    diff holds its worker's slot (two per worker), its account's (two per
    account) and its share of a 64 MiB byte budget until its response is
    written, under a 2-minute write deadline. Its share is its recorded
    size plus 300 KiB of slack, more as its parts need it up to the cap,
    busy when there is no room. A reader that goes away, or a timeout,
    cancels the worker's diff.
  - **API:** `GET /api/v1/runs/{id}/diff`, `text/x-diff` body served as an
    attachment under `Content-Security-Policy: sandbox`, the summary in
    `X-RO-Diff-*` headers; `409 diff_changed` unless `allow_changed=true`;
    `409 no_diff`, `worker_offline`, `not_supported`, `diff_gone`;
    `502 worker_error`; `503 busy` with `Retry-After`;
    `504 worker_timeout`; another account's run 404. OpenAPI, the TS
    client's `getRunDiff` (bytes, decoded text for react-diff-view, and
    the summary), `docs/install.md`.
  - Tests: `git/diff_test.go` and `git/hardening_test.go` (every file
    kind; counts equal to git's numstat, header-like content lines
    included; nothing configured runs; the working tree's attributes,
    `info/attributes` with `diff.evil.binary`, replace refs, a worktree's
    path, the 1 MiB threshold, the memory limit and that it is set before
    exec, the diff slots, the environment), `executor/diff_test.go` (only committed work,
    under both isolations; no git in the clone after the agent starts;
    the prompt's reminder; a failed summary and a failed fetch back claim
    nothing), `rundiff/rundiff_test.go` (truncation and the cut, errors,
    busy, a full queue, the room signal, cancel), `rundiff/heartbeat_test.go`
    (a 21 MiB diff over the real connection to a slow reader: heartbeats
    at their interval and terminal output not held up),
    `connection/diffs_test.go`, `gateway/diffs_test.go` (with and without
    each feature), `runs/diff_test.go` (relay, changed, truncated, bad
    replies and integrity, worker errors, offline before and during,
    timeout, busy, the slot held until written, the byte budget, the recorded-size reservation and its growth, one account not starving another, cancel,
    the write deadline, ownership, the HTTP route), `e2e/diff_test.go`
    (the real control plane and worker over HTTP).
  - Not done: streaming the HTTP body before the whole diff has arrived
    (it is joined first so the check is known before the status); the
    memory limit off Linux.
- [ ] **A11 (proposed 15 Oct, owner to confirm). Hand the work back as a
  pull request.** On the review page, "Open PR" asks the worker to push
  the run's branch and open a pull request against the base ref. It happens
  only on that explicit click, never by itself, and the branch is never
  merged. Credentials: the worker uses its own Git remote and the host's
  `gh`/Git credentials, never the agent's isolated config (design §8). The
  PR body links the run and carries its outcome, stop reason, termination
  and diff summary. Fear: ⚠ $. Verify:
  - push and PR creation against a throwaway repository;
  - a repeat click returns the existing PR instead of a second one;
  - a branch the agent force-moved after the diff was shown is refused
    (the head must equal the reviewed diff's head commit);
  - no remote configured gives a clear error.

## Milestone B: the first ten minutes, on localhost

- [ ] **B1. `task dev` joins a local worker automatically** and prints the
  setup token. This is a *developer* path: it needs the repo's toolchains.
  Fear: (adoption). Verify: a fresh clone through `task dev` reaches a
  joined worker without manual steps.
- [x] **B2 (UI; Claude Code under D-037). Runs list and New run form.** Contract: A9.
  Built to the Run UI design (§1–§3): `/runs`, `/runs/new`, the header's Runs link
  and the worker's Supervised runs state; `apps/web/tests/test_runs_list_ui.py`.
- [x] **B3 (UI; Claude Code under D-037). The review page:** task, outcome, stop
  reason, termination, wall clock, usage, approvals, timeline, diff
  (react-diff-view, with a React 19 smoke test first). Contract: A9, A10.
  "Five seconds to understand" is the bar.
- [ ] **B4 (UI; Claude Code under D-037). Approvals inbox** with allow and deny. Contract: A9.
  - Done (Run UI 1/4): the backend route A9 left out,
    `GET /api/v1/approvals?state=pending` (`listPendingApprovals`): the
    account's pending requests across its runs, oldest first, each with its
    run's id and task, at most 200 (`has_more`); `@ro/api-client` has
    `listPendingApprovals`. The inbox itself is still to build.
- [ ] **B5. Quickstart docs:** README opens with the pain, then the
  ten-minute path to a supervised run. Includes "What this does not protect
  you from" (failure model), the supported platforms, and enabling
  lingering.
- [ ] **B6. An install path** (one command, no toolchains) for the
  product's measure, which counts installs. Planned separately.

## Milestone C: container isolation

- [ ] **C1. Spike: Moby client on this VPS (arm64).** Mounts, limits,
  cleanup, image availability. Fear: ⚠ ■. Verify: notes with versions.
- [ ] **C2. Container runtime behind the executor's isolation boundary.**
  Per-execution `git clone --no-local --single-branch`. The container
  mounts only the clone (read-only for the `read-only` policy). Provider
  credentials as in design §8, and nothing of the worker's inside. The
  entrypoint is `tini` + `timeout -k 5s <duration + grace>`, so the
  deadline needs no worker. Recheck the OAuth refresh with copied
  credentials. Verify also: SIGKILL the worker during a container run, and
  the container stops by the configured limit. Fear: ⚠ ■. Verify: two executions cannot see each
  other's files; `docker kill` leaves nothing; the credential copy is
  deleted at the end.

## Milestone D: token budgets (only if the spike shows usage arrives)

- [ ] **D1. Token limit, best effort.** Checked on usage events and
  enforced with cancel. The UI labels it "may overshoot by one turn".
  Fear: $. Verify: the mock agent reporting usage crosses the limit, and
  the run ends `limit_reached` within one turn.

## Later, not planned here

Retries (new attempts), projects and desired state, reconcile loops, ops
runs, pause/resume/steer, River (only when dispatch must survive a restart
without the worker's dedup), OPA, gVisor or VMs, more providers.
