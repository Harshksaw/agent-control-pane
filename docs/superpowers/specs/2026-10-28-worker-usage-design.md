# AI usage on every worker — Design

Date: 2026-10-28. Decision: D-053. Backend and UI by Claude Code (D-037).
Status: built (U1–U6). The owner chose, on 28 Oct: CodeBurn optional and
detected, the latest numbers only (no history), per worker and agent.

## 1. Goal

The owner runs Claude Code, Codex and OpenCode on several machines and
wants to see, per machine and per agent:

1. **Today's usage:** tokens (input, output, cache read, cache write),
   calls, sessions, cache hit rate, and the API-equivalent cost.
2. **Plan limits:** how much of each plan window is used (Claude's and
   Codex's 5-hour and weekly windows) and when it resets.

So that before starting another agent they know which machine and which
plan still has room.

## 2. What exists

- D-052: CodeBurn 0.9.27 on this VPS only, for the operator, fed into
  Netdata. Its `codeburn-statsd` shows the two commands this design uses:
  `codeburn report -p today --provider <p> --format json` and
  `codeburn quota --format json`.
- `ProjectsReport` (D-035): a worker report the control plane keeps in
  memory per worker (`terminals.Commands.projects`) and serves on
  `GET /api/v1/workers/{id}`. This design copies that pattern.
- Feature negotiation in the hello and the welcome (`parallel_terminals`,
  `file_browser`).
- Agent adapters with `exec.LookPath` detection (`internal/worker/agents`).

## 3. Rules this design keeps

- **Nothing parses agent terminal output.** CodeBurn reads the files the
  agents write themselves (Claude Code's and Codex's session logs,
  OpenCode's database). The worker reads CodeBurn's JSON only.
- **Numbers only leave the machine.** The worker copies an allow-list of
  fields out of CodeBurn's JSON. Project names and paths, session names,
  model lists and activities are never sent (CodeBurn's report has them).
  Quota labels are short strings CodeBurn writes ("5-hour", "Weekly").
- **No table** (state-model.md unchanged): the control plane keeps each
  worker's latest report in memory. A control-plane restart forgets it until
  the next report.
- **Additive protobuf** only.
- **Agent-neutral names.** Usage is keyed by our `agent_type`. CodeBurn is
  named once, as the `reader`, so a later reader of our own (§5) fits the
  same messages.
- **CodeBurn is optional.** A worker without it works as today and says so.

## 4. Design

### 4.1 Protocol (additive, `orchestrator.worker.v1`)

Feature `usage`, in the hello and the welcome. A worker sends
`UsageReport` only on a connection where both list it.

```proto
// WorkerMessage
UsageReport usage_report = 17;  // 16 is UpdateStatus (D-056)

// The worker's latest AI usage, read by `reader` (D-053). Sent after each
// welcome that lists "usage" and then every five minutes.
message UsageReport {
  Status status = 1;
  // "codeburn" in v1.
  string reader = 2;
  string reader_version = 3;
  // When the worker finished reading.
  int64 collected_unix_ms = 4;
  // The worker's local date the "today" figures cover, YYYY-MM-DD.
  string day = 5;
  repeated AgentUsage agents = 6;
  // Why status is not OK, for the owner: short, no paths.
  string detail = 7;

  enum Status {
    STATUS_UNSPECIFIED = 0;
    STATUS_OK = 1;
    // No reader on the worker's PATH.
    STATUS_NOT_INSTALLED = 2;
    // The reader ran and failed, timed out or wrote JSON we can't use.
    STATUS_FAILED = 3;
    // A reader version this worker doesn't know how to read.
    STATUS_UNSUPPORTED = 4;
    // Switched off with RO_USAGE=off.
    STATUS_OFF = 5;
  }

  message AgentUsage {
    // One of the worker's agent_type values: claude-code, codex, opencode.
    string agent_type = 1;
    // Absent when the reader had nothing for this agent today.
    Today today = 2;
    // The plan's name as the reader gives it ("Pro", "Plus"); may be empty.
    string plan = 3;
    repeated QuotaWindow quota = 4;
    // The reader could not read this agent's limits (logged out, the
    // provider refused, RO_USAGE_QUOTA=off). Today's figures still count.
    bool quota_unavailable = 5;
  }

  message Today {
    double cost_usd = 1;
    uint64 calls = 2;
    uint32 sessions = 3;
    uint64 input_tokens = 4;
    uint64 output_tokens = 5;
    uint64 cache_read_tokens = 6;
    uint64 cache_write_tokens = 7;
    double cache_hit_pct = 8;
  }

  message QuotaWindow {
    // At most 64 characters, sanitized like file names (D-047).
    string label = 1;
    // 0 to 100.
    double used_pct = 2;
    // 0 when the reader gives no reset time.
    int64 resets_at_unix_ms = 3;
  }
}
```

A report is under 2 KiB: at most 8 agents and 8 windows each. It goes on
the data queue; it is never urgent.

### 4.2 The worker

New package `internal/worker/usage`.

- **Detection.** `exec.LookPath("codeburn")` before every read, so
  installing CodeBurn needs no worker restart. Then `codeburn --version`.
  Supported: `0.9.x`. Any other version is `STATUS_UNSUPPORTED` with the
  version in `reader_version`; the dashboard says which version to install.
- **When.** 30 s after each welcome, then every 5 minutes. One read at a
  time per worker process; a tick that finds a read still running is
  skipped. Results are cached for the next connection: a reconnect sends
  the last report at once, then reads again on schedule.
- **What it runs**, as the worker's own user (the one that runs the agents,
  `ro-agent` after `install.sh` as root), with the worker's environment:
  - for each installed agent adapter, `codeburn report -p today
    --provider <p> --format json`, with `claude-code` → `claude`,
    `codex` → `codex`, `opencode` → `opencode`;
  - `codeburn quota --format json`, unless `RO_USAGE_QUOTA=off`. Only the
    providers `claude` and `codex` are kept (mapped back to `claude-code`
    and `codex`); CodeBurn's other providers are dropped.
- **Limits.** Each command: 60 s, its own process group, killed on
  timeout; stdout capped at 4 MiB (the report has per-project and per-model
  arrays we throw away); stderr kept only to log its first line, and that
  line is never sent. Run with `nice 10`.
- **Reading.** Decode into structs that hold only the allow-listed fields
  (`overview.cost`, `calls`, `sessions`, `cacheHitPercent`,
  `tokens.{input,output,cacheRead,cacheWrite}`; quota's `id`, `available`,
  `plan`, `windows[].{label,usedPct,resetsAt}`). Drop a number that is
  negative, NaN or infinite; clamp `used_pct` to 0–100; sanitize and cap
  `label` and `plan`. A provider whose report fails is left out; the
  report still succeeds if any provider was read. All fail → `FAILED`.
- **`day`** is the worker's local date at the start of the read (CodeBurn's
  "today" is local).
- **Switches.** `RO_USAGE=off` sends `STATUS_OFF` and runs nothing.
  `RO_USAGE_QUOTA=off` skips `codeburn quota`.
- **Never** run `codeburn share`, `devices`, `sync`, `web` or any command
  but the three above. Never under `RO_RUNS_DIR` or as `ro-run`: supervised
  runs don't count here (D-052's rule stands for Run Control).

