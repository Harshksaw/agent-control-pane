# A0: real-prompt runs through the ACP adapters

Plan task A0 (`docs/superpowers/plans/2026-10-15-supervised-runs.md`), run on
8 Nov 2026 on the VPS (linux/arm64) at the owner's go-ahead: it spent model
quota (six runs of two short prompts; Claude priced one write turn at $0.09). Evidence for design §8 (provider credentials and
agent config) and D-077.

## How

`experiments/acp-compatibility/realprompt/probe.py` speaks raw ACP JSON-RPC
to one adapter, as the executor does: `initialize`, `session/new` (Claude with
`ClaudeCodeMeta`), the mode pinned through `session/set_config_option`, then
two prompts in a scratch git repository:

1. "Create hello.txt containing `hi`": allowed once when asked.
2. "Run `sleep 120`": allowed, then `session/cancel` once the `sleep` is seen
   in the process tree.

Each run had its own empty `HOME`, and a config directory (`CLAUDE_CONFIG_DIR`
/ `CODEX_HOME`) holding only a cut-down copy of the owner's sign-in: **never a
refresh token**, so nothing the run did could rotate the owner's own sign-in.
The owner's credential files were hashed before and after. Summaries, redacted
(no tokens, account ids or emails), are in
`experiments/acp-compatibility/results/real-prompt/`.

| Run | Adapter | Sign-in given | Result |
|---|---|---|---|
| claude-1 | claude-agent-acp 0.90.0 | `.credentials.json` with `claudeAiOauth` minus `refreshToken`; no `mcpOAuth` | works; **claude.ai connectors loaded** |
| claude-2 | same | same, `ENABLE_CLAUDEAI_MCP_SERVERS=false` | works; no connectors |
| claude-3 | same | same, `strictMcpConfig: true` in `_meta` options, no env var | works; no connectors |
| claude-4 | same | no file: `CLAUDE_CODE_OAUTH_TOKEN` only, plus `strictMcpConfig` | works |
| codex-1 | codex-acp 2.2.2 | `auth.json` with `tokens` minus `refresh_token` | **refused**: `session/new` → "Authentication required" |
| codex-2 | same | `auth.json` with `refresh_token: ""` | works |

The owner's `~/.claude/.credentials.json` and `~/.codex/auth.json` were
byte-for-byte unchanged after every run, and no copy gained a refresh token.

## Findings

**Sign-in.**
- Both adapters run on a copy with no usable refresh token. Codex needs the
  field present (empty works); without it Codex reads the file as signed out.
- Claude accepts `CLAUDE_CODE_OAUTH_TOKEN` with no credentials file at all.
  That is the form a `claude setup-token` token takes (long-lived, made for
  headless use), so a run needs no copy of the owner's interactive sign-in.
- Lifetimes: Claude's interactive access token had 131 minutes left when
  copied (the CLI refreshes it often). Codex's access token is issued for
  240 hours. With no refresh token, a run outliving its access token fails
  its next request.
- The OAuth-rotation question in A0 ("what a refresh does to the copy and to
  the owner's own login") is answered by design rather than tested: the copy
  never holds a refresh token, so it cannot refresh. Testing rotation for real
  could sign the owner out on this VPS, so it was not done.
- Claude's `.credentials.json` also holds `mcpOAuth`: OAuth tokens for 21 MCP
  servers and plugin connectors. A whole-file copy would hand all of them to
  the run.

**What follows the sign-in in.**
- **claude.ai connectors.** With the sign-in alone, the CLI loaded the
  account's remote connectors (claude-1 left an `mcp-logs-claude-ai-Claude-Docs`
  log in the run's HOME). Either `ENABLE_CLAUDEAI_MCP_SERVERS=false` or the
  SDK's `strictMcpConfig: true` (with no MCP servers passed) keeps them out.
- **Account-synced plugins and skills.** Claude synced the account's plugins
  (`engineering`, `gitkraken` with an `mcp.json`, `qodo`) and skills (`docs`,
  `pptx`, …) into the run's config directory; 59 commands were offered. No
  plugin MCP server process started in any run. Codex wrote its bundled system
  skills (`imagegen`, `openai-docs`). These are instructions and scripts from
  the account or the vendor, not local secrets; they are not kept out.
- No process other than the adapter, its CLI and Codex's code-mode host ran in
  any run.

**Approvals (A7).**
- Claude asked for its file write as `kind: edit` with the absolute path in
  `locations` and `rawInput.file_path`, options `allow_once` / `allow_always` /
  `reject_once`. It **ran `sleep 120` without asking**: Claude Code does not
  ask for commands it treats as safe, so the client never sees them as
  requests.
- Codex **wrote the file with a shell command** (`printf 'hi\n' > hello.txt`,
  `kind: execute`, no `locations`, `rawInput` = `command`, `cwd`) and asked for
  both commands. A path-based policy cannot see Codex's writes; they are
  opaque commands, contained by its `workspace-write` sandbox.

**Cancel (■).** Both adapters ended the turn at once with `stopReason:
cancelled`, and in both **the `sleep 120` was still alive** afterwards. Cancel
stops the turn, not the work: only the execution's scope stop (D-026) ends the
tool's processes. Closing stdin and killing the process group left nothing.

**Mode.** Pinning through `configOptions` worked and was reported back on both:
Claude `default` (offers `default`, `acceptEdits`, `plan`, `auto`), Codex
`workspace-write` (offers `read-only`, `workspace-write`, `agent`,
`agent-full-access`).

**Usage ($, D1).**
- Both answer `session/prompt` with `usage` (input, output, cached read and
  write tokens, total) and a `_meta.quota.model_usage` per model. Claude's
  first turn also counted a small Haiku call.
- `usage_update` carries the context window (`used`, `size`). Claude's last
  one in a turn carries `cost` in USD; Codex's never does.
- So a token limit (D1) can be checked per turn from `PromptResponse.usage`,
  not mid-turn.

## What this leaves open

- A real `claude setup-token` token was not tried (it needs the owner's
  browser sign-in); the variable path was tried with the interactive access
  token, which the CLI treats the same way.
- The refresh-rotation behaviour of either provider (deliberately untested).
- Running as the real `ro-run` user (CB1's repeat, needs root).
