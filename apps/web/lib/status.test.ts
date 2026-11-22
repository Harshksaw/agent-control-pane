import { describe, expect, it } from "vitest";

import {
  activity,
  combinedHealth,
  deriveActivityState,
  fleetCounts,
  isSystemStatus,
  formatDuration,
  formatEndReason,
  formatMemoryBytes,
  isAgentRunning,
  liveSessionOf,
  serviceHealth,
  toRows,
  type StatusResult,
} from "./status";
import { formatTimeAgo } from "./time";

describe("toRows", () => {
  it("shows the control plane unreachable when it does not answer", () => {
    expect(toRows({ kind: "unreachable" })[0]).toEqual({
      label: "Control Plane",
      value: "unreachable",
      tone: "down",
    });
  });

  it("reports context engine and worker counts", () => {
    const rows = toRows({
      kind: "ok",
      status: {
        control_plane: { status: "ok", version: "v0.8.0" },
        database: { status: "ok" },
        context_engine: { status: "unavailable" },
        workers: { total: 3, online: 0 },
      },
    });
    expect(rows.map((r) => r.label)).toEqual([
      "Control Plane",
      "Database",
      "Context Engine",
      "Workers",
    ]);
    expect(rows.map((r) => r.value)).toEqual([
      "connected · v0.8.0",
      "connected",
      "unavailable",
      "0 online / 3",
    ]);
    expect(rows[2]?.tone).toBe("down");
  });
});

describe("deriveActivityState", () => {
  const now = 1_700_000_000_000;

  it("returns unknown when worker is offline", () => {
    const res = deriveActivityState({
      workerStatus: "offline",
      lastHeartbeatAt: new Date(now - 7_200_000).toISOString(),
      now,
    });
    expect(res.state).toBe("unknown");
    expect(res.label).toBe("last seen 2h ago");
    expect(res.dot).toBe("none");
  });

  it("returns exited when session is exited, with when in lib/time's words", () => {
    // Local times, so the labels hold in any time zone.
    const at = (h: number, m: number, d = 16) => new Date(2026, 10, d, h, m).getTime();
    const exited = (endedMs: number) =>
      deriveActivityState({
        workerStatus: "online",
        sessionStatus: "exited",
        endedAt: new Date(endedMs).toISOString(),
        now: at(14, 55),
      });
    const res = exited(at(14, 50));
    expect(res.state).toBe("exited");
    expect(res.dot).toBe("grey");
    expect(res.label).toBe("exited 5 min ago");
    expect(exited(at(10, 32)).label).toBe("exited at 10:32");
    expect(exited(at(15, 5, 15)).label).toBe("exited yesterday at 15:05");
    expect(
      deriveActivityState({ workerStatus: "online", sessionStatus: "exited", endedAt: null }).label,
    ).toBe("exited");
  });

  it("returns working when output was within 10s", () => {
    const res = deriveActivityState({
      workerStatus: "online",
      sessionStatus: "running",
      lastOutputUnixMs: now - 4_000,
      now,
    });
    expect(res.state).toBe("working");
    expect(res.label).toBe("working · 4s ago");
    expect(res.dot).toBe("pulsing");
  });

  it("returns idle when output was older than 10s", () => {
    const res = deriveActivityState({
      workerStatus: "online",
      sessionStatus: "running",
      lastOutputUnixMs: now - 1_380_000, // 23 min ago
      now,
    });
    expect(res.state).toBe("idle");
    expect(res.label).toBe("idle · 23 min ago");
    expect(res.dot).toBe("hollow");
  });

  it("returns idle when no output timestamp is available", () => {
    const res = deriveActivityState({
      workerStatus: "online",
      sessionStatus: "running",
      lastOutputUnixMs: null,
      now,
    });
    expect(res.state).toBe("idle");
    expect(res.label).toBe("idle");
    expect(res.dot).toBe("hollow");
  });
});

describe("formatEndReason", () => {
  it("formats known reasons according to spec §6.3", () => {
    expect(formatEndReason("closed_by_worker")).toBe("the worker stopped");
    expect(formatEndReason("disconnected")).toBe("connection lost");
    expect(formatEndReason("heartbeat_timeout")).toBe("stopped responding");
    expect(formatEndReason("superseded")).toBe("reconnected from another process");
    expect(formatEndReason("control_plane_restart")).toBe("the service restarted");
  });

  it("formats unknown reasons cleanly", () => {
    expect(formatEndReason("custom_error_code")).toBe("custom error code");
    expect(formatEndReason(null)).toBe("");
  });
});

