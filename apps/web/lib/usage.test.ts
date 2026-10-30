import type { Worker, WorkerUsage } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import {
  ageStamp,
  fleetCost,
  formatCost,
  formatTokens,
  INSTALL_COMMAND,
  resetText,
  shortLabel,
  totalTokens,
  usageView,
  windowTone,
} from "./usage";

const today = (over = {}) => ({
  cost_usd: 9.683,
  calls: 220,
  sessions: 3,
  input_tokens: 444,
  output_tokens: 157_080,
  cache_read_tokens: 60_783_562,
  cache_write_tokens: 508_359,
  cache_hit_pct: 99.6,
  ...over,
});

const usage = (over: Partial<WorkerUsage> = {}): WorkerUsage => ({
  status: "ok",
  reader: "codeburn",
  reader_version: "0.9.27",
  collected_at: "2026-10-30T12:00:00Z",
  day: "2026-10-30",
  detail: null,
  agents: [
    {
      agent_type: "claude-code",
      plan: "Max 5x",
      today: today(),
      quota: [],
      quota_unavailable: false,
    },
  ],
  ...over,
});

const worker = (id: string, u: WorkerUsage | null): Worker =>
  ({ id, usage: u }) as unknown as Worker;

describe("formatting", () => {
  it("shows money in dollars, small amounts as under a cent", () => {
    expect(formatCost(9.683)).toBe("$9.68");
    expect(formatCost(0)).toBe("$0.00");
    expect(formatCost(0.001)).toBe("<$0.01");
    expect(formatCost(1234.5)).toBe("$1,235");
  });

  it("shortens token counts", () => {
    expect(formatTokens(0)).toBe("0");
    expect(formatTokens(950)).toBe("950");
    expect(formatTokens(1_200)).toBe("1.2K");
    expect(formatTokens(2_000)).toBe("2K");
    expect(formatTokens(34_500)).toBe("35K");
    expect(formatTokens(61_449_000)).toBe("61M");
    expect(formatTokens(5_600_000)).toBe("5.6M");
    expect(formatTokens(1_200_000_000)).toBe("1.2B");
  });

  it("adds every kind of token", () => {
    expect(totalTokens(today())).toBe(444 + 157_080 + 60_783_562 + 508_359);
  });
});

describe("plan windows", () => {
  it("turns amber at 75% and red at 90%", () => {
    expect(windowTone(0)).toBe("ok");
    expect(windowTone(74.9)).toBe("ok");
    expect(windowTone(75)).toBe("warn");
    expect(windowTone(89.9)).toBe("warn");
    expect(windowTone(90)).toBe("bad");
    expect(windowTone(100)).toBe("bad");
  });

  it("shortens the labels the readers use, and keeps others", () => {
    expect(shortLabel("5-hour")).toBe("5h");
    expect(shortLabel("5 hour")).toBe("5h");
    expect(shortLabel("Weekly")).toBe("week");
    expect(shortLabel("7-day")).toBe("week");
    expect(shortLabel("Daily")).toBe("day");
    expect(shortLabel("Sonnet only")).toBe("Sonnet only");
    expect(shortLabel("A very long window name")).toBe("A very long…");
  });

  it("says when a window resets", () => {
    const now = Date.parse("2026-10-30T12:00:00Z");
    expect(resetText(null, now)).toBe("");
    expect(resetText("garbage", now)).toBe("");
    expect(resetText("2026-10-30T11:00:00Z", now)).toBe("resets now");
    expect(resetText("2026-10-30T12:20:00Z", now)).toBe("resets in 20m");
    expect(resetText("2026-10-30T14:05:00Z", now)).toBe("resets in 2h 5m");
    expect(resetText("2026-10-30T15:00:00Z", now)).toBe("resets in 3h");
    expect(resetText("2026-11-02T12:00:00Z", now)).toBe("resets in 3d");
  });
});

describe("ageStamp", () => {
  const now = Date.parse("2026-10-30T12:05:00Z");
  it("is empty for fresh figures from an online worker", () => {
    expect(ageStamp(usage(), true, now)).toBe("");
  });
  it("stamps figures older than ten minutes", () => {
    expect(
      ageStamp(
        usage({ collected_at: "2026-10-30T11:40:00Z" }),
        true,
        Date.parse("2026-10-30T11:52:00Z"),
      ),
    ).toBe("12 min ago");
  });
  it("stamps any figures of an offline worker", () => {
    expect(ageStamp(usage(), false, now)).toBe("5 min ago");
  });
});

describe("usageView", () => {
  it("shows nothing before a report", () => {
    expect(usageView(null)).toEqual({ kind: "none" });
    expect(usageView(undefined)).toEqual({ kind: "none" });
  });

  it("shows the figures when ok", () => {
    expect(usageView(usage()).kind).toBe("figures");
  });

  it("says CodeBurn is needed, with the command", () => {
    const v = usageView(usage({ status: "not_installed", agents: [] }));
    expect(v).toMatchObject({
      kind: "notice",
      title: "Usage needs CodeBurn on this machine",
      command: INSTALL_COMMAND,
    });
  });

  it("names the version it found when it is not one it reads", () => {
    const v = usageView(usage({ status: "unsupported", reader_version: "0.10.0", agents: [] }));
    expect(v).toMatchObject({ kind: "notice", command: INSTALL_COMMAND });
    expect((v as { title: string }).title).toContain("0.10.0");
  });

  it("gives the reason for a failure, and for off", () => {
    expect(usageView(usage({ status: "failed", detail: "timed out", agents: [] }))).toMatchObject({
      body: "timed out",
    });
    expect(usageView(usage({ status: "off", agents: [] }))).toMatchObject({ title: "Usage off" });
  });
});

describe("fleetCost", () => {
  const w = (id: string, day: string, usd: number, status: WorkerUsage["status"] = "ok") =>
    worker(
      id,
      usage({
        status,
        day,
        agents: [
          {
            agent_type: "codex",
            plan: null,
            today: today({ cost_usd: usd }),
            quota: [],
            quota_unavailable: false,
          },
        ],
      }),
    );

  it("is null when no worker has figures", () => {
    expect(fleetCost([])).toBeNull();
    expect(
      fleetCost([worker("a", null), worker("b", usage({ status: "off", agents: [] }))]),
    ).toBeNull();
  });

  it("adds the workers that report ok for the same day", () => {
    expect(fleetCost([w("a", "2026-10-30", 2.5), w("b", "2026-10-30", 4)])).toEqual({
      usd: 6.5,
      workers: 2,
      day: "2026-10-30",
    });
  });

  it("leaves out a worker on another day rather than mixing days", () => {
    expect(
      fleetCost([w("a", "2026-10-30", 2), w("b", "2026-10-29", 50), w("c", "2026-10-30", 1)]),
    ).toEqual({
      usd: 3,
      workers: 2,
      day: "2026-10-30",
    });
  });

  it("ignores a worker whose status is not ok", () => {
    expect(fleetCost([w("a", "2026-10-30", 2), w("b", "2026-10-30", 90, "failed")])?.usd).toBe(2);
  });

  it("counts an agent with no figures today as nothing", () => {
    const u = usage({
      agents: [
        { agent_type: "codex", plan: null, today: null, quota: [], quota_unavailable: true },
      ],
    });
    expect(fleetCost([worker("a", u)])).toEqual({ usd: 0, workers: 1, day: "2026-10-30" });
  });
});
