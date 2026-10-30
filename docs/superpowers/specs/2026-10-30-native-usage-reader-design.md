# Native usage reader in ro-worker — Design

Date: 2026-10-30. Decision: D-058 (amends D-053). Status: **approved 30 Oct**;
the owner answered the three questions in §7. N0 (real formats) is next; no
production code before it. Builds on
`2026-10-28-worker-usage-design.md` (D-053, CodeBurn).

## 1. Why

CodeBurn is a separate npm tool. Installing it needs Node, a yes at the
installer prompt and a pinned version (0.9.x). Updating the worker does not
install it, so a worker can sit on `not_installed` for good. A reader inside
`ro-worker` ships in the signed binary, arrives with auto-update (D-033), and
needs no consent step because it installs nothing.

D-053 chose CodeBurn because it "already reads every agent's own files". This
design moves that reading into `ro-worker` for today's figures, and keeps
CodeBurn, when installed, as the source of plan windows (§2, §7).

## 2. What it does (v1)

It reads the files the agents already write and reports **today's** numbers
per agent: tokens (input, output, cache read, cache write), calls, sessions,
cache hit rate and API-equivalent cost. It sends the same `UsageReport` as
today, with `reader = "native"` and `reader_version` = the `ro-worker`
version. Per worker and agent, latest only, no history, no table (D-053
unchanged).

**Plan-window percentages are not read natively in v1.** They need
Anthropic's undocumented OAuth usage endpoint or the provider's login, that
is, reading credentials, which clashes with the credential boundary
(`2026-10-25-credential-boundary-design.md`). In `auto` mode (§4) CodeBurn
supplies them when it is on PATH; without it, `quota_unavailable = true`
(owner, §7.2).

## 3. Sources (each verified against a real worker in N0 before coding)

| Agent | Where | How |
|---|---|---|
| claude-code | `~/.claude/projects/**/*.jsonl` (also `~/.config/claude/projects`, and `CLAUDE_CONFIG_DIR`) | JSONL; assistant entries carry the model, token counts and a timestamp |
| codex | `~/.codex/sessions/**` rollouts (`CODEX_HOME`) | JSONL rollouts with token-count events |
| opencode | OpenCode's own CLI: `opencode stats --days 0 --json --cost` | JSON on stdout, run like CodeBurn (owner, §7.1). OpenCode 2.0.32 keeps its data in SQLite (`opencode.db`, WAL); the worker never opens it |

These formats are undocumented and can change. N0 collects real samples and
writes down the real field names first.

## 4. Design

- **Package:** `go/internal/worker/usage/native`. Today `usage.Reader` is a
  concrete type that runs CodeBurn; v1 adds a small source interface behind
  it (CodeBurn and native), so `Collect` keeps its contract: one report at a
  time, nil while a read is still running.
- **`RO_USAGE_READER=native|codeburn|auto`**, default `auto`: native for
  today's figures; CodeBurn, when on PATH, only for plan windows.
  `RO_USAGE=off` still stops everything, and `RO_USAGE_QUOTA=off` still
  stops plan windows.
- **Only today's files:** scan files whose mtime is on or after the worker's
  local midnight, so a busy machine stays cheap.
- **Incremental:** keep per-file `{size, offset, partial totals}` in memory.
  A new read continues at the offset; a file that shrank or was replaced is
  read again from the start. A restart re-reads today's files only, so
  nothing is persisted.
- **Dedupe:** streamed and resumed sessions can repeat a message. Community
  tools dedupe by message id plus request id. N0 confirms this on real files,
  and N4 compares totals with CodeBurn's on the same files.
- **OpenCode:** `opencode stats` runs with the same timeout, process-group
  kill and output cap as CodeBurn (`exec.go`). N0 checks its JSON shape,
  how long it takes, and whether it starts OpenCode's background server or
  needs `--standalone`. If it is not usable, OpenCode stays on CodeBurn in v1.
- **Cost:** an embedded price table by model, in the binary. An unknown
  model's tokens still count, but its cost is left out and the agent's
  figures say so (`cost_incomplete`, §5). Prices are never guessed. A price
  change ships as a release. Model names are used on the worker only; they
  never leave it (D-053).
- **Privacy, enforced by types:** each line is decoded into a struct that
  holds only the usage fields, so message text, paths and project or session
  names are never kept. Lines are capped (8 MiB), and so are the file count
  and the bytes read per collection. The control plane sees numbers only.
- **No credentials:** the reader never opens auth files, tokens, or config
  that holds secrets.
- **No terminal output is parsed** (hard rule): the reader reads the agents'
  own files and OpenCode's JSON, never the terminal stream.

## 5. Protocol (additive only)

No new messages. `UsageReport.reader` gains the value `native`. One field:
`UsageReport.Today.cost_incomplete` (`bool`, field 9). It is phrased as
*incomplete* so that its default, false, keeps every CodeBurn report and every
older worker reading as complete. `buf breaking` must stay green. The control
plane passes it through, and the dashboard shows "cost incomplete" when it is
set.

## 6. Tasks

| # | Task |
|---|---|
| N0 | Collect real samples on a worker for all three agents; write down the real field names; scrubbed fixtures; compare with CodeBurn. Research only, no production code |
| N1 | Claude Code parser, fixtures, fuzz test (bad lines, huge lines, a partial last line) |
| N2 | Codex parser and fixtures |
| N3 | OpenCode through `opencode stats --json` |
| N4 | Incremental scan, today filter, dedupe, bounds; race-clean |
| N5 | Price table and `cost_incomplete`; the source interface and `RO_USAGE_READER`; plan windows from CodeBurn in `auto` |
| N6 | e2e with fixture homes; the installer stops presenting CodeBurn as needed (still optional, for plan windows); docs |

## 7. Decisions (answered by the owner, 30 Oct)

1. **OpenCode:** through `opencode stats --days 0 --json --cost`, not a
   SQLite driver. Rules out adding a SQLite dependency to `ro-worker` and
   depending on OpenCode's database layout.
2. **Plan windows:** from CodeBurn when it is installed (`auto`), otherwise
   unavailable. No credentials are read for them.
3. **Price table:** updated by hand at each release. A test fails when a
   model in the fixtures has no price.

## 8. Risks

- **Log formats change without notice.** Decode tolerantly, report `failed`
  with a short reason, and keep fixtures per known version.
- **Wrong dedupe inflates cost.** Compare with CodeBurn's numbers on the same
  files in N0 and N4.
- **Prices drift.** `cost_incomplete` and the release cadence.
- **`opencode stats` may be slow or start a server.** It runs bounded like
  CodeBurn, and N0 measures it before N3.
