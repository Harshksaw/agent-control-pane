# Native usage reader in ro-worker — Design

Date: 2026-10-30. Decision: D-058 (amends D-053). Status: **approved 30 Oct**;
the owner answered the three questions in §7, and two more after N0. N0 (real
formats, `docs/research/2026-10-30-native-usage-reader-formats.md`, #125) is
done; N1 is next. Builds on
`2026-10-28-worker-usage-design.md` (D-053, CodeBurn).

## 1. Why

CodeBurn is a separate npm tool. Installing it needs Node, a yes at the
installer prompt and a pinned version (0.9.x). Updating the worker does not
install it, so a worker can sit on `not_installed` for good. A reader inside
`ro-worker` ships in the signed binary, arrives with auto-update (D-033), and
needs no consent step because it installs nothing.

D-053 chose CodeBurn because it "already reads every agent's own files". This
design moves that reading into `ro-worker` for today's figures and for
Codex's plan windows, and keeps CodeBurn, when installed, as the source of
Claude Code's and OpenCode's plan windows (§2, §7).

## 2. What it does (v1)

It reads the files the agents already write and reports **today's** numbers
per agent: tokens (input, output, cache read, cache write), calls, sessions,
cache hit rate and API-equivalent cost. It sends the same `UsageReport` as
today, with `reader = "native"` and `reader_version` = the `ro-worker`
version. Per worker and agent, latest only, no history, no table (D-053
unchanged).

**Plan windows, per agent** (owner, §7.2, §7.4 and §7.6). No credentials are read
for any of them:

- **Codex: from CodeBurn when it is on PATH, otherwise native, with the time
  they are as of.** Every token event in a Codex rollout carries
  `rate_limits` (N0): `primary` and `secondary`, each with `used_percent`,
  `window_minutes` and `resets_at`, plus `plan_type`. But plan limits belong
  to the account, and a rollout knows them only as of Codex's last call on
  this machine: in N2 the newest rollout said Weekly 1 % while CodeBurn,
  which reads them live, said 2 % and a fresh 5-hour window at 8 %. So
  CodeBurn's are used when it is installed. Without it, the reader reports
  the latest event's as two `QuotaWindow`s and the plan, with
  `quota_as_of_unix_ms` (§5) set to that event's time. It takes the newest
  rollout even when Codex was not used today, since a weekly window outlasts
  the day, and drops any window whose `resets_at` has passed.
- **Claude Code: from CodeBurn** in `auto` mode, when it is on PATH. Claude
  Code's files carry a reset time only when a limit is hit (`quotaLimits`),
  not a used percentage, and reading the percentage natively would need
  Anthropic's undocumented OAuth usage endpoint, that is, credentials, which
  clashes with the credential boundary
  (`2026-10-25-credential-boundary-design.md`).
- **OpenCode: from CodeBurn** when it is on PATH, as today.
- Without a source, `quota_unavailable = true`.

## 3. Sources (each verified against a real worker in N0 before coding)

| Agent | Where | How |
|---|---|---|
| claude-code | `~/.claude/projects/**/*.jsonl` (also `~/.config/claude/projects`, and `CLAUDE_CONFIG_DIR`) | JSONL; assistant entries carry the model, token counts and a timestamp |
| codex | `~/.codex/sessions/**` rollouts (`CODEX_HOME`) | JSONL rollouts: token events and `rate_limits` (plan windows) |
| opencode | OpenCode's own CLI: `opencode stats --days 0 --json --cost --standalone` | JSON on stdout, run like CodeBurn (owner, §7.1). OpenCode 2.0.32 keeps its data in SQLite (`opencode.db`, WAL); the worker never opens it |

These formats are undocumented and can change. N0 recorded the real field
names, and the rules that make the totals match CodeBurn's:

- **Claude Code:** one line per content block, each with the same
  `message.id`, `requestId` and identical `usage`: keep one per pair. Matched
  CodeBurn exactly.
- **Codex:** each call is recorded twice (`event_msg` / `token_count` and
  `token_usage_record`): read one, preferring `token_usage_record`, which has
  `response_id`, and skip a repeated running total. `input_tokens` includes
  cached tokens, so subtract `cached_input_tokens`. Output already includes
  reasoning. Sessions are top-level threads; subagents' tokens count.
- **OpenCode:** add `tokens.reasoning` to `tokens.output`. Run it with
  `--standalone`, so no background service is left running.
- **All:** the day comes from each entry's timestamp in the worker's local
  time zone. File times are only a pre-filter.

## 4. Design

- **Package:** `go/internal/worker/usage/native`. Today `usage.Reader` is a
  concrete type that runs CodeBurn; v1 adds a small source interface behind
  it (CodeBurn and native), so `Collect` keeps its contract: one report at a
  time, nil while a read is still running.
- **`RO_USAGE_READER=native|codeburn|auto`**, default `auto`: native for
  today's figures and Codex's plan windows; CodeBurn, when on PATH, only for
  Claude Code's and OpenCode's plan windows.
  `RO_USAGE=off` still stops everything, and `RO_USAGE_QUOTA=off` still
  stops plan windows.
- **Only today's files:** scan files whose mtime is on or after the worker's
  local midnight, so a busy machine stays cheap.
- **Incremental:** keep per-file `{size, offset, partial totals}` in memory.
  A new read continues at the offset; a file that shrank or was replaced is
  read again from the start. A restart re-reads today's files only, so
  nothing is persisted.
- **Dedupe:** as N0 found (§3). N4 compares totals with CodeBurn's on the
  same files again.
- **OpenCode:** `opencode stats --standalone` runs with the same timeout,
  process-group kill and output cap as CodeBurn (`exec.go`). N0 measured it:
  0.7 s, no process left behind.
- **Cost:** for Claude Code and Codex, an embedded price table by model, in
  the binary. An unknown model's tokens still count, but its cost is left out
  and the agent's figures say so (`cost_incomplete`, §5). Prices are never
  guessed. A price change ships as a release. Model names are used on the
  worker only; they never leave it (D-053).
- **OpenCode's cost is OpenCode's own** `cost` (owner, §7.5). OpenCode
  knows its providers' prices, free models included. In N0 it reported 0
  for a free model that CodeBurn priced at $0.034.
- **Privacy, enforced by types:** each line is decoded into a struct that
  holds only the usage fields, so message text, paths and project or session
  names are never kept. Lines are capped (8 MiB), and so are the file count
  and the bytes read per collection. The control plane sees numbers only.
- **No credentials:** the reader never opens auth files, tokens, or config
  that holds secrets.
- **No terminal output is parsed** (hard rule): the reader reads the agents'
  own files and OpenCode's JSON, never the terminal stream.

## 5. Protocol (additive only)

No new messages. `UsageReport.reader` gains the value `native`. Two fields:

- `UsageReport.Today.cost_incomplete` (`bool`, field 9). It is phrased as
  *incomplete* so that its default, false, keeps every CodeBurn report and
  every older worker reading as complete. The dashboard shows "cost
  incomplete" when it is set.
- `UsageReport.AgentUsage.quota_as_of_unix_ms` (`int64`, field 6): when the
  plan windows were last reported by their source, for windows read from an
  agent's file (Codex without CodeBurn). 0 means read live, so every
  CodeBurn report and every older worker means "now". The dashboard shows
  "as of" with the time when it is set.

`buf breaking` must stay green. The control plane passes both through.

## 6. Tasks

| # | Task |
|---|---|
| N0 | Collect real samples on a worker for all three agents; write down the real field names; scrubbed fixtures; compare with CodeBurn. Research only, no production code |
| N1 | Claude Code parser, fixtures, fuzz test (bad lines, huge lines, a partial last line) |
| N2 | Codex parser and fixtures, and its plan windows from `rate_limits` |
| N3 | OpenCode through `opencode stats --standalone --json`, with its own cost |
| N4 | Incremental scan, today filter, dedupe, bounds; race-clean |
| N5 | Price table (Claude Code, Codex) and `cost_incomplete`; the source interface and `RO_USAGE_READER`; plan windows from CodeBurn in `auto`, Codex's native ones with `quota_as_of_unix_ms` when CodeBurn is absent |
| N6 | e2e with fixture homes; the installer stops presenting CodeBurn as needed (still optional, for plan windows); docs |
| N7 | UI, in `apps/web` (built by Claude Code, D-037): the caption says the worker read the figures when `reader` is `native` (it says "by CodeBurn" today); "cost incomplete" when `today.cost_incomplete`; "as of" with the time when `quota_as_of` is set; the "Usage needs CodeBurn" notice stays, for `RO_USAGE_READER=codeburn` only. As built: an incomplete cost reads `$1.00+` on cards and the fleet header (the reason on hover) and in words on the worker page; Codex's file-read windows say "limits as of 2h ago"; a native report's missing Claude Code windows say CodeBurn gives them, with its command; the CodeBurn notice also says an older worker only needs updating |

## 7. Decisions (answered by the owner, 30 Oct; 4 and 5 after N0, 6 after N2)

1. **OpenCode:** through `opencode stats --days 0 --json --cost`, not a
   SQLite driver. Rules out adding a SQLite dependency to `ro-worker` and
   depending on OpenCode's database layout.
2. **Plan windows:** from CodeBurn when it is installed (`auto`), otherwise
   unavailable. No credentials are read for them. Narrowed by 4: Codex's
   are native.
3. **Price table:** updated by hand at each release. A test fails when a
   model in the fixtures has no price. It covers Claude Code and Codex.
4. **Codex plan windows are read natively** from its rollouts' `rate_limits`.
   Claude Code's and OpenCode's still come from CodeBurn when it is
   installed.
5. **OpenCode's cost is OpenCode's own** `cost`, not the price table.
6. **Codex's plan windows prefer CodeBurn** when it is installed, since they
   are the account's and CodeBurn reads them live. Without it they come
   from the newest rollout, with the time they are as of
   (`quota_as_of_unix_ms`), so the panel can say how old they are. Narrows 4.

## 8. Risks

- **Log formats change without notice.** Decode tolerantly, report `failed`
  with a short reason, and keep fixtures per known version.
- **Wrong dedupe inflates cost.** Compare with CodeBurn's numbers on the same
  files in N0 and N4.
- **Prices drift.** `cost_incomplete` and the release cadence.
- **`opencode stats` changes its JSON.** It runs bounded like CodeBurn. An
  output it cannot read leaves OpenCode's figures out of the report (and the
  log says why); the other agents still count.
- **Codex's `rate_limits` is undocumented too.** A missing or odd block
  leaves Codex's plan windows unavailable; today's figures still count.
