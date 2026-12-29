# Machine load in the dashboard — Design

Date: 2026-12-21. Decision: D-090 (proposed). Backend and UI by Claude Code
(D-081). Status: **proposed**, waiting for the owner's answers in §10.

## 1. Goal

The owner asked on 21 Dec to see each worker machine's **CPU, memory and
storage, live**, in the dashboard: "so we can see its usage by polling",
without the watching itself getting in the way of the work.

Today the dashboard knows a worker's core count and nothing else about its
machine. Before starting another agent, or when an agent is slow, the
owner has to SSH in and run `top` and `df`. Agents are the heavy load on a
worker (a Claude Code session holds about 500 MB on this VPS, and a build
or a test run inside one can take every core), so "is there room for one
more?" is a question the dashboard should answer.

## 2. What exists

- **`WorkerResources`** in the hello: `cpu_count` (`runtime.NumCPU()`),
  shown as "N cores" in Machine Facts and "N CPU" in the rail, and
  `memory_bytes`, which Machine Facts shows only when it's above zero.
  The worker leaves it at zero, so it never shows.
- **The Details tab's Machine Facts** section: ID, name, host name, OS,
  architecture, version. #221 (open) moves it onto `KeyValueList`.
- **Request and reply over the worker connection:** `FilesRequest` and
  `FilesReply`, `DiffRequest`, `ContextRequest`. The control plane asks,
  the worker answers with the same request id, and a timeout covers a
  worker that doesn't answer.
- **Latest numbers only, in memory** (D-053): usage is kept per worker
  while the control plane runs, never stored, served on the worker.
- **`useVisibleInterval`**: polls only while the browser tab is visible.
  The worker page already uses it every 5 s.
- **This VPS also runs Netdata and Vector** (D-052, D-070). They are the
  operator's tools for this one host, not the fleet's.

## 3. Rules this design keeps

- **Nothing is measured while nobody looks.** The worker reads its machine
  only when asked, and the dashboard asks only while the section is open
  on screen. A worker nobody is watching does no extra work and sends
  nothing.
- **Numbers only leave the machine** (D-053): no process names, command
  lines, paths, mount points or user names.
- **No table** (state-model rule): the last reading is held in memory, for
  4 seconds.
- **Protocol changes are additive**, behind a feature in the hello.
- **Nothing parses agent terminal output.**

## 4. The worker

On a `LoadRequest`, `ro-worker` reads, as its own user:

| Figure | Linux source | macOS source |
|---|---|---|
| CPU busy % (all cores) | `/proc/stat`, the change since the last reading | not in v1 (§9) |
| Load average 1, 5, 15 min | `/proc/loadavg` | `sysctl vm.loadavg` |
| Cores | `runtime.NumCPU()` | same |
| Memory total, available | `/proc/meminfo` `MemTotal`, `MemAvailable` | `hw.memsize`; available not in v1 |
| Swap total, used | `/proc/meminfo` `SwapTotal`, `SwapFree` | `vm.swapusage` |
| Storage total, free | `statfs` of the worker user's home | same |
| System disk, if different | `statfs("/")`, only when `/` is another device than the home | same |
| Machine uptime | `/proc/uptime` | `kern.boottime` |

- **CPU %** needs two readings. The worker keeps the last `/proc/stat`
  totals and the time it read them. If they are under 60 s old, the change
  since then is the answer. Otherwise it reads twice, 250 ms apart, so the
  first answer after a pause still has a number.
- **Cost:** four small files and one or two `statfs` calls, well under a
  millisecond. No process is started, nothing is installed, and no
  dependency is added (`golang.org/x/sys` is already in `go.mod`).
- **Free storage** is what the worker's user can write (`Bavail`), so a
  disk "full for users" reads as full even with root's reserve left.
- **Disks are labelled `home` and `system`,** never by path.
- **Hello:** the worker lists the feature `machine_load`. It also fills
  `WorkerResources.memory_bytes`, which has been zero until now.

