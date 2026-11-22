# Worker problem reports — Design

Date: 2026-11-22. Decision: D-087 (proposed; D-085 is taken by #207, D-086
by U12). Backend and UI by Claude Code (D-081).
Status: **proposed**, waiting for the owner's answers in §10.

## 1. Goal

Production watches the control plane and the dashboard closely (D-070:
error tracking, heartbeats, metrics, traffic, app log). The workers are
blind spots. `ro-worker` logs only to its own machine's journal, so:

- a worker that keeps failing while staying connected (a run whose record
  cannot be written, a terminal that cannot attach, an update that fails
  every hour, a full disk) shows nothing in the dashboard;
- a worker that crashes and is restarted by systemd or launchd shows, at
  most, a short gap before it is back online;
- a worker that cannot connect (DNS, TLS, refused, a revoked credential)
  is just "offline", with no reason once it comes back.

The owner then learns about it by logging in to the machine and reading
`journalctl`. That is the fourth fear: **it is wedged and I cannot tell**.

This design makes each worker tell the control plane, and the owner, what
is going wrong on it: **in fixed words, with counts and times, never with
the machine's paths or the agent's data.**

## 2. What exists

- **The control plane's error reports** (`go/internal/platform/observability`,
  D-070): an slog handler reports every Error record to a Sentry-protocol
  endpoint, carrying the message (fixed text, the grouping key), the
  `error` text and an allowlist of ids (`ReportedAttr`). Secrets are masked
  (`logging.Redact`), 30 reports a minute at most.
- **Worker reports kept in memory** on the control plane and served on the
  worker's read model: `ProjectsReport` (D-035), `UsageReport` (D-053),
  `UpdateStatus` (D-056). Each one is sent after the welcome, resent when
  it changes, checked on arrival, kept after the worker disconnects, and
  forgotten with the worker. **No table.** This design copies that pattern.
- **Feature negotiation** in the hello and the welcome (`usage`,
  `update_control`, `context_slot`, …).
- **Worker logging:** `logging.New` (JSON or text to stderr; journald under
  systemd). About 67 Error and 64 Warn call sites under `internal/worker`.
  Many carry raw error text with paths (`open /home/…/.ro/…: permission
  denied`) and some use `err` where the rest use `error` as the key.
- **No `recover()` anywhere in the worker:** a panic in any goroutine ends
  the process; the service manager restarts it. `update.Startup` already
  counts starts of a newly installed version and rolls back after three.
- **Metrics:** the control plane exposes Prometheus metrics that Vector
  ships to Better Stack (`ro_workers_connected`, queue counters, …).

## 3. Rules this design keeps

- **Nothing parses agent terminal output** (D-002). Problems come from the
  worker's own log records and process state, never from a terminal.
- **What leaves the machine is an allowlist** (D-070, D-069). Never a
  path, file or folder name, prompt, terminal byte, diff, command line,
  environment, host name or user name. The raw error text stays in the
  local journal, where the owner can still read it.
- **Agent-neutral names.** `WorkerProblem`; an agent appears only as
  `agent_type`.
- **No table** until `state-model.md` approves one. None is needed (§6.1).
- **Protobuf changes are additive.**
- **Only what works is shown.** A worker without the feature shows "Update
  this worker to see its problems", never an empty "no problems".
- **Honesty.** "No problems in the last 24 hours" is said only by a worker
  that reports problems and has none; an offline worker's list says how
  old it is.

## 4. The worker

### 4.1 What counts as a problem

| Kind | Source | Example message (fixed text) |
|---|---|---|
| `log` | every Error record the worker logs | "cannot record an execution's end" |
| `unclean_stop` | the previous run of `ro-worker` ended without shutting down (§4.4) | "ro-worker stopped without shutting down" |
| `crash` | the previous run panicked; its panic was captured (§4.4) | "ro-worker crashed" |
| `connection` | dialling the control plane failed, recorded while offline (§4.5) | "cannot reach the control plane" |
| `rollback` | `update.Startup` rolled a release back | "this version failed to start three times; restored the previous ro-worker" |

Warnings are **not** problems in v1. Task P0 goes through the 64 Warn
sites and moves to Error the ones the owner must act on, so the rule stays
simple: Error means a problem.

### 4.2 What one problem carries

Problems are aggregated by **fingerprint** = hash(kind, component,
message, class). One entry per fingerprint:

