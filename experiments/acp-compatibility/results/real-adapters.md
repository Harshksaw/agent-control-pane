# Real ACP adapters: handshake only

Generated 2026-10-15T18:37:52Z by `go run ./cmd/spike` (or the matrix test) on linux/arm64, go1.26.0.

- `coder`: github.com/coder/acp-go-sdk v0.13.5
- `caelis`: github.com/caelis-labs/acp-go-sdk v1.5.0 (schema 1.25.0)

Each run: `npx -y <package>@<exact version>` in a fresh temp directory, `initialize` (protocolVersion 1, no fs/terminal capabilities), `session/new` (cwd = that temp directory, no MCP servers supplied in `mcpServers`; the Claude adapter still started servers from the user's local configuration), 3 s to collect follow-up notifications, then the SDK's shutdown and a /proc check of the whole process tree. Where the agent's PID was unknown the tree could not be checked; those rows say `unverified` instead of a survivor count. **No `session/prompt` was sent** (asserted from the wire transcript). Emails, organisation and plan are redacted.

| Adapter | SDK | init | session/new | protocol | prompt sent | tree size | survivors after SDK shutdown | left at end |
|---|---|---|---|---|---|---|---|---|
| claude-agent-acp@0.90.0 | coder | ok (1060ms) | ok (825ms) | 1 | false | 9 | 3 | 0 |
| claude-agent-acp@0.90.0 | caelis | ok (1064ms) | ok (806ms) | 1 | false | 9 | 0 | 0 |
| codex-acp@2.2.2 | coder | ok (881ms) | ok (382ms) | 1 | false | 5 | 0 | 0 |
| codex-acp@2.2.2 | caelis | ok (798ms) | ok (307ms) | 1 | false | 5 | 0 | 0 |

## claude-agent-acp

- package: `@agentclientprotocol/claude-agent-acp@0.90.0` (published 2026-10-13T16:57:17Z)
- version choice: newest non-prerelease version published at least 24h before the run (2026-10-15); newer releases and -preview builds excluded

### initialize result (wire, from the first SDK run)

```json
{
  "protocolVersion": 1,
  "agentCapabilities": {
    "_meta": {
      "claudeCode": {
        "promptQueueing": true
      },
      "authStatus": {}
    },
    "promptCapabilities": {
      "image": true,
      "embeddedContext": true
    },
    "mcpCapabilities": {
      "http": true,
      "sse": true
    },
    "auth": {
      "logout": {}
    },
    "providers": {},
    "loadSession": true,
    "sessionCapabilities": {
      "additionalDirectories": {},
      "close": {},
      "delete": {},
      "fork": {},
      "list": {},
      "resume": {}
    }
  },
  "agentInfo": {
    "name": "@agentclientprotocol/claude-agent-acp",
    "title": "Claude Agent",
    "version": "0.90.0"
  },
  "authMethods": [],
  "_meta": {
    "steering": {
      "supported": true
    }
  }
}
```

### session/new result (summary)

- top-level keys: `configOptions`, `modes`, `sessionId`
- modes: current `default`, available `default`, `acceptEdits`, `plan`, `auto`, `bypassPermissions`
- configOptions: `mode(mode)=default`, `model(model)=opus`, `effort(thought_level)=high`, `fast(model_config)=off`

### claude-agent-acp via `coder`

- decoded: protocolVersion 1, agentInfo `@agentclientprotocol/claude-agent-acp 0.90.0`, authMethods `[]`
- initialize fields on the wire that the SDK dropped when decoding: `[]`
- session/new fields on the wire that the SDK dropped when decoding: `[]`
- agent-to-client messages on the wire: `[a2c notify _auth/status_update a2c notify _auth/status_update a2c notify session/update]`
- session/update notifications written after the session/new response: 1
- delivered to client callbacks: `[update:available_commands_update 76 commands]`
- process tree before shutdown (9): `3196929(ppid 3196921, pgid 3196877) npm exec @agent; 3196942(ppid 3196929, pgid 3196877) sh; 3196943(ppid 3196942, pgid 3196877) node; 3196985(ppid 3196943, pgid 3196877) claude; 3197021(ppid 3196985, pgid 3196877) npm exec @gitkr; 3197055(ppid 3197021, pgid 3196877) sh; 3197056(ppid 3197055, pgid 3196877) node; 3197067(ppid 3197056, pgid 3196877) gk; 3197077(ppid 3197067, pgid 3196877) gk`
- shutdown: 25ms, err=``
- survivors after SDK shutdown: `[3197056 node (pgid 3196877) 3197067 gk (pgid 3196877) 3197077 gk (pgid 3196877)]`
- harness kill actions: `[kill(3197056, SIGKILL) err=<nil> kill(3197067, SIGKILL) err=<nil> kill(3197077, SIGKILL) err=<nil>]`
- left at end: 0
- transcript: `results/transcripts/real/claude-agent-acp/coder.jsonl`

### claude-agent-acp via `caelis`

- decoded: protocolVersion 1, agentInfo `@agentclientprotocol/claude-agent-acp 0.90.0`, authMethods `[]`
- initialize fields on the wire that the SDK dropped when decoding: `[.agentCapabilities.providers .agentCapabilities.sessionCapabilities.fork]`
- session/new fields on the wire that the SDK dropped when decoding: `[]`
- agent-to-client messages on the wire: `[a2c notify _auth/status_update a2c notify _auth/status_update a2c notify session/update]`
- session/update notifications written after the session/new response: 1
- delivered to client callbacks: `[update:available_commands_update 76 commands]`
- process tree before shutdown (9): `3197251(ppid 3196921, pgid 3197251) npm exec @agent; 3197264(ppid 3197251, pgid 3197251) sh; 3197265(ppid 3197264, pgid 3197251) node; 3197287(ppid 3197265, pgid 3197251) claude; 3197338(ppid 3197287, pgid 3197251) npm exec @gitkr; 3197371(ppid 3197338, pgid 3197251) sh; 3197372(ppid 3197371, pgid 3197251) node; 3197380(ppid 3197372, pgid 3197251) gk; 3197389(ppid 3197380, pgid 3197251) gk`
- shutdown: 44ms, err=``
- survivors after SDK shutdown: `[]`
- left at end: 0
- transcript: `results/transcripts/real/claude-agent-acp/caelis.jsonl`

## codex-acp

- package: `@agentclientprotocol/codex-acp@2.2.2` (published 2026-10-10T03:31:09Z)
- version choice: newest non-prerelease version published at least 24h before the run (2026-10-15); newer releases and -preview builds excluded

### initialize result (wire, from the first SDK run)

```json
{
  "protocolVersion": 1,
  "agentInfo": {
    "name": "@agentclientprotocol/codex-acp",
    "title": "Codex",
    "version": "2.2.2"
  },
  "agentCapabilities": {
    "auth": {
      "logout": {}
    },
    "providers": {},
    "loadSession": true,
    "promptCapabilities": {
      "embeddedContext": true,
      "image": true
    },
    "sessionCapabilities": {
      "resume": {},
      "list": {},
      "close": {},
      "delete": {},
      "fork": {},
      "additionalDirectories": {},
      "subagents": {}
    },
    "mcpCapabilities": {
      "acp": false,
      "http": true,
      "sse": false
    },
    "_meta": {
      "authStatus": {}
    }
  },
  "authMethods": [
    {
      "id": "api-key",
      "name": "API Key",
      "description": "Use an API key to authenticate",
      "_meta": {
        "api-key": {
          "provider": "openai"
        }
      }
    },
    {
      "id": "chat-gpt",
      "name": "ChatGPT",
      "description": "Use ChatGPT to authenticate"
    }
  ],
  "_meta": {
    "steering": {
      "supported": true
    }
  }
}
```

### session/new result (summary)

- top-level keys: `configOptions`, `models`, `modes`, `sessionId`
- modes: current `agent`, available `read-only`, `workspace-write`, `agent`, `agent-full-access`
- models (unstable field): current `gpt-6.1-sol[xhigh]`, 40 available: `gpt-6.1-sol[low]`, `gpt-6.1-sol[medium]`, `gpt-6.1-sol[high]`, `gpt-6.1-sol[xhigh]`, `gpt-6.1-sol[max]`, `gpt-6.1-sol[ultra]`, `gpt-6-astra[low]`, `gpt-6-astra[medium]`, `gpt-6-astra[high]`, `gpt-6-astra[xhigh]`, `gpt-6-astra[max]`, `gpt-6-astra[ultra]`, `gpt-6-sol[low]`, `gpt-6-sol[medium]`, `gpt-6-sol[high]`, `gpt-6-sol[xhigh]`, `gpt-6-sol[max]`, `gpt-6-sol[ultra]`, `gpt-6-luna[low]`, `gpt-6-luna[medium]`, `gpt-6-luna[high]`, `gpt-6-luna[xhigh]`, `gpt-6-luna[max]`, `gpt-5.6-sol[low]`, `gpt-5.6-sol[medium]`, `gpt-5.6-sol[high]`, `gpt-5.6-sol[xhigh]`, `gpt-5.6-sol[max]`, `gpt-5.6-sol[ultra]`, `gpt-5.6-terra[low]`, `gpt-5.6-terra[medium]`, `gpt-5.6-terra[high]`, `gpt-5.6-terra[xhigh]`, `gpt-5.6-terra[max]`, `gpt-5.6-terra[ultra]`, `gpt-5.6-luna[low]`, `gpt-5.6-luna[medium]`, `gpt-5.6-luna[high]`, `gpt-5.6-luna[xhigh]`, `gpt-5.6-luna[max]`
- configOptions: `mode(mode)=agent`, `collaboration_mode(collaboration_mode)=default`, `model(model)=gpt-6.1-sol`, `reasoning_effort(thought_level)=xhigh`, `fast-mode(model_config)=off`

### codex-acp via `coder`

- decoded: protocolVersion 1, agentInfo `@agentclientprotocol/codex-acp 2.2.2`, authMethods `[agent:api-key agent:chat-gpt]`
- initialize fields on the wire that the SDK dropped when decoding: `[.agentCapabilities.sessionCapabilities.subagents]`
- session/new fields on the wire that the SDK dropped when decoding: `[.models]`
- agent-to-client messages on the wire: `[a2c notify _auth/status_update a2c notify session/update]`
- session/update notifications written after the session/new response: 1
- delivered to client callbacks: `[update:available_commands_update 16 commands]`
- process tree before shutdown (5): `3197455(ppid 3196921, pgid 3196877) npm exec @agent; 3197488(ppid 3197455, pgid 3196877) sh; 3197489(ppid 3197488, pgid 3196877) node; 3197496(ppid 3197489, pgid 3196877) node; 3197503(ppid 3197496, pgid 3196877) codex`
- shutdown: 2035ms, err=``
- survivors after SDK shutdown: `[]`
- left at end: 0
- transcript: `results/transcripts/real/codex-acp/coder.jsonl`

### codex-acp via `caelis`

- decoded: protocolVersion 1, agentInfo `@agentclientprotocol/codex-acp 2.2.2`, authMethods `[agent:api-key agent:chat-gpt]`
- initialize fields on the wire that the SDK dropped when decoding: `[.agentCapabilities.providers .agentCapabilities.sessionCapabilities.fork .agentCapabilities.sessionCapabilities.subagents]`
- session/new fields on the wire that the SDK dropped when decoding: `[.models]`
- agent-to-client messages on the wire: `[a2c notify _auth/status_update a2c notify session/update]`
- session/update notifications written after the session/new response: 1
- delivered to client callbacks: `[update:available_commands_update 16 commands]`
- process tree before shutdown (5): `3198009(ppid 3196921, pgid 3198009) npm exec @agent; 3198050(ppid 3198009, pgid 3198009) sh; 3198051(ppid 3198050, pgid 3198009) node; 3198058(ppid 3198051, pgid 3198009) node; 3198065(ppid 3198058, pgid 3198009) codex`
- shutdown: 2026ms, err=``
- survivors after SDK shutdown: `[]`
- left at end: 0
- transcript: `results/transcripts/real/codex-acp/caelis.jsonl`
