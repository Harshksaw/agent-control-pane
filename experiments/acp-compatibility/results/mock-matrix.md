# ACP mock matrix

Generated 2026-10-15T19:06:33Z by `go run ./cmd/spike` (or the matrix test) on linux/arm64, go1.26.0.

- `coder`: github.com/coder/acp-go-sdk v0.13.5
- `caelis`: github.com/caelis-labs/acp-go-sdk v1.5.0 (schema 1.25.0)

Agent: `mockagent` (built with caelis-labs/acp-go-sdk v1.5.0, deterministic, no model). Each cell is a fresh agent process: initialize, session/new, the scenario, then the SDK's shutdown and a /proc check that nothing survived.

| Scenario | coder | caelis |
|---|---|---|
| handshake | PASS (20ms) | PASS (21ms) |
| stream-reply | PASS (123ms) | PASS (131ms) |
| tool-call | PASS (12ms) | PASS (18ms) |
| permission-allow | PASS (11ms) | PASS (18ms) |
| permission-deny | PASS (11ms) | PASS (17ms) |
| permission-repeated | PASS (11ms) | PASS (19ms) |
| cancel-pending-permission | PASS (10ms) | PASS (18ms) |
| cancel-pending-permission-turnctx | PASS (21ms) | PASS (29ms) |
| cancel-long-child | PASS (33ms) | PASS (42ms) |
| prompt-ctx-cancel | PASS (253ms) | PASS (265ms) |
| escalate-stubborn | PASS (2575ms) | PASS (2582ms) |

## Recorded evidence (info checks, not pass/fail)

- **cancel-pending-permission / coder** — permission response frame on the wire: `true`. result {"outcome":{"outcome":"cancelled"}}
- **cancel-pending-permission / caelis** — permission response frame on the wire: `true`. result {"outcome":{"outcome":"cancelled"}}
- **cancel-pending-permission-turnctx / coder** — agent SDK withdrew the request ($/cancel_request cancelled the client handler ctx): `true`. handlers cancelled=1
- **cancel-pending-permission-turnctx / coder** — $/cancel_request seen on the wire: `true`. 
- **cancel-pending-permission-turnctx / coder** — permission response frame on the wire: `true`. result {"outcome":{"outcome":"cancelled"}}
- **cancel-pending-permission-turnctx / caelis** — agent SDK withdrew the request ($/cancel_request cancelled the client handler ctx): `true`. handlers cancelled=1
- **cancel-pending-permission-turnctx / caelis** — $/cancel_request seen on the wire: `true`. 
- **cancel-pending-permission-turnctx / caelis** — permission response frame on the wire: `true`. result {"outcome":{"outcome":"cancelled"}}
- **cancel-long-child / coder** — process groups: `true`. agent pgid=3251796 (harness pgid=3251796), inherit child pgid=3251796, detached child pgid=3251928
- **cancel-long-child / caelis** — process groups: `true`. agent pgid=3252062 (harness pgid=3251796), inherit child pgid=3252062, detached child pgid=3252070
- **prompt-ctx-cancel / coder** — process groups: `true`. agent pgid=3251796 (harness pgid=3251796), inherit child pgid=3251796, detached child pgid=3251938
- **prompt-ctx-cancel / coder** — Prompt returns immediately with an error (stopReason lost): `true`. err={"code":-32800,"message":"Request cancelled","data":{"error":"context canceled"}}
- **prompt-ctx-cancel / coder** — SDK sent session/cancel on ctx cancel: `true`. 
- **prompt-ctx-cancel / coder** — SDK sent $/cancel_request on ctx cancel: `true`. 
- **prompt-ctx-cancel / coder** — agent's prompt response after cancel (on the wire, dropped by the SDK): `true`. result={"stopReason":"cancelled"} error=
- **prompt-ctx-cancel / caelis** — process groups: `true`. agent pgid=3252091 (harness pgid=3251796), inherit child pgid=3252091, detached child pgid=3252099
- **prompt-ctx-cancel / caelis** — Prompt returns immediately with an error (stopReason lost): `true`. err={"code":-32800,"message":"Request cancelled","data":{"error":"context canceled"}}
- **prompt-ctx-cancel / caelis** — SDK sent session/cancel on ctx cancel: `false`. 
- **prompt-ctx-cancel / caelis** — SDK sent $/cancel_request on ctx cancel: `true`. 
- **prompt-ctx-cancel / caelis** — agent's prompt response after cancel (on the wire, dropped by the SDK): `true`. result={"stopReason":"cancelled"} error=
- **escalate-stubborn / coder** — process groups: `true`. agent pgid=3251796 (harness pgid=3251796), inherit child pgid=3251796, detached child pgid=3251948
- **escalate-stubborn / coder** — tree snapshot before escalation: `true`. [pid=3251941 ppid=3251827 pgid=3251796 comm=mockagent pid=3251947 ppid=3251941 pgid=3251796 comm=sleep pid=3251948 ppid=3251941 pgid=3251948 comm=sleep]
- **escalate-stubborn / coder** — SDK-native stop removed the whole tree: `false`. Shutdown took 1.512s err=coder: graceful exit timed out, killed pid 3251941: context deadline exceeded; survivors: [child(same pgid) child(own pgid)]
- **escalate-stubborn / caelis** — process groups: `true`. agent pgid=3252121 (harness pgid=3251796), inherit child pgid=3252121, detached child pgid=3252128
- **escalate-stubborn / caelis** — tree snapshot before escalation: `true`. [pid=3252121 ppid=3251827 pgid=3252121 comm=mockagent pid=3252127 ppid=3252121 pgid=3252121 comm=sleep pid=3252128 ppid=3252121 pgid=3252128 comm=sleep]
- **escalate-stubborn / caelis** — SDK-native stop removed the whole tree: `false`. Shutdown took 1.514s err=context deadline exceeded; survivors: [child(own pgid)]

