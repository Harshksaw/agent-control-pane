import type { ApprovalRequest, Run, RunEvent } from "@ro/api-client";
import { parseDiff } from "react-diff-view";
import { describe, expect, it } from "vitest";

import {
  approvalAnswer,
  countdown,
  diffErrorText,
  diffFileHead,
  diffSummaryText,
  foldHead,
  foldTail,
  formatDuration,
  formatLimit,
  formatLimitShort,
  isUtf8,
  repoName,
  reportedCost,
  runDurationMs,
  stopReasonText,
  timelineItems,
  tokensText,
  tooLateIds,
  verdictOf,
  wallClock,
  withGitHeaders,
} from "./run-review";

type Exec = NonNullable<Run["execution"]>;

const exec = (over: Partial<Exec> = {}): Exec => ({
  id: "exec_1",
  attempt: 1,
  state: "ended",
  isolation: "run_user",
  dispatched_at: "2026-11-03T09:12:00Z",
  accepted_at: "2026-11-03T09:12:01Z",
  ended_at: "2026-11-03T09:16:13Z",
  worktree_path: "/var/lib/ro/runs/exec_1/clone",
  branch: "ro/exec_1",
  outcome: "succeeded",
  stop_reason: "completed",
  termination: "verified",
  leftover_pids: [],
  usage: null,
  diff: null,
  received_late: false,
  integrity_errors: 0,
  last_seq: 7,
  reachability: null,
  ...over,
});

const run = (over: Partial<Run> = {}): Run => ({
  id: "arun_1",
  worker_id: "worker_1",
  agent_type: "claude-code",
  task: "Fix the failing date test.",
  repo_path: "/home/ana/projects/web",
  base_ref: "main",
  policy: "ask",
  wall_clock_seconds: 1800,
  token_limit: null,
  state: "ended",
  outcome: "succeeded",
  stop_reason: "completed",
  created_at: "2026-11-03T09:12:00Z",
  cancel_requested: false,
  cancel_requested_at: null,
  ended_at: "2026-11-03T09:16:13Z",
  isolation: null,
  execution: exec(),
  ...over,
});

const ev = (
  kind: RunEvent["kind"],
  data: Record<string, unknown> = {},
  over: Partial<RunEvent> = {},
): RunEvent => ({
  id: `evt_${Math.random().toString(36).slice(2)}`,
  kind,
  type: `execution.${kind}`,
  seq: 1,
  occurred_at: "2026-11-03T09:13:00Z",
  gap: null,
  data,
  ...over,
});

describe("verdictOf", () => {
  it("names every outcome with a word", () => {
    expect(verdictOf(run()).word).toBe("Succeeded");
    expect(verdictOf(run({ outcome: "failed" })).word).toBe("Failed");
    expect(verdictOf(run({ outcome: "cancelled" })).word).toBe("Cancelled");
    expect(verdictOf(run({ outcome: "limit_reached" })).word).toBe("Limit reached");
    expect(verdictOf(run({ outcome: "lost" })).word).toBe("Lost");
  });

  it("names the state while the run goes on", () => {
    expect(verdictOf(run({ state: "queued", outcome: null })).word).toBe("Queued");
    expect(verdictOf(run({ state: "running", outcome: null })).key).toBe("running");
    expect(verdictOf(run({ state: "stopping", outcome: null })).tone).toBe("active");
  });
});

describe("stopReasonText", () => {
  const ended = (
    stop_reason: Run["stop_reason"],
    outcome: Run["outcome"],
    over: Partial<Run> = {},
  ) => stopReasonText(run({ stop_reason, outcome, ...over }));

  it("maps every stop reason to plain words", () => {
    expect(ended("completed", "succeeded")).toBe("Finished on its own");
    expect(ended("agent_failed", "failed")).toBe("The agent stopped with an error");
    expect(ended("refused", "failed")).toBe("The worker refused to start it; nothing ran");
    expect(ended("worker_restarted", "failed")).toBe("Stopped: the worker restarted");
    expect(ended("worker_shutdown", "failed")).toBe("Stopped: the worker shut down");
    expect(ended("worker_shutdown", "cancelled")).toBe("Cancelled: the worker shut down");
    expect(ended("cancel_requested", "cancelled")).toBe("Cancelled by you");
    expect(ended("wall_clock", "limit_reached")).toBe("Stopped: the 30-minute limit");
    expect(ended("wall_clock", "limit_reached", { wall_clock_seconds: 3600 })).toBe(
      "Stopped: the 1-hour limit",
    );
    expect(ended("token_limit", "limit_reached", { token_limit: 200_000 })).toBe(
      "Stopped: the 200K-token limit",
    );
    expect(ended("unreachable", "lost")).toBe("Lost: the worker went silent; not verified stopped");
  });

  it("says when the stop was not verified", () => {
    expect(
      ended("cancel_requested", "cancelled", {
        execution: exec({ termination: "unverified", leftover_pids: [42] }),
      }),
    ).toBe("Cancelled by you; not verified stopped");
    // Lost already says so.
    expect(ended("unreachable", "lost", { execution: exec({ termination: "unverified" }) })).toBe(
      "Lost: the worker went silent; not verified stopped",
    );
  });

  it("describes an active run", () => {
    expect(stopReasonText(run({ state: "queued", outcome: null, stop_reason: null }))).toMatch(
      /Waiting/,
    );
    expect(stopReasonText(run({ state: "stopping", outcome: null, stop_reason: null }))).toMatch(
      /^Stopping/,
    );
  });
});