## 5. Protocol

Additive, in `orchestrator/worker/v1`. PR 1 takes the next free field
numbers on the day it is built; this spec reserves none. Today they are
`ControlPlaneMessage` 22 and `WorkerMessage` 23. D-087's spec also needs a
`WorkerMessage` field: it proposed 22, which #217 has since taken for
`usage_reader_status`. If D-087 is built first, it takes 23 and this design
takes 24.

```proto
LoadRequest load_request = N;   // in ControlPlaneMessage.body
LoadReply load_reply = M;       // in WorkerMessage.body

message LoadRequest {
  string request_id = 1;
}

message LoadReply {
  string request_id = 1;
  int64 collected_at_unix_ms = 2;
  bool cpu_known = 3;              // false on macOS in v1
  float cpu_busy_pct = 4;          // 0–100, all cores together
  uint32 cpu_count = 5;
  float load_1 = 6;
  float load_5 = 7;
  float load_15 = 8;
  uint64 memory_total_bytes = 9;
  uint64 memory_available_bytes = 10;  // 0 when unknown (macOS in v1)
  uint64 swap_total_bytes = 11;
  uint64 swap_used_bytes = 12;
  repeated Disk disks = 13;        // at most 2
  uint64 uptime_seconds = 14;

  message Disk {
    string label = 1;              // "home" or "system"
    uint64 total_bytes = 2;
    uint64 free_bytes = 3;         // what the worker's user can write
  }
}
```

## 6. The control plane

- **`internal/controlplane/load`:** asks the worker and waits up to 3 s for
  the reply with the same request id.
- **One ask for many viewers.** A reply under 4 s old is served again
  without asking. Asks that arrive while one is in flight share it
  (singleflight). Two people on the page, or two browser tabs, still make
  one ask every 5 s.
- **Validation:** percentages are clamped to 0–100, at most two disks are
  kept, and the labels are checked against the two allowed.
- The last reply is held per connection and dropped when the connection
  goes. It is never stored or logged, and it writes no ledger event (it
  changes nothing).

## 7. API

`GET /api/v1/workers/{id}/load`, for the worker's owner, like the other
worker reads.

- **200** `WorkerLoad`, with the figures of §5 in snake case and
  `collected_at` as an ISO time.
- **409** `not_supported`: the worker predates `machine_load`.
- **409** `worker_offline`.
- **504** `worker_timeout`: no answer in 3 s.

The figures stay off `GET /api/v1/workers/{id}` and the fleet list, so
nothing polls them unless this section is open.

## 8. The dashboard

A **Machine Load** section in the Details tab, under Machine Facts:

```text
Machine Load                                    updated 2 s ago
CPU      ███████░░░░░░░░░░░░░  34%   4 cores · load 1.2 0.9 0.8   ▁▂▅▃▂
Memory   ████████████░░░░░░░░  61%   14.1 of 23.4 GB · swap 1.7 GB ▂▂▃▃▃
Storage  █████████████░░░░░░░  65%   69 GB free of 193 GB (home)
         up 148 days
```

- **Bars** use the plan-window bars' colour rule (`windowTone` in
  `lib/usage.ts`), so "red" means the same thing everywhere.
- **Storage** has one row per disk the worker reports: `(home)` always,
  and `(system)` under it when `/` is another device than the home. Each
  row has its own bar, figures and sparkline.
- **The small charts on the right (sparklines)** show the readings since
  the section opened, up to 5 minutes (60 points). They're kept in the
  browser only and gone when you leave.
- **Polling:** every 5 s, through `useVisibleInterval`, only while:
  - the Details tab is the selected tab;
  - the section is expanded (collapsing it stops polling);
  - the browser tab is visible;
  - the worker is online.

  Nothing else in the dashboard asks for load.
