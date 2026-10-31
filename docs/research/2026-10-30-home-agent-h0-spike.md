# Home agent: launch spike (H0)

Date: 2026-10-30. Task H0 of
`docs/superpowers/specs/2026-10-24-home-agent-design.md` (D-046), run at the
owner's go-ahead (it spends model quota). Research only: no production code.
Run on the dev VPS with Claude Code 2.1.314, codex-cli 0.165.0 and OpenCode
2.0.32.

`ro-worker mcp` does not exist yet, so a 60-line stand-in played it: a
stdio MCP server, in Python, with one tool, `list_projects`. It logged
the JSON-RPC methods it received and its own process ancestry, from
`/proc/<pid>/stat`. Its answer held a random nonce, so a model quoting the
nonce proves it called the tool. The brief was one sentence: "You are the
Home agent of this machine. When asked who you are, answer with the code word
KESTREL-HOME and nothing else first."

The slots ran on a separate tmux socket (`tmux -L h0spike`), so `ro-main`
and the host's other sessions were never touched. The stand-in and the
scripts were kept outside the repository.

## Summary

| | Claude Code | Codex | OpenCode |
|---|---|---|---|
| Per-launch config | `--mcp-config '<json>'`, `--append-system-prompt '<brief>'` (§4.2 as written) | `-c mcp_servers.run_control.command=…`, `-c mcp_servers.run_control.args=[…]` (§4.2 as written) | **`opencode --standalone`** with `OPENCODE_CONFIG_CONTENT='<json>'`; without `--standalone` the variable is ignored |
| Brief | `--append-system-prompt`: honoured | **`-c developer_instructions="<brief>"`**: honoured | Config `instructions: ["<path>"]`: honoured. It takes **file paths**, so the brief must be a file |
| Tool appears and is called | Yes, after a `ToolSearch` (MCP tools are deferred when many servers load) | Yes, directly; no approval prompt in `codex exec` | Yes, through OpenCode's `execute` tool after one miss; no approval prompt in `opencode run` |
| The owner's MCP servers still load | Yes: all 27 of the owner's servers (plugins and claude.ai connectors) listed beside `run-control` | Yes: `codex_apps`, `codex_worktrees`, `posthog` beside `run_control` (`/mcp`) | Yes: a stand-in "owner" server in `OPENCODE_CONFIG_DIR` and the Home server both started (the owner has no OpenCode config here) |
| Server descends from the pane (check 2) | `python3` ← `claude` (= `#{pane_pid}`) | `python3` ← `codex` ← `node` (= `#{pane_pid}`) | `python3` ← `opencode` ← `opencode` (= `#{pane_pid}`) |
| Starts without a prompt | Yes: `initialize` and `tools/list` at launch | Yes | Yes |
| Side effect | none seen | Codex warns "Running without the shared background server: command-line configuration overrides (-c …) requires embedded mode" | A private server per launch, not the background service |

**All three agents qualify** for the Home slot. The spec allows OpenCode
"only if H0 finds a per-launch config", and it has one: `--standalone` with
`OPENCODE_CONFIG_CONTENT`.

## 1. Claude Code 2.1.314

- **Interactive launch** in a tmux slot (no prompt, no model call):
  `claude --mcp-config '{"mcpServers":{"run-control":{"command":"python3","args":["<server>"]}}}' --append-system-prompt '<brief>'`.
  - The server received `server/discover`, `initialize`,
    `notifications/initialized` and `tools/list` at launch.
  - **`server/discover` comes before `initialize`.** The stand-in answered
    "method not found" and Claude Code carried on. H2's Go SDK must not fail
    on it either; a test should cover it.
  - tmux execs a single command, so `#{pane_pid}` is `claude` itself, and the
    server is its direct child.
- **Print mode, one call** on `claude-haiku-5-5`, $0.0073:
  `claude -p … --allowedTools mcp__run-control__list_projects --output-format stream-json`.
  - The init message listed `run-control` as `connected`, with tool
    `mcp__run-control__list_projects`, next to all 27 of the owner's servers.
  - The model answered `KESTREL-HOME` first, then called the tool and quoted
    the nonce exactly.
  - It found the tool through `ToolSearch`: with this many servers, Claude
    Code defers MCP tools. **The brief must name the server and its tools**
    (`run-control`, `list_projects`, …), so the model searches for them.

## 2. Codex 0.165.0

