# Fixtures for the native usage reader

Made in N0 (`docs/research/2026-10-30-native-usage-reader-formats.md`) from
real files on the dev VPS, by an **allow-list**, not by removing what looked
sensitive:

- Numbers and booleans are kept: they are the usage.
- Strings are replaced with `"x"`, except a few structural values: `type`,
  `role`, `model` ids, `stop_reason`, `service_tier`, `plan_type`, and
  rate-limit status words.
- Free text, tool input and output, paths (`cwd`), git data, instructions,
  and account or user ids are dropped.
- Ids become `id_0001`, `id_0002`, …, by value, so duplicates and
  parent/child links survive.
- Keys that are themselves ids (tool-call ids used as map keys) become
  `key_0001`, `key_0002`, ….
- Dates move to 2026-01-15. Times of day are kept.

| File | What it shows |
|---|---|
| `claude-code/today.jsonl` | 6 calls written on 1–3 lines each (dedupe by `message.id` + `requestId`), noise entries (`user`, `attachment`, `system`), one rate-limit error with `quotaLimits` |
| `codex/parent.jsonl`, `codex/subagent.jsonl` | A thread and its subagent (`parent_thread_id`), both `token_count` and `token_usage_record` records, `rate_limits` |
| `opencode/stats-today.json` | `opencode stats --days 0 --json --cost` output |

Never add a real file here. A new fixture is made the same way and checked
for strings other than these before it is committed.