describe("durations", () => {
  it("formats", () => {
    expect(formatDuration(0)).toBe("0s");
    expect(formatDuration(45_400)).toBe("45s");
    expect(formatDuration(252_000)).toBe("4m 12s");
    expect(formatDuration(3_780_000)).toBe("1h 03m");
    expect(formatDuration(-5)).toBe("0s");
  });

  it("formats limits", () => {
    expect(formatLimit(1800)).toBe("30-minute");
    expect(formatLimit(7200)).toBe("2-hour");
    expect(formatLimit(90)).toBe("90-second");
    expect(formatLimitShort(1800)).toBe("30m");
    expect(formatLimitShort(3600)).toBe("1h");
    expect(formatLimitShort(5400)).toBe("1h 30m");
    expect(formatLimitShort(90)).toBe("1m 30s");
  });

  it("measures from the execution's start to its end, or now", () => {
    expect(formatDuration(runDurationMs(run(), 0))).toBe("4m 12s");
    const active = run({ state: "running", ended_at: null, execution: exec({ ended_at: null }) });
    expect(runDurationMs(active, Date.parse("2026-11-03T09:13:04Z"))).toBe(63_000);
  });

  it("measures a run that never started from its creation", () => {
    const refused = run({
      ended_at: "2026-11-03T09:12:02Z",
      execution: exec({ accepted_at: null, ended_at: "2026-11-03T09:12:02Z" }),
    });
    expect(runDurationMs(refused, 0)).toBe(2000);
  });

  it("gives wall clock used out of the limit", () => {
    const w = wallClock(run(), 0);
    expect(w.text).toBe("4m 12s of 30m");
    expect(w.pct).toBe(14);
    const over = wallClock(run({ wall_clock_seconds: 60 }), 0);
    expect(over.pct).toBe(100);
  });
});

describe("cost", () => {
  it("says tokens, or not reported", () => {
    expect(tokensText(null)).toBe("not reported");
    expect(tokensText({ input_tokens: 12_300, output_tokens: 3_100 })).toBe("12K in · 3.1K out");
  });

  it("reads the last reported cost", () => {
    expect(reportedCost([])).toBeNull();
    expect(
      reportedCost([
        ev("usage_reported", { cost_micros: 100_000, currency: "USD" }),
        ev("usage_reported", { cost_micros: 420_000, currency: "USD" }),
      ]),
    ).toBe("$0.42");
    expect(reportedCost([ev("usage_reported", { cost_micros: 0 })])).toBeNull();
  });

  it("names the repository folder", () => {
    expect(repoName("/home/ana/projects/web")).toBe("web");
    expect(repoName("/home/ana/projects/web/")).toBe("web");
  });
});

describe("approvals", () => {
  const appr = (over: Partial<ApprovalRequest> = {}): ApprovalRequest => ({
    id: "appr_1",
    execution_id: "exec_1",
    title: "npm test",
    kind: "execute",
    paths: [],
    asked_at: "2026-11-03T09:14:02Z",
    expires_at: "2026-11-03T09:44:02Z",
    outcome: null,
    decided_by: null,
    decided_at: null,
    ...over,
  });

  it("names the answer and who gave it", () => {
    const none = new Set<string>();
    expect(approvalAnswer(appr(), none)).toEqual({ word: null, by: null, tooLate: false });
    expect(
      approvalAnswer(
        appr({ outcome: "allowed", decided_by: { kind: "account", account_id: "acct_1" } }),
        none,
      ),
    ).toMatchObject({ word: "Allowed once", by: "you" });
    expect(
      approvalAnswer(
        appr({ outcome: "denied", decided_by: { kind: "policy", account_id: null } }),
        none,
      ),
    ).toMatchObject({ word: "Denied", by: "the policy" });
    expect(approvalAnswer(appr({ outcome: "expired" }), none).word).toBe("Expired");
    expect(approvalAnswer(appr({ outcome: "cancelled" }), none).word).toBe("Cancelled");
  });

  it("marks an expired request answered too late", () => {
    const late = tooLateIds([
      ev("approval_answered", { approval_request_id: "appr_1", outcome: "too_late" }),
    ]);
    expect(approvalAnswer(appr({ outcome: "expired" }), late)).toMatchObject({
      word: "Too late",
      tooLate: true,
    });
  });

  it("counts down to the expiry", () => {
    const at = Date.parse("2026-11-03T09:44:02Z");
    expect(countdown("2026-11-03T09:44:02Z", at - 1_781_000)).toBe("29:41");
    expect(countdown("2026-11-03T09:44:02Z", at - 3_725_000)).toBe("1:02:05");
    expect(countdown("2026-11-03T09:44:02Z", at)).toBeNull();
    expect(countdown("2026-11-03T09:44:02Z", at + 5000)).toBeNull();
  });
});