What CodeBurn does that the owner should know (in the install guide):
`codeburn quota` reads the agent's own login on that machine and asks the
provider for the plan's usage; `codeburn report` may fetch model prices.
Both run as the user that already holds those logins, and nothing they
read leaves the machine except the numbers in §4.1.

### 4.3 Control plane

- The gateway routes `UsageReport` (feature `usage` negotiated) to a new
  `controlplane/usage` store: `map[workerID]Report`, guarded by a mutex.
- **Validation:** `agent_type` must be one the worker listed in its
  capabilities; an unknown one is dropped. The §4.1 caps hold, numbers
  are finite and non-negative, `used_pct` ≤ 100. A report that fails as a
  whole is dropped and counted in a log line (worker id, reason); its
  content is never logged.
- **Kept after disconnect**, until it is replaced or the control plane
  restarts: plan limits matter most when choosing which machine to use, and
  `collected_at` says how old the numbers are. A worker that is removed
  loses its report.
- No database, no metrics export in v1.

### 4.4 API

`Worker.usage` on both `GET /api/v1/workers` (the cards need it) and
`GET /api/v1/workers/{id}`. `null` when the worker never sent a report
since the control plane started, or predates the feature.

```yaml
WorkerUsage:
  type: object
  required: [status, collected_at, agents]
  properties:
    status: { type: string, enum: [ok, not_installed, failed, unsupported, off] }
    reader: { type: string }               # "codeburn"
    reader_version: { type: [string, "null"] }
    collected_at: { type: string, format: date-time }
    day: { type: [string, "null"], format: date }
    detail: { type: [string, "null"] }
    agents:
      type: array
      items:
        type: object
        required: [agent_type, quota, quota_unavailable]
        properties:
          agent_type: { type: string }
          plan: { type: [string, "null"] }
          today:
            oneOf:
              - $ref: "#/components/schemas/AgentUsageToday"
              - type: "null"
          quota:
            type: array
            items:
              type: object
              required: [label, used_pct]
              properties:
                label: { type: string }
                used_pct: { type: number, minimum: 0, maximum: 100 }
                resets_at: { type: [string, "null"], format: date-time }
          quota_unavailable: { type: boolean }
```

