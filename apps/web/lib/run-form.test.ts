import type { Worker } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import {
  type RunFormValues,
  agentOptions,
  buildCreateRun,
  defaultAgent,
  defaultWorker,
  isolationPreview,
  problemField,
  recentFolders,
  runsOffer,
  workerChoices,
} from "./run-form";

type W = Pick<Worker, "id" | "display_name" | "status" | "supervised_runs">;

const RUN_USER = {
  mode: "run_user" as const,
  boundary: true,
  label: "Runs as ro-run (the API's label).",
};
const HOST = {
  mode: "host" as const,
  boundary: false,
  label: "Same user: not a boundary (the API's label).",
};

const worker = (over: Partial<W>): W => ({
  id: "worker_a",
  display_name: "laptop",
  status: "online",
  supervised_runs: { available: true, run_user: true, isolation: RUN_USER },
  ...over,
});

describe("runsOffer", () => {
  it("reads Worker.supervised_runs", () => {
    expect(runsOffer(worker({}))).toBe("on");
    expect(
      runsOffer(worker({ supervised_runs: { available: true, run_user: false, isolation: HOST } })),
    ).toBe("no_run_user");
    expect(
      runsOffer(
        worker({ supervised_runs: { available: false, run_user: false, isolation: null } }),
      ),
    ).toBe("off");
    expect(runsOffer(worker({ status: "offline", supervised_runs: null }))).toBe("offline");
    expect(runsOffer({ status: "online" })).toBe("unknown");
  });
});

describe("workerChoices", () => {
  const list = [
    worker({
      id: "w_off",
      display_name: "b-off",
      supervised_runs: { available: false, run_user: false, isolation: null },
    }),
    worker({ id: "w_down", display_name: "a-down", status: "offline", supervised_runs: null }),
    worker({
      id: "w_mock",
      display_name: "c-mock",
      supervised_runs: { available: true, run_user: false, isolation: HOST },
    }),
    worker({ id: "w_on", display_name: "d-on" }),
  ];

  it("puts those that can run first, the others disabled with their reason", () => {
    const c = workerChoices(list);
    expect(c.map((x) => x.id)).toEqual(["w_on", "w_mock", "w_off", "w_down"]);
    expect(c.map((x) => x.selectable)).toEqual([true, true, false, false]);
    expect(c[1]?.note).toBe("No run user: the mock agent only");
    expect(c[2]?.note).toContain("ro-worker runs on");
    expect(c[3]?.note).toBe("Offline");
  });

  it("starts with the worker asked for, if it can take a run", () => {
    const c = workerChoices(list);
    expect(defaultWorker(c, "w_mock")).toBe("w_mock");
    expect(defaultWorker(c, "w_off")).toBe("w_on");
    expect(defaultWorker(c, null)).toBe("w_on");
    expect(defaultWorker(workerChoices([list[0]!]), null)).toBeNull();
  });
});

describe("agents", () => {
  it("offers Claude Code and Codex with a run user, and the mock agent without", () => {
    expect(agentOptions("on").map((a) => [a.type, a.disabled])).toEqual([
      ["claude-code", null],
      ["codex", null],
    ]);
    const mock = agentOptions("no_run_user");
    expect(mock.map((a) => a.type)).toEqual(["claude-code", "codex", "mock"]);
    expect(mock.filter((a) => a.disabled === null).map((a) => a.type)).toEqual(["mock"]);
    expect(defaultAgent("on")).toBe("claude-code");
    expect(defaultAgent("no_run_user")).toBe("mock");
  });

  it("says what the isolation will be", () => {
    expect(isolationPreview("on")).toContain("run user");
    expect(isolationPreview("no_run_user")).toContain("not a sandbox");
    expect(isolationPreview("off")).toBeNull();
  });

  it("shows the API's own label when the worker sends one", () => {
    expect(isolationPreview("on", RUN_USER.label)).toBe(RUN_USER.label);
    expect(isolationPreview("no_run_user", HOST.label)).toBe(HOST.label);
    expect(isolationPreview("off", HOST.label)).toBeNull();
    const c = workerChoices([
      worker({}),
      worker({
        id: "w_mock",
        supervised_runs: { available: true, run_user: false, isolation: HOST },
      }),
    ]);
    expect(c.map((x) => x.isolation)).toEqual([RUN_USER.label, HOST.label]);
  });
});