## Details

### handshake

initialize + session/new; no fs/terminal capabilities advertised

**coder** (PASS)

- [pass] protocolVersion negotiated = 1: `got 1`
- [pass] agentInfo decoded: `acp-spike-mockagent 0.1.0`
- [pass] authMethods decoded (empty): `[]`
- [pass] session id returned: `mock-session-1`
- [pass] client advertised no fs/terminal on the wire: `initialize params: {"clientCapabilities":{"auth":{},"fs":{}},"clientInfo":{"name":"acp-spike-coder","version":"0.1.0"},"protocolVersion":1}`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/coder/handshake.jsonl`

**caelis** (PASS)

- [pass] protocolVersion negotiated = 1: `got 1`
- [pass] agentInfo decoded: `acp-spike-mockagent 0.1.0`
- [pass] authMethods decoded (empty): `[]`
- [pass] session id returned: `mock-session-1`
- [pass] client advertised no fs/terminal on the wire: `initialize params: {"clientCapabilities":{"auth":{},"fs":{}},"clientInfo":{"name":"acp-spike-caelis","version":"0.1.0"},"protocolVersion":1}`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/caelis/handshake.jsonl`

### stream-reply

50 agent_message_chunk updates, slow client handler (2ms each); all handled before the prompt response

**coder** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] 50 chunks received in order: `received=50`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/coder/stream-reply.jsonl`

**caelis** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] 50 chunks received in order: `received=50`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/caelis/stream-reply.jsonl`

### tool-call

tool_call(pending) -> tool_call_update(in_progress) -> tool_call_update(completed), in order

**coder** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] tool updates in order: `[tool_call call-tool-1 pending tool_call_update call-tool-1 in_progress tool_call_update call-tool-1 completed agent_message_chunk]`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/coder/tool-call.jsonl`

**caelis** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] tool updates in order: `[tool_call call-tool-1 pending tool_call_update call-tool-1 in_progress tool_call_update call-tool-1 completed agent_message_chunk]`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/caelis/tool-call.jsonl`