describe("formatting helpers", () => {
  it("formats relative time ago", () => {
    const now = 100_000;
    expect(formatTimeAgo(now - 2_000, now)).toBe("just now");
    expect(formatTimeAgo(now - 15_000, now)).toBe("15s ago");
    expect(formatTimeAgo(now - 120_000, now)).toBe("2 min ago");
    expect(formatTimeAgo(now - 7_200_000, now)).toBe("2h ago");
  });

  it("formats duration", () => {
    const start = 1_000_000;
    expect(formatDuration(start, start + 45_000)).toBe("45s");
    expect(formatDuration(start, start + 90_000)).toBe("1m 30s");
    expect(formatDuration(start, start + 3_600_000 * 3 + 120_000)).toBe("3h 2m");
  });

  it("formats memory bytes", () => {
    expect(formatMemoryBytes(0)).toBe("");
    expect(formatMemoryBytes(16 * 1024 * 1024 * 1024)).toBe("16 GB");
    expect(formatMemoryBytes(4.5 * 1024 * 1024 * 1024)).toBe("4.5 GB");
  });
});

describe("activity legacy helper", () => {
  const now = 1_700_000_000_000;

  it("is working while bytes are recent", () => {
    expect(activity("STATE_RUNNING", now - 500, now)).toBe("working");
  });

  it("is idle after 10s", () => {
    expect(activity("STATE_RUNNING", now - 11_000, now)).toBe("idle");
  });

  it("is stopped once the agent exits", () => {
    expect(activity("STATE_EXITED", now - 10, now)).toBe("stopped");
  });
});

describe("the fleet's running rule", () => {
  const session = (id: string, status: "running" | "exited") =>
    ({ id, status }) as Parameters<typeof liveSessionOf>[0][number];

  it("shows a running session, else the newest", () => {
    expect(liveSessionOf([session("a", "exited"), session("b", "running")])?.id).toBe("b");
    expect(liveSessionOf([session("a", "exited"), session("b", "exited")])?.id).toBe("a");
    expect(liveSessionOf([])).toBeUndefined();
  });

  it("counts an online worker with a running session, as its card does", () => {
    expect(isAgentRunning({ status: "online" }, [session("a", "running")])).toBe(true);
    expect(isAgentRunning({ status: "online" }, [session("a", "exited")])).toBe(false);
    expect(isAgentRunning({ status: "offline" }, [session("a", "running")])).toBe(false);
    expect(isAgentRunning({ status: "online" }, [])).toBe(false);
  });
});

describe("the top bar's numbers and health (§11.1)", () => {
  const worker = (id: string, status: "online" | "offline") =>
    ({ id, status }) as Parameters<typeof fleetCounts>[0][number];
  const session = (status: "running" | "exited") =>
    ({ id: "s", status }) as Parameters<typeof fleetCounts>[1][string][number];

  it("counts by the cards' rule: an offline worker's stale running session is not running", () => {
    const workers = [worker("a", "online"), worker("b", "online"), worker("c", "offline")];
    const sessions = { a: [session("running")], b: [session("exited")], c: [session("running")] };
    expect(fleetCounts(workers, sessions)).toEqual({ total: 3, online: 2, offline: 1, running: 1 });
    expect(fleetCounts([], {})).toEqual({ total: 0, online: 0, offline: 0, running: 0 });
  });

  const ok = (
    over: Partial<Record<"control_plane" | "database" | "context_engine", "ok" | "unavailable">>,
  ): StatusResult => ({
    kind: "ok",
    status: {
      control_plane: { status: over.control_plane ?? "ok" },
      database: { status: over.database ?? "ok" },
      context_engine: { status: over.context_engine ?? "ok" },
      workers: { total: 0, online: 0 },
    },
  });

  it("is green when all are ok, amber without the context engine, red without the database", () => {
    expect(serviceHealth(ok({}))).toBe("ok");
    expect(serviceHealth(ok({ context_engine: "unavailable" }))).toBe("degraded");
    expect(serviceHealth(ok({ database: "unavailable", context_engine: "unavailable" }))).toBe(
      "down",
    );
    expect(serviceHealth({ kind: "unreachable" })).toBe("down");
    expect(serviceHealth({ kind: "loading" })).toBe("unknown");
  });

  it("the narrow dot is the worse of the fleet and the service", () => {
    const counts = (offline: number) => ({ total: 2, online: 2 - offline, offline, running: 0 });
    expect(combinedHealth(counts(0), "ok")).toBe("ok");
    expect(combinedHealth(counts(1), "ok")).toBe("degraded");
    expect(combinedHealth(counts(0), "degraded")).toBe("degraded");
    expect(combinedHealth(counts(1), "down")).toBe("down");
    expect(combinedHealth(counts(0), "unknown")).toBe("unknown");
    expect(combinedHealth(counts(1), "unknown")).toBe("degraded");
  });
});

describe("isSystemStatus", () => {
  it("accepts the contract's shape and refuses a partial answer", () => {
    const full = {
      control_plane: { status: "ok" },
      database: { status: "ok" },
      context_engine: { status: "unavailable" },
      workers: { total: 1, online: 0 },
    };
    expect(isSystemStatus(full)).toBe(true);
    expect(isSystemStatus({ ...full, database: undefined })).toBe(false);
    expect(isSystemStatus({ ...full, workers: { total: 1 } })).toBe(false);
    expect(isSystemStatus(null)).toBe(false);
    expect(isSystemStatus("ok")).toBe(false);
  });
});