- **States:**
  - **Offline:** "Offline, no live figures", and no polling.
  - **Worker too old:** "Update this worker to see its load."
  - **Timeout:** "The worker didn't answer". The last figures stay, greyed,
    and the next poll tries again.
  - **macOS:** CPU % shows "not on macOS yet", and the load average still
    shows.
  - **Memory unknown** (`memory_available_bytes` is 0, as on macOS in v1):
    the Memory row shows the total and swap, with no bar, no percentage and
    no sparkline, and says "in use: not on macOS yet". A real machine never
    has 0 bytes available, so 0 can only mean unknown.
- **At 390 px** each row stacks: label and percentage, then the bar, then
  the detail.
- **Accessibility:** each bar is a `progressbar` with its value, as the
  plan-window bars are. A row with no bar (an unknown figure) has no
  `progressbar`.

## 9. Not in v1

- **Per-agent figures:** each terminal session's CPU and memory, summed
  over its process tree. ro knows each session's tmux pane PIDs, so it's
  feasible, and it answers "which agent is eating the RAM?". It is
  question 3.
- **A warning on the fleet card** when memory or storage is nearly full.
  That needs figures without the Details tab open, so it would be a
  periodic report, not this on-demand ask. It is question 4.
- **macOS CPU % and available memory:** they need Mach calls (`cgo`) or
  starting `vm_stat` and `top`. v1 shows what `sysctl` gives.
- **History beyond the open section:** a chart of the last day would need
  the worker to sample all the time, or a store. That is not this design.
- **GPU, network and per-disk I/O.**

## 10. Questions for the owner

1. **Where:**
   - (a) the Details tab, under Machine Facts (recommended: the machine's
     facts are already there, and Activity is the event feed);
   - (b) the Activity tab;
   - (c) both.
2. **How often:** every 5 s (recommended; the worker page already polls at
   5 s), 2 s, or 10 s.
3. **Per-agent CPU and memory** (§9):
   - (a) later, as its own design (recommended: it needs the session's
     process tree, and a rule for what counts as an agent's process);
   - (b) in v1.
4. **A warning on the fleet card** when memory or storage passes 90 %:
   - (a) later (recommended);
   - (b) in v1. That means a small report every minute from every worker,
     even when nobody is looking.
5. **macOS in v1** with load average, memory total, swap and storage, but
   no CPU % (recommended), or wait until macOS has it all.

## 11. Tasks

One PR per row, each with its tests. The order is contract and control
plane, then worker, then UI: an old worker never gets asked, because it
doesn't list the feature.

### PR 1: contract and control plane
- [ ] L1 Proto (§5): `buf breaking` clean, then `task generate`.
- [ ] L2 Gateway: route `LoadReply` by request id; `machine_load` in the
      feature negotiation.
- [ ] L3 `internal/controlplane/load`: ask, 3 s timeout, 4 s reuse,
      singleflight, validation. Tests for each, under `-race`.
- [ ] L4 `GET /api/v1/workers/{id}/load` in OpenAPI, `@ro/api-client` and
      the route. Tests for 200, the two 409s, 504 and another account's
      worker.

### PR 2: worker
- [ ] L5 `internal/worker/load`: the Linux readers, against fixture files
      (a `/proc` copy from this VPS and from a container); the CPU change
      and the 250 ms fallback; `statfs` of home and `/` with the
      same-device rule.
- [ ] L6 macOS: `sysctl` readers, CPU marked unknown. Build-tagged, with
      tests where they can run.
- [ ] L7 Daemon: answer `LoadRequest`; list `machine_load`; fill
      `memory_bytes`. An e2e test through the control plane.

### PR 3: dashboard
- [ ] L8 Machine Load section (§8) on #221's `KeyValueList`, with
      `windowTone` for the bars. The section is a controlled
      `CollapsibleSection` (`open`, `onOpenChange`), and the hook polls
      only under §8's four conditions.
- [ ] L9 Unit tests for the formatting, thresholds and states; the browser
      suite `test_worker_load_ui.py` for every state, collapse stopping the
      polls, and 390 px.
- [ ] L10 Docs: README's dashboard list; D-090 in `DECISIONS.md` as
      decided.
