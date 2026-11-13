import type { Execution, Run } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import {
  askedText,
  mergeRuns,
  parseRunFilters,
  refreshLimit,
  runChanged,
  runQueries,
  runTook,
  runWhere,
  runsHref,
  taskFirstLine,
} from "./runs-list";

const execution = (over: Partial<Execution> = {}): Execution => ({
  id: "exec_a",
  attempt: 1,
  state: "running",
  isolation: "run_user",
  dispatched_at: "2026-11-10T09:00:00Z",
  accepted_at: "2026-11-10T09:00:01Z",
  ended_at: null,
  worktree_path: null,
  branch: null,
  outcome: null,
  stop_reason: null,
  termination: null,
  leftover_pids: [],
  usage: null,
  diff: null,
  received_late: false,
  integrity_errors: 0,
  last_seq: 0,
  reachability: null,
  ...over,
});

const run = (over: Partial<Run> = {}): Run => ({
  id: "arun_a",
  worker_id: "worker_a",
  worker_name: "laptop",
  agent_type: "claude-code",
  task: "Fix the date test",
  repo_path: "/home/me/projects/web",
  base_ref: "main",
  policy: "ask",
  wall_clock_seconds: 1800,
  token_limit: null,
  state: "running",
  outcome: null,
  stop_reason: null,
  created_at: "2026-11-10T09:00:00Z",
  cancel_requested: false,
  cancel_requested_at: null,
  ended_at: null,
  isolation: null,
  execution: execution(),
  approval_counts: { total: 0, waiting: 0 },
  ...over,
});

const params = (qs: string) => new URLSearchParams(qs);

describe("filters", () => {
  it("reads state and worker from the URL, anything unknown as all", () => {
    expect(parseRunFilters(params(""))).toEqual({ state: "all", worker: null });
    expect(parseRunFilters(params("state=active&worker=worker_a"))).toEqual({
      state: "active",
      worker: "worker_a",
    });
    expect(parseRunFilters(params("state=running&worker="))).toEqual({
      state: "all",
      worker: null,
    });
  });

  it("writes them back, leaving defaults out", () => {
    expect(runsHref({ state: "all", worker: null })).toBe("/runs");
    expect(runsHref({ state: "ended", worker: "worker_a" })).toBe(
      "/runs?state=ended&worker=worker_a",
    );
    const f = { state: "active" as const, worker: "w x" };
    expect(parseRunFilters(params(runsHref(f).split("?")[1] ?? ""))).toEqual(f);
  });

  it("reads Active as the three active states side by side", () => {
    expect(runQueries({ state: "all", worker: null })).toEqual([{}]);
    expect(runQueries({ state: "ended", worker: "worker_a" })).toEqual([
      { state: "ended", workerId: "worker_a" },
    ]);
    expect(runQueries({ state: "active", worker: null }).map((q) => q.state)).toEqual([
      "queued",
      "running",
      "stopping",
    ]);
  });
});

describe("mergeRuns", () => {
  it("lists newest first, each run once, the later copy winning", () => {
    const a = run({ id: "arun_a", created_at: "2026-11-10T09:00:00Z" });
    const b = run({ id: "arun_b", created_at: "2026-11-10T10:00:00Z" });
    const aEnded = { ...a, state: "ended" as const };
    const merged = mergeRuns([a, b], [aEnded]);
    expect(merged.map((r) => r.id)).toEqual(["arun_b", "arun_a"]);
    expect(merged[1]?.state).toBe("ended");
  });

  it("orders runs made in the same instant by id, newest first", () => {
    const t = "2026-11-10T09:00:00Z";
    const ids = mergeRuns([
      run({ id: "arun_1", created_at: t }),
      run({ id: "arun_2", created_at: t }),
    ]).map((r) => r.id);
    expect(ids).toEqual(["arun_2", "arun_1"]);
  });
});

describe("refreshLimit", () => {
  it("covers what is shown, within one page and the API's maximum", () => {
    expect(refreshLimit(3)).toBe(50);
    expect(refreshLimit(120)).toBe(120);
    expect(refreshLimit(900)).toBe(200);
  });
});

describe("columns", () => {
  it("takes the task's first line with text", () => {
    expect(taskFirstLine("\n  Upgrade eslint  \nthen fix lint")).toBe("Upgrade eslint");
    expect(taskFirstLine("   ")).toBe("");
  });

  it("names the repository's folder and the worker", () => {
    const workers = [{ id: "worker_a", display_name: "laptop" }];
    expect(runWhere(run(), workers)).toEqual({ repo: "web", worker: "laptop" });
    expect(runWhere(run({ worker_id: "worker_gone", worker_name: null }), workers).worker).toBe(
      "worker_gone",
    );
    // The run's own worker_name wins: the workers list may not have loaded.
    expect(runWhere(run({ worker_name: "build-box" }), []).worker).toBe("build-box");
  });

  it("times a run from its start to its end, or so far with …", () => {
    const now = Date.parse("2026-11-10T09:01:04Z");
    expect(runTook(run(), now)).toBe("1m 3s…");
    const ended = run({
      state: "ended",
      outcome: "succeeded",
      ended_at: "2026-11-10T09:04:13Z",
      execution: execution({ state: "ended" }),
    });
    expect(runTook(ended, now)).toBe("4m 12s");
    expect(
      runTook(run({ state: "queued", execution: execution({ accepted_at: null }) }), now),
    ).toBeNull();
    expect(runTook(run({ execution: null }), now)).toBeNull();
  });

  it("summarises what changed, once the worker sent it", () => {
    expect(runChanged(run())).toBeNull();
    const diff = {
      base_commit: "a",
      head_commit: "b",
      files_changed: 3,
      lines_added: 41,
      lines_deleted: 7,
      bytes: 100,
      sha256: "x",
    };
    expect(runChanged(run({ execution: execution({ diff }) }))).toBe("3 files +41 −7");
    expect(runChanged(run({ execution: execution({ diff: { ...diff, files_changed: 1 } }) }))).toBe(
      "1 file +41 −7",
    );
    expect(
      runChanged(
        run({
          execution: execution({
            diff: { ...diff, files_changed: 0, lines_added: 0, lines_deleted: 0 },
          }),
        }),
      ),
    ).toBe("No changes");
  });

  it("counts approvals, saying how many wait", () => {
    expect(askedText({ total: 0, waiting: 0 })).toEqual({ text: "None", waiting: 0 });
    expect(askedText({ total: 2, waiting: 0 })).toEqual({ text: "2", waiting: 0 });
    expect(askedText({ total: 2, waiting: 1 })).toEqual({ text: "1 waiting", waiting: 1 });
  });
});
