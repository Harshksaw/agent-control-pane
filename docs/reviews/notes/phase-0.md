# Phase 0 notes — rules and orientation

Date: 2026-10-17. Reviewer: DeepSeek V4.1. Read-only per the playbook.

## What the product is

Remote Orchestrator ("ro") is a self-hosted control plane that lets a person
drive coding agents (Claude Code, Codex, or a shell) on their own machines
from a browser. A **worker** runs on the machine that has the agent and the
code; it `forkpty`s and runs `tmux new-session … <agent>` (D-001), and streams
the terminal bytes to the browser through the control plane's gateway. The
control plane owns Postgres and is the only component that talks to it; it
holds accounts, workers, terminal sessions and an event ledger. Nothing parses
terminal output (D-002) and input bytes are never persisted (only a count).
Phase 1 (terminal + auth) is merged; deploy on `cockpit.harshsaw.ca` is live;
supervised runs are designed but not on `main`.

## Hard rules, in my own words

1. Only the control plane touches Postgres (enforced by Go `depguard` +
   Python import bans). A worker or CLI must never import `pgx` or the store.
2. Protobuf changes are additive only — never renumber or reuse a field.
   CI runs `buf breaking` against `main`.
3. Generated code must not drift: `task generate`, then `git diff --exit-code`.
4. Go tests run under the race detector; new code must be race-clean.
5. No table for an entity until `docs/architecture/state-model.md` approves it.
6. Nothing parses agent terminal output; bytes travel end to end unchanged.
7. Terminal input bytes are never persisted — only the byte count.
8. Agent-neutral names: `TerminalSession` / `tsess_`, agent recorded in
   `agent_type`; no agent name in the data model.

## Doc-vs-doc contradictions found

- **STATUS.md vs the branches.** `STATUS.md:17-47` lists PRs #40–#47 as open
  and describes `.worktrees/` that the 16 Oct late-evening log says were
  removed; the log's "Left" section itself says "update `STATUS.md` (still
  lists #40–#46 as open …)". The playbook (Appendix A) already flags this.
- **STATUS.md vs the actual A2–A5 site.** `STATUS.md:64` says "fix their
  findings in stack order: #43 → #45, #44 → #46 → #47", but the log records
  that #43–#46 merged into the *design* branch after it merged to `main`, so
  A2–A5 are **not** on `main` (Phase 4 confirms). STATUS is stale on the
  single most important fact about the runs stack.
- **STATUS.md vs `ci/harden-workflow`.** `STATUS.md:46` says the branch adds
  "the `lint:names` and tmux CI steps"; the branch adds neither (Phase 6,
  F-6-08). The playbook repeats the same wrong claim.
- **Playbook vs itself.** Appendix A says production is "33 commits behind
  `main`"; it is 34 (Phase 5, F-5-01). Minor.
- **D-015 A1 vs the code.** D-015 says later accounts come from
  `control-plane account create`; that command does not exist (Phase 3,
  F-3.2-01). This is a decision contradicted by the code, not a doc-vs-doc
  clash, but it belongs here.
- **State model "proposed" vs the runs branch.** `state-model.md:92-97` says
  the supervised-runs tables must not exist until approved; `runs/land-a2-a5`
  adds them anyway (Phase 4, P4-01). A hard-rule break, off `main`.