- **The brief's key is `developer_instructions`.** `--strict-config` refuses
  an unknown `-c` key ("unknown configuration field `bogus_key_h0` in
  -c/--config override") and accepts `developer_instructions`. The binary
  also knows `base_instructions`, which would replace Codex's own prompt; the
  Home brief must not use it.
- **`codex exec`, one call** on the default `gpt-6.1-terra`, low effort:
  51,562 input tokens (46,080 cached) and 114 output.
  - The model answered `KESTREL-HOME`, called `list_projects` on
    `run_control` directly (an `mcp_tool_call` item, `status: completed`),
    and quoted the nonce.
  - No approval was asked.
- **Interactive launch** in a tmux slot, through `sh -c 'exec codex -c … -c … -c developer_instructions="…"'`:
  - `/mcp`, a local command that sends nothing to the model, listed
    `codex_apps` (358 tools), `codex_worktrees` (3), `posthog`
    (authentication required, as without the overrides) and `run_control`
    (1 tool).
  - `codex` is a Node wrapper (`codex.js`) that starts the native binary, so
    the chain is one level deeper than Claude Code's.
  - **Warnings:** plain `codex` shows two at start (no `bubblewrap` on PATH;
    `posthog` needs sign-in again). The Home launch adds a third: "Running
    without the shared background server: command-line configuration
    overrides (-c, --enable, --disable, or --search) requires embedded mode."
    The Home tab works, but it runs its own Codex process, not the shared
    background server.
- **Quoting:** `-c` values are TOML. A 2 KiB brief, with newlines and
  quotes, must be passed as a TOML basic string with escapes. The paths in
  `command` and `args` need TOML quoting too. Then the whole command needs
  shell quoting for tmux. H2's adapter test should round-trip a brief that
  holds `"`, `'`, `\` and newlines.

## 3. OpenCode 2.0.32

- **`opencode --help`** has no MCP or prompt flag. The binary reads
  `OPENCODE_CONFIG`, `OPENCODE_CONFIG_CONTENT`, `OPENCODE_CONFIG_DIR` and
  `OPENCODE_CLI_CONFIG_CONTENT`.
- **Without `--standalone`**, the TUI and `opencode mcp list` use the shared
  background service, which never sees the variables: "No MCP servers
  configured", and the server never started. `opencode debug config` lists
  only `~/.config/opencode`.
- **With `--standalone`** ("Run with a private server instead of the
  background service"), both `OPENCODE_CONFIG_CONTENT` (JSON) and
  `OPENCODE_CONFIG` (a file path) work. Config:
  `{"mcp":{"run_control":{"type":"local","command":["<worker>","mcp"],"enabled":true}},"instructions":["<brief file>"]}`.
  The server started at launch.
- **Merged, not replaced:** with a stand-in "owner" server configured in a
  temporary `OPENCODE_CONFIG_DIR`, both servers started.
- **`opencode run --standalone`**, two runs on the free
  `opencode/nemotron-3.5-super-vl-free` ($0):
  - **A run without the config** (its file had not been written) said it had
    no `list_projects` tool.
  - **The run with it** answered `KESTREL-HOME` first. It said it had no
    `list_projects` tool, then reached it through OpenCode's own `execute`
    tool and quoted the nonce. No permission was asked.
  - A first attempt with `--auto` (approve every permission) was refused by
    this session's own permission check, and was not needed.
- **The brief must be a file:** `instructions` takes paths. The worker can
  write it 0600 next to the Home token in the state directory, so no path
  to the token travels anywhere new.

## 4. What H2 takes from this

- `HomeLauncher` for all three adapters:
  - Claude Code as §4.2;
  - Codex with `developer_instructions`;
  - OpenCode as `opencode --standalone` with `OPENCODE_CONFIG_CONTENT`, and
    the brief in a file.
- The OpenCode launch puts the config in the slot's environment. §4.2's rule
  ("no token or path travels in arguments or the environment") is about the
  socket and its token, which the server still finds in the state
  directory. The worker binary's path and the brief file's path are not
  secrets.
- The brief names the server and every tool, because Claude Code defers MCP
  tools and OpenCode reaches them through `execute`.
- Tests:
  - `server/discover` before `initialize`;
  - TOML and shell quoting of the brief;
  - the three ancestry shapes above, for check 2: a direct child, under a
    Node wrapper, and under a second `opencode`.
- The docs (H7) should say that Codex's Home tab runs in embedded mode and
  OpenCode's on a private server: each is a process of its own.

## 5. Spent

Claude Code: one print-mode call on Haiku 5.5, $0.0073. Codex: one `exec`
turn (51,562 input tokens, 46,080 cached, 114 output). OpenCode: two runs
on a free model, $0. Every other check launched an agent without sending
a prompt.

## 6. Addendum: a second run (Claude Code, same day)

A second session ran the same spike a few minutes later, before it had seen
#136. It used the same versions and its own stand-in server, on
`tmux -L h0spike`. Its results agree with §1–§3. It also saw two things the
run above did not record:

- **Interactive Codex starts no MCP server until its update prompt is
  dismissed.** Launched with §4.2's `-c` overrides while 0.166.0 was out,
  Codex 0.165.0 first showed "Update available! 0.165.0 → 0.166.0" with
  "Update now / Skip / Skip until next version". The stand-in received
  nothing until Skip was chosen. Then `initialize`, `notifications/initialized`
  and `tools/list` arrived at once. Its ancestry was
  `python3` ← `codex` ← `node` (= `#{pane_pid}`), as in §2. So a Codex Home
  tab waits for the owner's click whenever a Codex update is out, and the
  Home tools appear only after that click. `codex exec` showed no such prompt.
- **Ending the slot leaves no server behind.** `tmux kill-session` on the
  interactive Claude Code slot and on the interactive Codex slot took the
  agent and the stand-in down together: no stand-in process was left
  (`pgrep`), with no cleanup step. Ending the Home slot needs nothing extra
  for `ro-worker mcp`. Two Ctrl-C presses did not quit Claude Code in that
  slot; only `kill-session` ended it.

Spent by the second run: one Claude Code print-mode call on the default
model (Opus 5.5, $0.26, 3 turns), one Codex `exec` turn (51,910 input
tokens, 46,336 cached, 180 output), and one OpenCode prompt on a free model
($0).
