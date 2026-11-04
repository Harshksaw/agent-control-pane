# Challenge brief: PR #164 (the idle window, the reservation, the omitted list)

For the challenger of record, at the owner's standing arrangement (3 Nov).
Your job is an adversarial review: find what is wrong, not confirm that it
is right. Do not commit or push to the branch, and do not merge. Post your
report as a comment on PR #164
(`gh pr comment 164 --body-file <report>`). Claude Code reads it and fixes
the findings.

## Setup

- Repo: `github.com/Harshksaw/agent-control-pane`. On the VPS the clone is
  `/home/ubuntu/agentic-control-plane`.
- Branch: `runs/a10-audit-fixes`. Check it out read-only in a fresh worktree
  under `/tmp/opencode/challenge-164`:
  `git fetch origin && git worktree add --detach /tmp/opencode/challenge-164 origin/runs/a10-audit-fixes`.
  Remove the worktree when you are done (`git worktree remove`).
- Read `AGENTS.md` first for the repo's hard rules, then `gh pr view 164`.

## Background

#161 merged without a challenge: its challenger hit a usage limit. So **this
review covers #161's merged code as well as #164's changes.** Its design is
D-068.1 and D-068.2 in `docs/context/DECISIONS.md`; the earlier brief,
`docs/context/handoff/2026-11-04-a10b-challenge.md`, describes what #161 meant
to do, but its "where to look" section names code #164 removes.

## Where to look hardest

- **The omitted list** (`omittedFiles`, `nulField`, `omittedNeedOf`,
  `omittedSizes` in `go/internal/worker/git/diff.go`): does `omittedArgs`
  agree with `diffArgs` on which files are added or deleted, for every
  repository? Submodules, type changes, modes, a rename below and above 50%,
  more than `-l1000` candidates. Is the second git hardened exactly like the
  first? Can it outlive the slot, leak a process or hang on a full pipe? What
  does a crafted repository make it cost: time, memory, processes?
- **The patch's bytes:** that nothing here changes them, so recorded sha256s
  keep meaning what they meant.
- **The stall deadline** (`Diff`'s wait loop): `Reset` after the timer fired,
  the time between reading `lastPart` and finishing, a part arriving as the
  window closes, a stream of one tiny part every `IdleRead - ε` forever. Is
  the whole `Timeout` still the outer bound in every path?
- **The reservation** (`growLocked`, `FromWorker`): is `cap(c.data) <=
  c.reserved` true on every path, including at the cap and when growth takes
  the exact need? Can `used`, `accountBytes` and `reserved` drift apart? Is
  the "one copy on top of the budget" claim right? Many small reallocations
  near the budget's edge: what do they cost?
- **The share** (`canHoldLocked`): is a second account's share truly always
  available, through growth as well as admission? A share configured above
  half the budget, or smaller than one diff's reservation? What is the worst
  case at the defaults, and with a caller who sets them badly?
- **The last part** (`Parts`): the frame limit on every path, the empty last
  part as the control plane's `FromWorker` and `check` see it, and the
  `c.size` check in `FromWorker` when the summary is large.
- **The end report** (`runbridge/convert.go`): a full list of long paths in
  `ExecutionEnded`, against `maxFrame`, with everything else that message
  can carry.
- **Everything else #161 added** that no one has challenged: the jsonb column
  round trip, `Execution.diff.omitted`, the OpenAPI, and `Equal` in
  `domain/execution/execution.go`.

## Checks to run

`task test:go` (with `RO_TEST_DATABASE_URL` for the store contracts),
`task lint:go`, `task lint:names`, `task proto:lint`, `task proto:breaking`,
`task generate` then `git diff --exit-code`, `task test:python`,
`task test:web`. On the VPS the toolchain is `/opt/ro-ci/toolchain/bin` (put
it on your PATH) and a test Postgres is on `127.0.0.1:5434` (`ro` /
`ro_dev_password`, database `remote_orchestrator_test`).

## Report

One line per finding: severity (HIGH/MEDIUM/LOW/NIT), the file and line, what
is wrong, and what you would do instead. Say PASS only if you would stake the
budget's fairness and the diff's integrity on it.
