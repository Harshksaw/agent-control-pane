# Native usage reader: real formats (N0)

Date: 2026-10-30. Task N0 of
`docs/superpowers/specs/2026-10-30-native-usage-reader-design.md` (D-058).
Research only: no production code. Collected on the dev VPS, which runs all
three agents. Versions: Claude Code 2.1.314, codex-cli 0.165.0, OpenCode
2.0.32, CodeBurn 0.9.27 (the reference). Fixtures are in
`go/internal/worker/usage/native/testdata/`; how they were made is in its
`README.md`.

Only key names, types and numbers were read out of the agents' files while
doing this. No message text was printed or kept.

## Summary

| | Claude Code | Codex | OpenCode |
|---|---|---|---|
| Matches CodeBurn | **Exactly**, all four token counts, calls and sessions | Calls, output, cache read; input after subtracting cached | Calls, sessions, input, cache read; output after adding reasoning |
| Dedupe | Required: 1–4 lines per call | One of two parallel records; skip repeated running totals | None (OpenCode aggregates) |
| Plan windows without credentials | No (only on a rate-limit error) | **Yes**, in every token event | No |

## 1. Claude Code

`~/.claude/projects/<project>/<session>.jsonl`, one JSON object per line.
Today's six files held 10,309 lines of about 20 entry types (`assistant`,
`user`, `attachment`, `api-request`, `mode`, `ai-title`, …). Only `assistant`
entries carry usage.

**Fields** on an `assistant` entry:

| Need | Field |
|---|---|
| Model | `message.model` (also `requestedModel`; `<synthetic>` for local messages, no usage worth counting) |
| Input / output | `message.usage.input_tokens`, `message.usage.output_tokens` (output includes thinking: `output_tokens_details.thinking_tokens` is a part of it) |
| Cache read / write | `message.usage.cache_read_input_tokens`, `message.usage.cache_creation_input_tokens` (split by TTL in `cache_creation.ephemeral_5m_input_tokens` / `_1h_`) |
| Time | `timestamp`, ISO 8601 UTC |
| Ids | `message.id`, `requestId`, `uuid` |
| Session | `sessionId` (also `session_id`) |

**Dedupe is required.** Claude Code writes one line per content block, each
with the same `message.id`, `requestId` and **identical** `usage`. Today: 371
assistant lines, 159 unique `(message.id, requestId)` pairs (1–4 lines each),
and no pair with differing usage numbers. Summing every line overstates every
token count about 2.4×. Keep one per pair.

**The day comes from each entry, not the file.** Files changed today held
2,030 assistant lines, of which 371 were from today: sessions run across
days. The mtime filter is only a pre-filter; each entry's `timestamp`, in the
worker's local time zone, decides the day.

**Against CodeBurn, the same moment:** 159 calls, 2 sessions, input 344,
output 110,766, cache read 27,643,019, cache write 292,364: identical.

**Plan limits:** a few entries for a rate-limit error carry `quotaLimits`
(`rateLimitType` such as `five_hour`, `resetsAt`, `status`, `overageStatus`).
That is a reset time when a limit is hit, not a used percentage. Claude Code
plan windows still need another source (§2 of the spec stands).

**Decoding:** some entries use tool-call ids as object keys
(`wireIngestContext.<id>`). A decoder must not walk unknown maps. Typed
decoding of the fields above only, as the spec says, avoids this. Entries
also carry `cwd` and `gitBranch`, which must never be kept.

## 2. Codex

`~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl`. Not used today on this
machine, so measured on its latest day (28 Oct: 4 files, 286 lines).

**Two parallel records of each call.** Read one, never both:

- `event_msg` with `payload.type = "token_count"`: `payload.info.last_token_usage`
  (this call) and `payload.info.total_token_usage` (running total for the
  thread), each with `input_tokens`, `cached_input_tokens`,
  `cache_write_input_tokens`, `output_tokens`, `reasoning_output_tokens`,
  `total_tokens`.
- `token_usage_record`: `payload.usage` (this call), `turn_token_usage`,
  `thread_token_usage`, with a `payload.response_id` that can serve as the
  dedupe key.

Both gave 27 records for 27 calls, and the sum of `last_token_usage` equals
the final `total_token_usage` of each thread, so no repeats were seen. A
repeated running total should still be skipped as a repeat. Prefer
`token_usage_record` when present (it has `response_id`), else `token_count`.

**Input includes cached tokens.** CodeBurn's input 80,620 = `input_tokens`
670,444 − `cached_input_tokens` 589,824. `Today.input_tokens` is uncached,
so subtract. Output (5,409) already includes reasoning (1,282): don't add it.

**Sessions are top-level threads.** Two of the four files are subagents
(`session_meta.payload.source.subagent`, with `parent_thread_id`). CodeBurn
counts 2 sessions but includes the subagents' tokens (calls 27 match). Do the
same.

**Plan windows are in the file.** Every `token_count` event carries
`payload.rate_limits`: `primary` and `secondary`, each with `used_percent`,
`window_minutes` and `resets_at`, plus `plan_type` (for example `plus`). That
is exactly `QuotaWindow`, with no credentials read. **This contradicts the
spec's §2 for Codex** (see "For the owner").

**Never keep:** `session_meta` holds `creator_account_id`,
`creator_user_id`, `cwd` and `git`. `rate_limits.credits.balance` is a
string and is not needed.

## 3. OpenCode

`opencode stats --days 0 --json --cost`. The worker never opens
`opencode.db`.

- **Through the running service** (`opencode serve --service`): 0.1 s.
  **`--standalone`** (a private server): 0.7 s, same numbers, and no
  process left behind 2 s later. Use `--standalone`, so a worker without the
  service does not start one that stays.
- **JSON:** `range.from` is local midnight; `sessions`, `subagents`,
  `steps` (= calls), `tokens.input`, `tokens.output`, `tokens.reasoning`,
  `tokens.cache.read`, `tokens.cache.write`, `cost`, and `models[]` with
  `model.id`, `model.providerID` and the same token block per model. Also
  tool names and activity, which are not needed.
- **Against CodeBurn:** steps 28 = calls 28, sessions 1, input 156,638 and
  cache read 1,075,328 match. CodeBurn's output 14,087 = `output` 7,078 +
  `reasoning` 7,009: add reasoning for OpenCode.
- **Cost:** OpenCode says `0`; CodeBurn says $0.034. The model used,
  `nemotron-3.5-super-vl-free` from provider `opencode`, is a free model, so
  OpenCode's 0 is most likely right and CodeBurn's figure a guess. A price
  table keyed by model alone would repeat CodeBurn's mistake.

## 4. Cache hit

CodeBurn's `cacheHitPercent` is cache read ÷ (cache read + uncached input),
rounded. Cache writes are left out: Claude Code gives 100 this way and 99 with
writes counted, and CodeBurn says 100.

## For the owner

1. **Codex plan windows can be native.** The rollouts carry used %, window
   and reset time, with no credentials. Spec §2 says plan windows are not
   native in v1. Read Codex's natively (the latest `rate_limits` of the day),
   and keep CodeBurn only for Claude Code's?
2. **OpenCode's cost:** use OpenCode's own `cost`, which knows its free
   models, instead of the embedded price table for OpenCode? D-058 says cost
   comes from the table.
3. Nothing found contradicts the rest of the spec. Claude Code matched
   CodeBurn exactly.