| Field | What | Limit |
|---|---|---|
| `fingerprint` | hex, 16 chars | |
| `kind` | §4.1 | enum |
| `component` | the worker package that logged it: `connection`, `session`, `executor`, `update`, `files`, `usage`, `home`, `context_slot`, `daemon` | enum |
| `message` | the log record's message: fixed text in the code (P0 adds a test that forbids anything else) | 200 runes |
| `class` | what kind of error, from a fixed vocabulary (§4.3); `other` when unknown | enum |
| `exit_code` | when the error is a process exit, its code | int |
| `agent_type` | when the record names one | enum |
| `execution_id`, `terminal_session_id` | the latest one seen, when the record has it | ids |
| `count` | occurrences in the window | |
| `first_unix_ms`, `last_unix_ms` | | |
| `detail` | only for `crash`: the runtime's own panic text when it is one of the runtime's fixed messages ("runtime error: index out of range", "assignment to entry in nil map", "concurrent map writes"), plus the top function name in our code; otherwise empty | 200 runes |

**Not carried:** the error's text, any other log attribute, the tmux name
(it can contain a folder name), paths, host and user names.

### 4.3 The error class

The raw error is classified on the worker with `errors.Is` / `errors.As`,
into a fixed vocabulary the owner can read:

| Class | From | Shown as |
|---|---|---|
| `permission_denied` | `fs.ErrPermission`, EACCES, EPERM | Permission denied |
| `not_found` | `fs.ErrNotExist` | Not found |
| `disk_full` | ENOSPC, EDQUOT | Disk full |
| `read_only` | EROFS | Read-only file system |
| `too_many_files` | EMFILE, ENFILE | Too many open files |
| `out_of_memory` | ENOMEM | Out of memory |
| `timeout` | `context.DeadlineExceeded`, `net.Error.Timeout()` | Timed out |
| `canceled` | `context.Canceled` | Cancelled |
| `dns` | `*net.DNSError` | Name lookup failed |
| `tls` | `*tls.CertificateVerificationError`, x509 errors | TLS / certificate |
| `refused` | ECONNREFUSED | Connection refused |
| `reset` | ECONNRESET, EPIPE | Connection lost |
| `rejected` | the control plane's `WorkerRejected` | Refused by the control plane (+ its reason enum) |
| `exec_not_found` | `exec.ErrNotFound` | Program not found |
| `exited` | `*exec.ExitError` | Exited (+ `exit_code`) |
| `corrupt_state` | JSON syntax / unmarshal errors on the worker's own state files | Damaged state file |
| `other` | anything else | Error |

The vocabulary is in one Go file with a table test per class.

### 4.4 Crashes and unclean stops

- At start, the worker writes `running.json` in its state directory
  (version, pid, started_at), and refreshes `alive_at` every 5 minutes. A
  graceful shutdown (SIGTERM, SIGINT, `ro-worker` restart from the
  dashboard, self-update) removes it.
- `debug.SetCrashOutput` (Go 1.23+) sends a fatal panic's output to
  `crash.log` in the state directory as well as stderr.
- At the next start: `crash.log` present → a `crash` problem (§4.2
  `detail`); else `running.json` present → `unclean_stop` (crash without
  output, kill -9, OOM killer, power loss), with the previous version and
  `alive_at`. Both files are then removed. Neither file's content is sent
  beyond the fields in §4.2.
- `update.Startup`'s rollback records a `rollback` problem.

### 4.5 Problems while offline

The connection loop records `connection` problems (class `dns`, `tls`,
`refused`, `timeout`, `reset`, `rejected`) as it retries. They are
aggregated like the others, so two hours of retries are one entry with a
count, and they go out with the first snapshot after the worker is back.

### 4.6 The window, and where it lives

- The worker keeps the **last 24 hours**, at most **50 fingerprints**; when
  full, the entry with the oldest `last_unix_ms` goes. Counts saturate.
- Kept in `problems.json` (mode 0600) in the state directory, written at
  most once a minute and at shutdown, so a restart keeps the window.
- `RO_PROBLEM_REPORTS=off` stops sending (recording continues locally, so
  turning it on later shows the window). Default on.

### 4.7 Sending

A `ProblemReport` snapshot of the whole window, like `UsageReport`: after
each welcome that lists `problem_reports`, then at most once a minute when
it changed. Idempotent: the control plane replaces what it had. A burst of
errors therefore costs one frame a minute, whatever its size.

