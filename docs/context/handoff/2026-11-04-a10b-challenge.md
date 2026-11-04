# Challenge brief: PR #161 (A10 follow-up: the diff budget's share, the minimum read rate, omitted files)

For the challenger of record, at the owner's standing arrangement (3 Nov).
Your job is an adversarial review: find what is wrong, not confirm that it
is right. Do not commit or push to the branch, and do not merge. Post your
report as a comment on PR #161
(`gh pr comment 161 --body-file <report>`). Claude Code reads it and fixes
the findings.

## Setup

- Repo: `github.com/Harshksaw/agent-control-pane`. On the VPS the clone is
  `/home/ubuntu/agentic-control-plane`.
- Branch: `runs/a10-diff-fairness`, head `f437b62` or later. Check it out in
  a fresh worktree, read only:
  `git fetch origin && git worktree add ../challenge-a10b origin/runs/a10-diff-fairness`.
  Remove the worktree when you are done (`git worktree remove`).
- Diff: `git diff origin/main...origin/runs/a10-diff-fairness` (about 20
  files). Read `AGENTS.md` first for the repo's hard rules, then the PR's
  description (`gh pr view 161`).

## What the PR is meant to do

It fixes the two MEDIUMs the third challenge of #159 left open (recorded in
`docs/context/STATUS.md` and the log of 3 Nov):

1. **Budget fairness.** One account can neither starve another account's
   diffs nor hold the budget while its stream has stalled:
   - `DiffConfig.AccountShare` (default Budget/3; the budget's default is
     96 MiB): an account's calls hold at most their share, unless no other
     account holds any of the budget (a lone account may use it all).
     Admission and reservation growth both check it
     (`canHoldLocked`, `growLocked` in `go/internal/controlplane/runs/diff.go`).
   - `DiffConfig.IdleRead` (default 15 s), the minimum read rate: once
     parts flow, a stream with no part for this long is finished with
     `ErrDiffTimeout`, its slot and bytes freed, the worker told to stop.
     Before the first part, the whole timeout still bounds the wait.
2. **Omitted files.** An added or deleted file whose blob is over
   `git.OmitThreshold` (64 MiB) is listed — path, blob size, direction, at
   most 16 entries (`OmittedFiles`) — by `git.Diff` in
   `go/internal/worker/git/diff.go`: the patch streams as before (its bytes
   and sha256 must not change), and `git cat-file --batch-check` in the
   scratch repository gives the sizes. The list rides the end report and
   the `DiffReply` summary through the additive protocol field
   `DiffSummary.omitted = 9` (`OmittedFile`), the domain
   (`execution.DiffSummary.Omitted`), the `diff_summary` jsonb column (no
   migration), `GET /api/v1/runs/{id}` (`Execution.diff.omitted`), and the
   OpenAPI `DiffSummary.omitted` / `OmittedFile`. The relay's handed-back
   summary (`runs.Diff.Summary`) carries it too.

## Where to look hardest

- The header parsing that collects omitted candidates from the patch
  (`patchCounter`, `splitHeader`, `nextHeaderSide`, `indexBlobs`): content
  lines that look like headers, quoted paths, renamed files, a path that
  contains " b/", a truncated line (`counterPrefix`). What a crafted
  repository could make the list say.
- The batch check (`omittedSizes`): what happens for a blob that is
  missing, packed, deltified, or whose size cannot be parsed; whether it
  can run outside the diff slot or with a non-hardened environment; the
  memory a 64 MiB+ blob's size can cost.
- The sha256-stability claim: that no code path changes the patch's bytes
  for any repository, so recorded summaries still match.
- The share's admission and growth (`canHoldLocked` at the call in
  `Diff`, and in `growLocked`): can one account still starve another
  through growth, or through the lone-account escape (an account that
  grows beyond its share just before another account asks)? Can a call's
  bytes and `accountBytes`/`used` drift apart (double counting, a missed
  give-back on any error path)?
- The stall deadline (`Diff`'s wait loop, `firstPart`, `lastPart`): a
  stream that delivers one byte-part every `IdleRead - ε` forever; the
  parts==0 phase; the re-arm accounting (`seen` vs `lastPart`); a call
  whose worker sends parts after the control plane gave up.
- The resource story overall: is control-plane memory still bounded? What
  is the worst case with `AccountShare`, `Budget`, `MaxInFlight`,
  `MaxPerAccount` at their defaults, and with a caller who sets them
  badly?

## Checks to run

`task test:go` (with `RO_TEST_DATABASE_URL` for the store contracts),
`task lint:go`, `task lint:names`, `task proto:lint`, `task
proto:breaking`, `task generate` then `git diff --exit-code`, `task
test:python`, `task test:web`. On the VPS the toolchain is
`/opt/ro-ci/toolchain/bin` (put it on your PATH) and a test Postgres is on
`127.0.0.1:5434` (`ro` / `ro_dev_password`, database
`remote_orchestrator_test`).

## Report

One line per finding: severity (HIGH/MEDIUM/LOW/NIT), the file and line,
what is wrong, and what would do instead. Say PASS only if you would stake
the budget's fairness and the diff's integrity on it.
