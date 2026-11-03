# Challenge brief: PR #155 (A8, the control plane's runs service)

For **Kimi K3 Pro**, at the owner's word (2 Nov). Your job is an
adversarial review: find what is wrong, not confirm that it is right. Do not
commit or push to the branch, and do not merge. Post your report as a comment
on PR #155 (`gh pr comment 155 --body-file <report>`). Claude Code reads it
and fixes the findings.

## Setup

- Repo: `github.com/Harshksaw/agent-control-pane`. On the VPS the clone is
  `/home/ubuntu/agentic-control-plane`.
- Branch: `runs/a8-runs-service`, head `8098a3b` or later. Check it out in a
  fresh worktree, read only:
  `git fetch origin && git worktree add ../challenge-a8 origin/runs/a8-runs-service`.
  Remove the worktree when you are done (`git worktree remove`).
- Diff: `git diff origin/main...origin/runs/a8-runs-service`. `main` is
  merged in, so the diff is A8 only (about 32 files and 4,000 lines).
- Read `AGENTS.md` first for the repo's hard rules. Then read the PR's
  description (`gh pr view 155`): it lists what changed, how it was verified
  and where the build deviates from the plan.

## What the PR is meant to do

- Plan task **A8** in `docs/superpowers/plans/2026-10-15-supervised-runs.md`,
  including its "From #154's fourth challenge (D-064)" item and its Verify
  list.
- Decisions in `docs/context/DECISIONS.md`: **D-039** (`end_recorded` only
  once the timeline is complete), **D-062** (managed runs off on workers
  unless `RO_MANAGED_RUNS=on`), **D-063** (a dispatch with no answer),
  **D-064** (which ends a restarted worker may report; identical repeated
  ends), and CB4's isolation choice (D-049).
- The contract: the comments in
  `protocol/proto/orchestrator/execution/v1/execution.proto` and
  `protocol/proto/orchestrator/worker/v1/worker.proto`; design §4 of
  `docs/superpowers/specs/2026-10-15-supervised-runs-design.md`;
  `docs/architecture/failure-model.md` F1–F6, F9, F11 and F12;
  `docs/architecture/state-model.md` for executions.
- The worker's side, already on `main` (#154): `go/internal/worker/runbridge/`.

Main new code: `go/internal/controlplane/runs/` (the service and its tests),
the gateway changes in `go/internal/controlplane/workers/gateway/`, the
domain in `go/internal/domain/execution/`, the store (memory, Postgres,
migration 00010, `storetest`), `app.NewStack` wiring, and the end-to-end
test `go/internal/e2e/runs_test.go`.

## Check hard, at least

- **D-039 and exactly-once storage:** only `last_contiguous_seq + 1` is
  stored, acks match what is stored, and `end_recorded` is never sent before
  the timeline is complete. Exception: another instance's recovery end
  (D-064). Check what happens to gaps, early seqs and store failures. Check
  the new unsolicited `HeldExecutionsReply` continue: can it race a
  reconnect, re-request events already stored, or loop?
- **D-064:** an identical repeated end is acked and changes nothing, from the
  accepting, recovering or a later instance on the same worker. A different
  end is refused. An end from another machine or a superseded session gets no
  answer. Look at `Execution.RepeatsEnd`, `CheckSender` and `Apply`, and
  whether "identical" ignores the right fields and only those.
- **Liveness:** "last heard" is in memory and renewed by heartbeats. Check
  that "unreachable" comes after 2 min, and `lost` only after the deadline
  plus 5 min grace plus 5 s, and only while unheard. Late reports replace
  `lost`. Does a heartbeat the store cannot record still close nothing? Can
  a control-plane restart (memory lost) mark a live run `lost` too early?
  Does `Gone` race `Heard`?
- **The reconnect sequence:** each held execution is answered continue,
  cancel or unknown. Dispatches still dispatched are re-sent, and so are
  pending cancels. Could the worker ever be told `unknown` for something
  the control plane still has as live, or `continue` for something ended?
  Check the order of a re-sent dispatch and its cancel.
- **Concurrency:** the service is called from gateway connection goroutines,
  heartbeats, timers and A9's future callers. Look for races, lock-order
  deadlocks, sends on a closed or superseded connection, and timers after
  shutdown. Run `go test -race -count=20 ./internal/controlplane/runs/`.
- **Isolation (CB4):** it is chosen once from the live connection, stored,
  never updated, and sent unchanged on re-dispatch. Is a real agent ever
  given host isolation? Is a worker without `isolation_run_user` ever sent a
  run-user dispatch?
- **Hard rules:** only the control plane touches Postgres; migration 00010
  matches `state-model.md`; the protobuf change is comment only and passes
  `buf breaking`; generated code doesn't drift; nothing parses agent
  output; agent-neutral names. Is `logging.Redact` applied to everything
  stored as text?
- **Domain changes:** is `cancelled`/`worker_shutdown` now being legal safe?
  Is `Running` being reportable again while running safe?
- **Tests:** do they exercise what they claim? Mutate key lines in
  `go/internal/controlplane/runs/` (the D-039 check, the D-064 repeat,
  heartbeat renewal, the lost timer, the replay request) and see whether a
  test fails. Look for flaky timing in `e2e/runs_test.go`.

Run:

```text
cd go && go test -race -count=1 ./...
~/go/bin/golangci-lint run ./...
```

`daemon.TestRunRefusesAnUnknownAdapter` has been fixed on `main` (#153). If
it still fails, report that. For the Postgres contract suite, set
`RO_TEST_DATABASE_URL` to a throwaway `postgres:17-alpine` container and
remove the container afterwards. Never point it at production (`ro_prod`).

## Report

Give a verdict, PASS or FAIL. FAIL means any HIGH or MEDIUM finding. Then
list the findings ranked HIGH, MEDIUM, LOW, NIT. Give each one a
`file:line`, a concrete failure scenario and a fix direction. Keep it brief,
with no praise. Post it as a comment on PR #155.

## Added 3 Nov: what #155's description leaves out

#155 merged (06:31Z, `4c66383`) before this challenge ran, so findings
become follow-up PRs. The builder reported three gaps the PR body does not
state:

- **No end-to-end run uses the run user.** The e2e tests cover host
  isolation with the mock agent and process-group containment only; a real
  `ro-run` run is untested at this level.
- **The e2e "worker restarted mid-run" case is the relayed end** (D-064
  case b: the old process shut down while partitioned and recorded its
  end). With host isolation a recovery end after a hard crash is silent
  (CB5), so the new-boot verified end (case a) is covered only by the runs
  unit tests and #154's tests.
- **`lost` is timed from the control plane's acceptance, not the worker's
  start.** The 5-minute grace covers the gap (a slow clone, say); the
  guarantee depends on it.

Also known and in the plan's A8 note: approval re-send and closing
pending approvals (A7); F11 (revoking a worker records no cancel intents);
D-060's "revisit in A8" (removing a worker with an unended run still
answers `409`). Refusing identical repeated ends is caught only by the
domain and store-contract tests, not the runs unit tests.