## 5. Protocol

Additive, in `orchestrator/worker/v1/worker.proto`:

```proto
// Worker problems (D-087). Sent only on a connection where the hello and
// the welcome both listed "problem_reports".
ProblemReport problem_report = 22;   // in WorkerMessage.body

message ProblemReport {
  int64 window_start_unix_ms = 1;   // the oldest time the window covers
  repeated WorkerProblem problems = 2;   // at most 50
  bool off = 3;                     // RO_PROBLEM_REPORTS=off: no problems sent
}

message WorkerProblem {
  string fingerprint = 1;
  Kind kind = 2;
  string component = 3;
  string message = 4;
  string class = 5;
  int32 exit_code = 6;
  string agent_type = 7;
  string execution_id = 8;
  string terminal_session_id = 9;
  uint32 count = 10;
  int64 first_unix_ms = 11;
  int64 last_unix_ms = 12;
  string detail = 13;
  enum Kind { KIND_UNSPECIFIED = 0; KIND_LOG = 1; KIND_UNCLEAN_STOP = 2;
              KIND_CRASH = 3; KIND_CONNECTION = 4; KIND_ROLLBACK = 5; }
}
```

`component` and `class` are strings, not enums, so a newer worker's new
class reaches an older control plane, which shows it as `other`.

## 6. The control plane

### 6.1 Held in memory, not stored

`internal/controlplane/problems` keeps each worker's latest
`ProblemReport`, like `usage`: checked on arrival (caps from §4.2; unknown
`component` or `class` → `other`; ids must match their prefix or are
dropped; times in the future are clamped; messages cut at 200 runes and
masked with `logging.Redact`), kept after the worker disconnects, replaced
by the next report, forgotten when the worker is removed.

After a control-plane restart the list is empty **until the worker's next
welcome**, when the worker resends its 24-hour window from
`problems.json`. So no table is needed: the worker is the source of truth
for its own recent problems. (A connected worker's problems are back
within seconds of a restart; an offline worker's come back when it does.)

### 6.2 API

`Worker.problems` on `GET /api/v1/workers` and `GET /api/v1/workers/{id}`:

```yaml
problems:
  oneOf: [ { $ref: WorkerProblems }, { type: "null" } ]
  description: null until the worker has sent a report since the control
    plane started, or when it does not list problem_reports.
WorkerProblems:
  received_at: date-time
  window_start: date-time
  off: boolean
  entries: [ WorkerProblem ]   # newest last_seen first
WorkerProblem:
  fingerprint, kind, component, message, class, exit_code, agent_type,
  execution_id, terminal_session_id, count, first_seen, last_seen, detail
```

`capabilities.features` already tells the dashboard whether the worker
lists `problem_reports`.

### 6.3 Metrics

`ro_worker_problems_total{kind, component, class}`: increased by each
fingerprint's count growth between reports (a count that went down, after
the window moved, adds nothing). Labels are enums only: no worker, account
or message. Better Stack alerts can then fire on, for example,
`increase(ro_worker_problems_total{kind=~"crash|unclean_stop"}[15m]) > 0`.

### 6.4 Error tracking (owner's choice, §10 Q1)

When on, the control plane sends each **new** fingerprint to its error
tracker as one report, and again at most once an hour while its count
grows: service `ro-worker`, release = the worker's version, message =
the problem's message (the grouping key), tags `kind`, `component`,
`class`, context with `worker_id` and the ids. It shares the control
plane's 30-a-minute budget.

## 7. The dashboard

- **Worker card:** an amber chip "3 problems" when the worker has entries
  last seen in the past 24 hours; red when one of them is `crash`,
  `unclean_stop` or `rollback`. It links to the Problems section. No chip
  without problems; no chip for a worker without the feature.
- **Workspace rail and Details tab, "Problems" section:** newest first.
  Each entry: the message; the class in words ("Permission denied"); "×12,
  last at 14:05, first at 09:12" (`lib/time.ts`); the component; a link
  to the run when it has an `execution_id`. An offline worker's list says
  "as of 2h ago". Empty: "No problems in the last 24 hours". Without the
  feature: "Update this worker to see its problems". With
  `RO_PROBLEM_REPORTS=off`: "Problem reports are off on this machine".
- **What to do:** each entry ends with "Details are in the worker's log:
  `journalctl --user -u ro-worker`" (or the macOS equivalent), with a
  copy button: the raw error stays there.