### permission-allow

one session/request_permission answered allow_once; agent reports the outcome

**coder** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] agent saw the client's choice: `reply="outcomes=selected:allow"`
- [pass] tool call final status matches decision: `status=completed`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/coder/permission-allow.jsonl`

**caelis** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] agent saw the client's choice: `reply="outcomes=selected:allow"`
- [pass] tool call final status matches decision: `status=completed`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/caelis/permission-allow.jsonl`

### permission-deny

one session/request_permission answered reject_once; agent reports the outcome

**coder** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] agent saw the client's choice: `reply="outcomes=selected:reject"`
- [pass] tool call final status matches decision: `status=failed`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/coder/permission-deny.jsonl`

**caelis** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] agent saw the client's choice: `reply="outcomes=selected:reject"`
- [pass] tool call final status matches decision: `status=failed`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/caelis/permission-deny.jsonl`

### permission-repeated

three permission requests in one turn: allow, deny, allow

**coder** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] three outcomes reported in order: `reply="outcomes=selected:allow,selected:reject,selected:allow"`
- [pass] requests strictly sequential (request, response) x3: `[request response request response request response]`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/coder/permission-repeated.jsonl`

**caelis** (PASS)

- [pass] prompt returned: `err=<nil>`
- [pass] stopReason end_turn: `end_turn`
- [pass] three outcomes reported in order: `reply="outcomes=selected:allow,selected:reject,selected:allow"`
- [pass] requests strictly sequential (request, response) x3: `[request response request response request response]`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/caelis/permission-repeated.jsonl`

### cancel-pending-permission

session/cancel while a permission request is pending; client resolves it as cancelled; turn ends cancelled

**coder** (PASS)

- [pass] permission request became pending: `err=<nil>`
- [pass] client resolved the pending request as cancelled: `resolved=1`
- [pass] prompt returned after cancel: `err=<nil>`
- [pass] stopReason cancelled: `cancelled`
- [pass] agent reports the cancelled outcome: `reply="outcomes=cancelled"`
- [info] permission response frame on the wire = `true`: `result {"outcome":{"outcome":"cancelled"}}`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/coder/cancel-pending-permission.jsonl`

**caelis** (PASS)

- [pass] permission request became pending: `err=<nil>`
- [pass] client resolved the pending request as cancelled: `resolved=1`
- [pass] prompt returned after cancel: `err=<nil>`
- [pass] stopReason cancelled: `cancelled`
- [pass] agent reports the cancelled outcome: `reply="outcomes=cancelled"`
- [info] permission response frame on the wire = `true`: `result {"outcome":{"outcome":"cancelled"}}`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/caelis/cancel-pending-permission.jsonl`

### cancel-pending-permission-turnctx

same, but the agent issues the request on its turn context, so its SDK withdraws it with $/cancel_request

**coder** (PASS)

- [pass] permission request became pending: `err=<nil>`
- [info] agent SDK withdrew the request ($/cancel_request cancelled the client handler ctx) = `true`: `handlers cancelled=1`
- [info] $/cancel_request seen on the wire = `true`
- [pass] prompt returned after cancel: `err=<nil>`
- [pass] stopReason cancelled: `cancelled`
- [pass] agent reports the cancelled outcome: `reply="outcomes=cancelled-by-turn"`
- [info] permission response frame on the wire = `true`: `result {"outcome":{"outcome":"cancelled"}}`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/coder/cancel-pending-permission-turnctx.jsonl`

**caelis** (PASS)

- [pass] permission request became pending: `err=<nil>`
- [info] agent SDK withdrew the request ($/cancel_request cancelled the client handler ctx) = `true`: `handlers cancelled=1`
- [info] $/cancel_request seen on the wire = `true`
- [pass] prompt returned after cancel: `err=<nil>`
- [pass] stopReason cancelled: `cancelled`
- [pass] agent reports the cancelled outcome: `reply="outcomes=cancelled-by-turn"`
- [info] permission response frame on the wire = `true`: `result {"outcome":{"outcome":"cancelled"}}`
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/caelis/cancel-pending-permission-turnctx.jsonl`