describe("recentFolders", () => {
  it("lists the agents' folders, newest first, once each, without Home's", () => {
    const s = (slot: "main" | "extra" | "home", dir: string, at: string) => ({
      slot,
      workspace_dir: dir,
      started_at: at,
    });
    expect(
      recentFolders([
        s("main", "/home/me/web", "2026-11-01T00:00:00Z"),
        s("home", "/home/me", "2026-11-09T00:00:00Z"),
        s("extra", "/home/me/api/", "2026-11-08T00:00:00Z"),
        s("extra", "/home/me/web", "2026-11-07T00:00:00Z"),
        s("extra", "", "2026-11-06T00:00:00Z"),
        s("extra", "~/notes", "2026-11-05T00:00:00Z"),
      ]),
    ).toEqual(["/home/me/api", "/home/me/web"]);
  });
});

describe("buildCreateRun", () => {
  const values = (over: Partial<RunFormValues> = {}): RunFormValues => ({
    workerId: "worker_a",
    agentType: "claude-code",
    repoPath: " /home/me/web ",
    baseRef: "main",
    task: "Fix it",
    policy: "ask",
    wallClockMinutes: "30",
    tokenLimit: "",
    ...over,
  });

  it("builds the request with the defaults", () => {
    expect(buildCreateRun(values())).toEqual({
      ok: true,
      req: {
        worker_id: "worker_a",
        agent_type: "claude-code",
        repo_path: "/home/me/web",
        base_ref: "main",
        task: "Fix it",
        policy: "ask",
        wall_clock_seconds: 1800,
        token_limit: null,
      },
    });
    const r = buildCreateRun(values({ wallClockMinutes: "", tokenLimit: "5000" }));
    expect(r.ok && r.req.wall_clock_seconds).toBe(1800);
    expect(r.ok && r.req.token_limit).toBe(5000);
  });

  it("names the first field that is wrong", () => {
    const field = (over: Partial<RunFormValues>) => {
      const r = buildCreateRun(values(over));
      return r.ok ? null : r.field;
    };
    expect(field({ workerId: null })).toBe("worker");
    expect(field({ repoPath: "projects/web" })).toBe("repo");
    expect(field({ repoPath: "  " })).toBe("repo");
    expect(field({ task: " \n " })).toBe("task");
    expect(field({ wallClockMinutes: "0" })).toBe("wallClock");
    expect(field({ wallClockMinutes: "1441" })).toBe("wallClock");
    expect(field({ wallClockMinutes: "2.5" })).toBe("wallClock");
    expect(field({ tokenLimit: "-1" })).toBe("tokenLimit");
    expect(field({ baseRef: "" })).toBeNull();
  });
});

describe("problemField", () => {
  it("puts a 409 under the worker or the agent", () => {
    expect(problemField(409, "worker_offline", "the worker is not connected")).toBe("worker");
    expect(problemField(409, "not_supported", "")).toBe("worker");
    expect(problemField(409, "isolation_unavailable", "run sudo ro-worker setup-run-user")).toBe(
      "agent",
    );
    expect(problemField(404, "not_found", "no worker with that id")).toBe("worker");
  });

  it("puts a 422 under the field its detail names", () => {
    const f = (d: string) => problemField(422, "invalid_run", d);
    expect(f("invalid request: task is required")).toBe("task");
    expect(f("invalid request: base ref is required")).toBe("base");
    expect(f('invalid request: repository path "task/x" is not absolute')).toBe("repo");
    expect(f("invalid request: invalid agent run: repository path is required")).toBe("repo");
    expect(f("invalid request: invalid agent run: agent type is required")).toBe("agent");
    expect(f("wall_clock_seconds must be between 1 and 86400")).toBe("wallClock");
    expect(f("invalid request: invalid agent run: token limit must not be negative, got -1")).toBe(
      "tokenLimit",
    );
    expect(f('invalid request: invalid agent run: unknown approval policy "x"')).toBe("policy");
    expect(f("something else")).toBe("form");
  });

  it("puts anything else above Start run", () => {
    expect(problemField(500, "internal", "")).toBe("form");
    expect(problemField(400, "bad_request", "the body must be")).toBe("form");
  });
});