describe("timelineItems", () => {
  it("joins a tool call's start and finish, with how long it took", () => {
    const items = timelineItems(
      [
        ev(
          "tool_call_started",
          { tool_call_id: "t1", title: "npm test", kind: "execute", paths: [] },
          { occurred_at: "2026-11-03T09:13:00Z" },
        ),
        ev("tool_call_started", {
          tool_call_id: "t1",
          title: "npm test",
          kind: "execute",
          status: "in_progress",
        }),
        ev(
          "tool_call_finished",
          { tool_call_id: "t1", title: "npm test", kind: "execute", status: "completed" },
          { occurred_at: "2026-11-03T09:13:04Z" },
        ),
      ],
      run(),
    );
    expect(items).toHaveLength(1);
    expect(items[0]?.title).toBe("npm test");
    expect(items[0]?.detail).toBe("execute · done · took 4s");
  });

  it("keeps a call that never finished", () => {
    const items = timelineItems(
      [
        ev("tool_call_started", {
          tool_call_id: "t2",
          title: "Edit a.ts",
          kind: "edit",
          paths: ["a.ts"],
        }),
      ],
      run(),
    );
    expect(items[0]?.detail).toBe("edit · a.ts · started, no finish recorded");
  });

  it("shows a gap's range and an unknown kind's type", () => {
    const items = timelineItems(
      [
        ev("gap", {}, { gap: { from: 14, to: 19 }, type: "execution.events_dropped" }),
        ev("gap", {}, { gap: { from: 3, to: 3 } }),
        ev("unknown", {}, { type: "execution.other_reported" }),
      ],
      run(),
    );
    expect(items[0]?.title).toBe("Events 14–19 were dropped by the worker");
    expect(items[1]?.title).toBe("Event 3 was dropped by the worker");
    expect(items[2]?.title).toBe("An event this page does not know: execution.other_reported");
  });

  it("names approvals, limits, cancels and the end", () => {
    const items = timelineItems(
      [
        ev("approval_asked", {
          approval_request_id: "a1",
          title: "rm -rf dist",
          kind: "delete",
          paths: ["dist"],
        }),
        ev(
          "approval_decision_requested",
          { approval_request_id: "a1", decision: "deny" },
          { seq: null },
        ),
        ev("approval_answered", {
          approval_request_id: "a1",
          outcome: "denied",
          decided_by: "acct_1",
        }),
        ev("approval_answered", {
          approval_request_id: "a1",
          outcome: "too_late",
          decided_by: "acct_1",
        }),
        ev("limit_reached", { reason: "wall_clock" }),
        ev("cancel_requested", {}, { seq: null }),
        ev(
          "ended",
          { outcome: "limit_reached", stop_reason: "wall_clock", termination: "verified" },
          { seq: null },
        ),
      ],
      run(),
    );
    expect(items.map((i) => i.title)).toEqual([
      "Asked permission: rm -rf dist",
      "You answered Deny: rm -rf dist",
      "Denied by you: rm -rf dist",
      "Too late: rm -rf dist",
      "Reached a limit",
      "You asked it to stop",
      "Ended: Limit reached",
    ]);
    expect(items[0]?.detail).toBe("delete · dist");
    expect(items[4]?.detail).toBe("Stopped: the 30-minute limit");
    expect(items[6]?.detail).toBe("Stopped: the 30-minute limit · verified stopped");
  });

  it("says who answered for the policy", () => {
    const [item] = timelineItems(
      [
        ev("approval_answered", {
          approval_request_id: "a",
          outcome: "allowed",
          decided_by: "policy",
        }),
      ],
      run(),
    );
    expect(item?.title).toBe("Allowed once by the policy");
  });

  it("says a lost run was not verified stopped once", () => {
    const [item] = timelineItems(
      [ev("ended", { outcome: "lost", stop_reason: "unreachable", termination: "unverified" })],
      run(),
    );
    expect(item?.detail).toBe("Lost: the worker went silent; not verified stopped");
  });
});

