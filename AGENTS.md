# Agent guide

This file is for any coding agent working in this repository: Claude Code,
Codex, or another. Read it first. `CLAUDE.md` imports it, so all agents read
the same instructions.

## Read before you start

1. `docs/context/STATUS.md`: where the work is now, open PRs, and the next step.
2. `docs/context/DECISIONS.md`: decisions already made. Don't reopen one
   without a new reason.
3. The newest file in `docs/context/log/`: what the last session did.

Then read the documents for the area you're touching:

| Area | Document |
|---|---|
| Product rules, what counts as a feature | `docs/product.md` |
| Entities and what is persisted | `docs/architecture/state-model.md` |
| Phase 1 terminal design | `docs/superpowers/specs/2026-09-30-remote-claude-session-design.md` |
| Phase 1 task plan (checkboxes) | `docs/superpowers/plans/2026-09-30-remote-claude-session.md` |
| VS Code extension (`apps/vscode`) | `docs/superpowers/specs/2026-11-24-vscode-extension-design.md` |
| The whole journey, with diagrams | `docs/roadmap.md` (update its status colours when a PR merges) |

## Who does what

Decided by the owner (D-017, amended by D-081 on 10 Nov). **Claude Code:**
design, specs and plans, core logic and backend (control plane, worker,
gateway, CLI, protocol, data, auth, the API contract: OpenAPI,
`@ro/api-client`), and, until the owner hands it back, UI in `apps/web` and
`packages/ui` too. **Gemini or Codex:** UI work only when the owner assigns
it; then build against the contract, and write a needed backend change up
as a task in the plan or `STATUS.md` instead of doing it.

## Keep the shared context current

Context lives in the repo, not in any one agent's chat history. Whenever you
plan, decide, or finish a step:

- **Decision made:** add an entry to `docs/context/DECISIONS.md` (date, the
  decision, why, and what it rules out).
- **Step finished, or the next step changed:** update `docs/context/STATUS.md`.
- **End of a working session:** add `docs/context/log/YYYY-MM-DD.md`, or append
  to today's file. Say what was done, which PRs or branches it touched, and
  what is left.
- **Plan task done:** tick its checkbox in the plan file.

Plan checkboxes go in the PR with the work they describe. `STATUS.md`,
`docs/roadmap.md` and the log go straight to `main` when a PR opens or merges,
because parallel PRs editing them conflict (D-012).

## Hard rules

- The control plane is the only component that talks to Postgres. Linters
  enforce this (`go/.golangci.yml`, `python/pyproject.toml`); don't weaken them.
- Protobuf changes are additive only. Never renumber or reuse a field number.
  CI runs `buf breaking` against `main`.
- Generated code must not drift. Run `task generate`, then `git diff --exit-code`.
- Go tests run under the race detector, and new code must be race-clean.
- No table is added for an entity until `docs/architecture/state-model.md`
  approves it.
- Nothing parses agent terminal output. Bytes travel end to end unchanged.
- Terminal input bytes are never persisted; record only the byte count.
- Use agent-neutral names. Entities are `TerminalSession` / `tsess_`, and the
  agent is recorded in `agent_type`. Don't put an agent's name into the data
  model.

## Commands

Defined in `Taskfile.yml`:

```text
task setup        install toolchains and dependencies
task infra:up     start Postgres (compose.yaml)
task dev          run control plane, worker, context engine and web
task test         all tests (test:go, test:web, test:python, test:infra)
task test:web:ui  the dashboard's browser tests (Playwright; CI runs them in TypeScript)
task lint         all linters
task generate     protobuf + API codegen
task db:migrate   apply migrations
```

Go only: `cd go && go test -race ./...`

## CI

CI runs on the VPS, not on GitHub Actions (D-036; `infra/ci/README.md`).
`ro-ci` checks every commit on `main` and the head of every open pull
request into `main`, and posts five statuses (Go, TypeScript, Python,
Protocol, Generated code), which branch protection requires. The checks
are the Task targets above, run by `infra/ci/ro-ci-check`. A red check's
first failing line is its status description; the full log is
`sudo -u ro-ci /opt/ro-ci/bin/ro-ci logs <sha> [check]` on the VPS. Don't
add GitHub workflows. A release is a pushed tag `vX.Y.Z` on `main`; the
VPS builds, signs, publishes and deploys it.

## Git

- Branch off `main`. Don't commit to `main` directly.
- Use one PR per concern. A PR description says why, what changed, and how
  it was verified.
- Don't delete branches or rewrite history without the owner's go-ahead.