`AgentUsageToday` carries the eight `Today` fields, snake_case, with token
counts as integers and `cost_usd` as a number. Only the worker's owner sees
it, like the rest of `Worker`.

### 4.5 Browser

- **Worker card (fleet page):** one line per agent: its icon, today's cost
  and total tokens, and a thin bar per quota window ("5h 77%",
  "week 11%"), amber at 75% and red at 90%, with the reset time on hover.
  An age stamp ("3 min ago") when `collected_at` is over 10 minutes old or
  the worker is offline.
- **Fleet header:** today's cost summed across workers that report `ok` for
  the same `day`, labelled "API-equivalent cost today".
- **Worker page:** a Usage section with the full figures per agent.
- **States:** `not_installed` → "Usage needs CodeBurn on this machine" and
  the command `npm install -g codeburn@0.9.27`, run as the worker's user;
  `unsupported` → the version found and the one to install; `failed` →
  `detail` and the age of the last good numbers; `off` → nothing but
  "Usage off"; `null` → nothing.
- Vitest for formatting and thresholds; a Playwright suite
  `tests/test_worker_usage_ui.py` with mocked API answers for every state.

### 4.6 Install

`ro-worker ui` (the installer menu) gets one optional step after agents:
"Show AI usage in the dashboard (installs CodeBurn with npm)". Shown only
when `npm` is on the worker user's PATH; it runs
`npm install -g codeburn@0.9.27` as that user. `install.sh` itself never
installs Node or CodeBurn.

### 4.7 Failure cases

| Case | Result |
|---|---|
| No `codeburn` | `not_installed`; nothing runs |
| Version not 0.9.x | `unsupported` |
| A provider's report fails | that agent left out; others reported |
| All reports fail, or bad JSON | `failed`, `detail` "report failed" / "unreadable output" |
| Quota fails (logged out, provider down) | `quota_unavailable: true` per agent; today's figures kept |
| A read takes over 60 s | killed with its group; `failed`, `detail` "timed out" |
| Output over 4 MiB | `failed`, `detail` "output too large" |
| Worker offline | last report kept, shown with its age |
| Control plane restarts | `usage: null` until the next report (≤ 5 min after reconnect) |

## 5. Out of scope for v1

- History and charts over days (would need a table, approved in
  state-model.md first).
- Usage per terminal session (matching CodeBurn's sessions to
  `TerminalSession`s).
- Usage of supervised runs; spending limits or alerts (D-025 rules out
  promising hard token or spending limits).
- Our own Go reader without Node. The protocol already names the reader.
- Gemini, Copilot and other providers CodeBurn knows but we don't run.

## 6. Tasks

One PR each, in this order:

- [x] U1 Protocol: §4.1's messages, field 17 (16 went to `UpdateStatus`), the `usage` feature;
      `task generate`; `buf breaking` clean.
- [x] U2 Worker: `internal/worker/usage` (detection, schedule, the three
      commands, limits, allow-list decoding, switches, cache across
      reconnects); the hello lists `usage`. Tests, under race, with a fake
      `codeburn` script on `PATH` that prints recorded 0.9.27 JSON
      (including a report with projects and paths, asserted absent from
      the message): missing, wrong version, one provider failing, all
      failing, quota failing, a hang (killed at the timeout, no leftover
      process), oversized output, NaN and negative numbers, a long label
      with control characters, `RO_USAGE=off`, `RO_USAGE_QUOTA=off`, a tick
      during a running read.
- [x] U3 Control plane and API: the gateway route, `controlplane/usage`,
      validation, `Worker.usage` in OpenAPI on list and get,
      `@ro/api-client` regenerated. Tests: an unknown agent dropped, caps,
      kept after disconnect, removed with the worker, another owner can't
      see it.
- [x] U4 Web: §4.5, with its vitest and Playwright suite.
- [x] U5 Installer step (§4.6, in `scripts/install.sh`, which draws the menus through `ro-worker ui confirm`) and the install guide's note on what
      CodeBurn reads.
- [x] U6 E2E (`go/internal/e2e`): a real worker with the fake `codeburn`
      reaches `GET /api/v1/workers` with `status: ok` and the figures.