describe("folding", () => {
  const n = (k: number) => Array.from({ length: k }, (_, i) => i);

  it("shows the newest 50 events, oldest first", () => {
    expect(foldTail(n(50), false)).toEqual({ shown: n(50), hidden: 0 });
    const f = foldTail(n(73), false);
    expect(f.hidden).toBe(23);
    expect(f.shown[0]).toBe(23);
    expect(f.shown).toHaveLength(50);
    expect(foldTail(n(73), true).hidden).toBe(0);
  });

  it("shows the first 20 diff files", () => {
    expect(foldHead(n(20), false).hidden).toBe(0);
    const f = foldHead(n(31), false);
    expect(f.shown).toEqual(n(20));
    expect(f.hidden).toBe(11);
    expect(foldHead(n(31), true).shown).toHaveLength(31);
  });
});

describe("diff", () => {
  const summary = {
    base_commit: "3f2a9c1",
    head_commit: "9b8c7d6",
    files_changed: 3,
    lines_added: 41,
    lines_deleted: 7,
    bytes: 2048,
    sha256: "ab",
  };

  it("summarises what it changed", () => {
    expect(diffSummaryText(summary)).toBe("3 files changed, +41 −7");
    expect(diffSummaryText({ ...summary, files_changed: 1 })).toBe("1 file changed, +41 −7");
    expect(
      diffSummaryText({ ...summary, files_changed: 0, lines_added: 0, lines_deleted: 0 }),
    ).toBe("No changes committed");
    expect(diffSummaryText({ ...summary, sha256: "" })).toMatch(/could not summarise/);
    expect(diffSummaryText(null)).toBe("No changes recorded");
  });

  it("explains every refusal", () => {
    expect(diffErrorText("worker_offline", undefined)).toMatch(
      /lives on the worker, which is offline/,
    );
    expect(diffErrorText("busy", undefined, 3)).toMatch(/in 3 s/);
    expect(diffErrorText("worker_error", "too large")).toMatch(/too large/);
    expect(diffErrorText("diff_gone", undefined)).toMatch(/no longer has/);
    expect(diffErrorText(undefined, undefined)).toBe("The diff could not be fetched.");
  });

  it("heads each file", () => {
    const change = (type: "insert" | "delete" | "normal") => ({ type });
    expect(
      diffFileHead({
        oldPath: "a.ts",
        newPath: "b.ts",
        type: "rename",
        hunks: [
          { changes: [change("insert"), change("insert"), change("delete"), change("normal")] },
        ],
      }),
    ).toEqual({
      path: "b.ts",
      label: "a.ts → b.ts",
      word: "renamed",
      added: 2,
      deleted: 1,
      binary: false,
      mode: null,
    });
    expect(
      diffFileHead({
        oldPath: "x.png",
        newPath: "/dev/null",
        type: "delete",
        isBinary: true,
        hunks: [],
      }),
    ).toMatchObject({
      path: "x.png",
      word: "deleted",
      binary: true,
    });
  });

  it("keeps what git's headers say that the parser misses", () => {
    const z = "0".repeat(40);
    const text = [
      "diff --git a/x.ts b/x.ts",
      `index ${z}..${"1".repeat(40)} 100644`,
      "--- a/x.ts",
      "+++ b/x.ts",
      "@@ -1 +1 @@",
      "-a",
      "+b",
      "diff --git a/logo.png b/logo.png",
      "new file mode 100644",
      `index ${z}..${"2".repeat(40)}`,
      "Binary files /dev/null and b/logo.png differ",
      "diff --git a/old.bin b/old.bin",
      "deleted file mode 100644",
      `index ${"3".repeat(40)}..${z}`,
      "Binary files a/old.bin and /dev/null differ",
      "diff --git a/run.sh b/run.sh",
      "old mode 100644",
      "new mode 100755",
      "",
    ].join("\n");
    const files = withGitHeaders(parseDiff(text), text).map(diffFileHead);
    expect(files.map((f) => [f.path, f.word, f.binary, f.mode])).toEqual([
      ["x.ts", "modified", false, null],
      ["logo.png", "added", true, null],
      ["old.bin", "deleted", true, null],
      ["run.sh", "modified", false, "mode 100644 → 100755"],
    ]);
  });

  it("knows UTF-8 from other bytes", () => {
    expect(isUtf8(new TextEncoder().encode("héllo"))).toBe(true);
    expect(isUtf8(new Uint8Array([0x66, 0xff, 0x6f]))).toBe(false);
  });
});