- **Top bar:** not in v1. The spec's later items list a top-bar alerts
  bell; problems feed it when it is built.

## 8. What leaves the machine, in one table

| Sent | Never sent |
|---|---|
| fixed message text from the code | error text, paths, file and folder names |
| kind, component, class (enums) | host, user, environment, command lines |
| exit code; the runtime's own panic phrase and a function name | panic values our code built; stack frames' arguments |
| execution, terminal session and agent ids or types | tmux names, prompts, terminal bytes, diffs |
| counts and times | anything from an agent |

## 9. Not in v1

- Warnings as problems (P0 promotes the ones that matter instead).
- History beyond 24 hours; clearing problems from the dashboard (they age
  out).
- A top-bar alert, email or push for a worker problem (Better Stack's
  metric alert covers the operator).
- Problems from inside agents (an agent's own errors are its output).
- Problems of supervised runs as runs (they already end with a status and
  reason); a run's infrastructure failures (cannot record, cannot clean up)
  are problems.

## 10. Questions for the owner

1. **Send worker problems to Better Stack's error tracking?**
   (a) all workers (recommended: the content is fixed text from our own
   code, and §8 holds); (b) only the operator's own account's workers;
   (c) off: the dashboard and the metric only. With open sign-up, (a)
   means other people's workers' problem messages reach your Better
   Stack, which the install guide would then say.
2. **Crash capture with `SetCrashOutput`** and the runtime-phrase
   `detail`: yes (recommended) or `crash` without detail.
3. **Window and size:** 24 hours and 50 fingerprints (recommended), or
   other numbers.
4. **Default on** with `RO_PROBLEM_REPORTS=off` to opt out (recommended),
   or default off.

## 11. Tasks

One PR per row; each has its tests. Order: the contract and the control
plane first (an old worker never sends the frame), then the worker, then
the UI.

### PR 1 — contract and control plane
- [ ] P1 Proto (§5), `buf breaking` clean; `task generate`.
- [ ] P2 `internal/controlplane/problems`: validation, store, forget on
      removal; table tests for every cap and the unknown-enum rule.
- [ ] P3 Gateway: list `problem_reports` in the welcome; route the frame.
- [ ] P4 OpenAPI `Worker.problems` (§6.2); `@ro/api-client` regenerated.
- [ ] P5 Metric `ro_worker_problems_total` with count-delta tests,
      including a count that goes down and a control-plane restart.
- [ ] P6 Error-tracker forwarding behind `RO_WORKER_PROBLEMS_TO_ERRORS`
      (per Q1), once per new fingerprint, then hourly; budget shared.

### PR 2 — worker
- [ ] P0 Logging hygiene: `err` → `error` everywhere; a test (go/ast over
      `internal/worker` and `cmd/ro-worker`) that every Error/Warn message
      is a string literal; a `component` on each package's logger; promote
      the Warn sites the owner must act on.
- [ ] P7 `internal/worker/problems`: an slog handler that records Error
      records (fingerprint, class, ids), the 24-hour window and 50 cap,
      `problems.json`; class table tests (§4.3), including wrapped errors.
- [ ] P8 Crashes and unclean stops (§4.4): `running.json`,
      `SetCrashOutput`, next-start detection, the runtime-phrase filter;
      tests with a fake state directory, and one real crash in a child
      process.
- [ ] P9 Connection problems while offline (§4.5), and `rollback` from
      `update.Startup`.
- [ ] P10 Sending (§4.7): after the welcome, then at most once a minute;
      `RO_PROBLEM_REPORTS=off`; race-clean.

### PR 3 — dashboard
- [ ] P11 Card chip; rail and Details "Problems" section (§7); the
      no-feature, off and offline states.
- [ ] P12 Browser test: a mocked worker with each kind; the chip colours;
      the section's states; 390 px with no sideways scroll.

### Docs (to `main` with each PR's merge)
- [ ] `docs/install.md` and the in-app guide: what a worker reports and
      `RO_PROBLEM_REPORTS=off`.
- [ ] `infra/monitoring/betterstack/README.md`: the metric, the suggested
      alert, and (per Q1) worker problems in error tracking.
- [ ] `state-model.md`: a note that worker problems are held in memory
      and resent by the worker (no table).

### Release
PR 2 changes what workers download, so it ships in the next worker
release (automatic once #207 is merged, D-085). Until a worker updates it
shows "Update this worker to see its problems".