### cancel-long-child

session/cancel during a running `sleep 300` (two children: same and own process group); agent kills them; verify both PIDs gone

**coder** (PASS)

- [pass] both children running: `inherit=pid=3251927 ppid=3251921 pgid=3251796 comm=sleep detached=pid=3251928 ppid=3251921 pgid=3251928 comm=sleep`
- [info] process groups = `true`: `agent pgid=3251796 (harness pgid=3251796), inherit child pgid=3251796, detached child pgid=3251928`
- [pass] prompt returned after cancel: `err=<nil> after 1ms`
- [pass] stopReason cancelled: `cancelled`
- [pass] both child PIDs gone (pid+starttime via /proc): `survivors=[]`
- [pass] kill -0 fails for both child PIDs
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/coder/cancel-long-child.jsonl`

**caelis** (PASS)

- [pass] both children running: `inherit=pid=3252069 ppid=3252062 pgid=3252062 comm=sleep detached=pid=3252070 ppid=3252062 pgid=3252070 comm=sleep`
- [info] process groups = `true`: `agent pgid=3252062 (harness pgid=3251796), inherit child pgid=3252062, detached child pgid=3252070`
- [pass] prompt returned after cancel: `err=<nil> after 1ms`
- [pass] stopReason cancelled: `cancelled`
- [pass] both child PIDs gone (pid+starttime via /proc): `survivors=[]`
- [pass] kill -0 fails for both child PIDs
- [pass] no update handled after prompt returned: `late=0`
- [pass] no session/update after prompt response on the wire: `late=0`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- transcript: `results/transcripts/mock/caelis/cancel-long-child.jsonl`

### prompt-ctx-cancel

caller cancels the Go context of a running Prompt (long child) instead of sending session/cancel: what goes on the wire, and do the children die

**coder** (PASS)

- [pass] both children running: `inherit=pid=3251937 ppid=3251931 pgid=3251796 comm=sleep detached=pid=3251938 ppid=3251931 pgid=3251938 comm=sleep`
- [info] process groups = `true`: `agent pgid=3251796 (harness pgid=3251796), inherit child pgid=3251796, detached child pgid=3251938`
- [info] Prompt returns immediately with an error (stopReason lost) = `true`: `err={"code":-32800,"message":"Request cancelled","data":{"error":"context canceled"}}`
- [pass] children gone after context cancel: `survivors=[]`
- [info] SDK sent session/cancel on ctx cancel = `true`
- [info] SDK sent $/cancel_request on ctx cancel = `true`
- [info] agent's prompt response after cancel (on the wire, dropped by the SDK) = `true`: `result={"stopReason":"cancelled"} error=`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- prompt error surfaced by SDK: `{"code":-32800,"message":"Request cancelled","data":{"error":"context canceled"}}`
- transcript: `results/transcripts/mock/coder/prompt-ctx-cancel.jsonl`

**caelis** (PASS)

- [pass] both children running: `inherit=pid=3252098 ppid=3252091 pgid=3252091 comm=sleep detached=pid=3252099 ppid=3252091 pgid=3252099 comm=sleep`
- [info] process groups = `true`: `agent pgid=3252091 (harness pgid=3251796), inherit child pgid=3252091, detached child pgid=3252099`
- [info] Prompt returns immediately with an error (stopReason lost) = `true`: `err={"code":-32800,"message":"Request cancelled","data":{"error":"context canceled"}}`
- [pass] children gone after context cancel: `survivors=[]`
- [info] SDK sent session/cancel on ctx cancel = `false`
- [info] SDK sent $/cancel_request on ctx cancel = `true`
- [info] agent's prompt response after cancel (on the wire, dropped by the SDK) = `true`: `result={"stopReason":"cancelled"} error=`
- [pass] shutdown leaves no processes: `tree before=1 survivors=[] shutdownErr=<nil>`
- prompt error surfaced by SDK: `{"code":-32800,"message":"Request cancelled","data":{"error":"context canceled"}}`
- transcript: `results/transcripts/mock/caelis/prompt-ctx-cancel.jsonl`

### escalate-stubborn

agent ignores session/cancel, SIGTERM and stdin EOF; client escalates after a bounded grace; verify agent and both children gone

**coder** (PASS)

- [pass] both children running: `inherit=pid=3251947 ppid=3251941 pgid=3251796 comm=sleep detached=pid=3251948 ppid=3251941 pgid=3251948 comm=sleep`
- [info] process groups = `true`: `agent pgid=3251796 (harness pgid=3251796), inherit child pgid=3251796, detached child pgid=3251948`
- [info] tree snapshot before escalation = `true`: `[pid=3251941 ppid=3251827 pgid=3251796 comm=mockagent pid=3251947 ppid=3251941 pgid=3251796 comm=sleep pid=3251948 ppid=3251941 pgid=3251948 comm=sleep]`
- [pass] agent ignored cancel within grace: `no prompt response after 1s`
- [info] SDK-native stop removed the whole tree = `false`: `Shutdown took 1.512s err=coder: graceful exit timed out, killed pid 3251941: context deadline exceeded; survivors: [child(same pgid) child(own pgid)]`
- [pass] after harness tree kill: agent and both children gone: `actions=[kill(3251947, SIGKILL) err=<nil> kill(-3251948, SIGKILL) err=<nil> kill(3251948, SIGKILL) err=<nil>] left=[]`
- [pass] kill -0 fails for agent and both children
- [pass] cancel-to-verified-clean is bounded (< 6s): `2.533s`
- [pass] blocked Prompt call returned once the agent died: `err={"code":-32603,"message":"Internal error","data":{"error":"peer disconnected before response"}}`
- prompt error surfaced by SDK: `{"code":-32603,"message":"Internal error","data":{"error":"peer disconnected before response"}}`
- transcript: `results/transcripts/mock/coder/escalate-stubborn.jsonl`

**caelis** (PASS)

- [pass] both children running: `inherit=pid=3252127 ppid=3252121 pgid=3252121 comm=sleep detached=pid=3252128 ppid=3252121 pgid=3252128 comm=sleep`
- [info] process groups = `true`: `agent pgid=3252121 (harness pgid=3251796), inherit child pgid=3252121, detached child pgid=3252128`
- [info] tree snapshot before escalation = `true`: `[pid=3252121 ppid=3251827 pgid=3252121 comm=mockagent pid=3252127 ppid=3252121 pgid=3252121 comm=sleep pid=3252128 ppid=3252121 pgid=3252128 comm=sleep]`
- [pass] agent ignored cancel within grace: `no prompt response after 1s`
- [info] SDK-native stop removed the whole tree = `false`: `Shutdown took 1.514s err=context deadline exceeded; survivors: [child(own pgid)]`
- [pass] after harness tree kill: agent and both children gone: `actions=[kill(-3252128, SIGKILL) err=<nil> kill(3252128, SIGKILL) err=<nil>] left=[]`
- [pass] kill -0 fails for agent and both children
- [pass] cancel-to-verified-clean is bounded (< 6s): `2.535s`
- [pass] blocked Prompt call returned once the agent died: `err=acp: connection closed`
- prompt error surfaced by SDK: `acp: connection closed`
- transcript: `results/transcripts/mock/caelis/escalate-stubborn.jsonl`

## Process lifecycle per SDK

- `coder`: harness exec.Cmd (no process group, as in the SDK example) + Shutdown emulated as close stdin, wait, Process.Kill (direct child only)
- `caelis`: SDK stdio.Start (Setpgid) + ClientProcess.Shutdown (close stdin, wait, SIGKILL process group, wait for group empty) / ClientProcess.Close (immediate group SIGKILL)
