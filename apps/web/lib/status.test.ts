import { describe, expect, it } from "vitest";

import {
  activity,
  deriveActivityState,
  formatDuration,
  formatEndReason,
  formatMemoryBytes,
  formatTimeAgo,
  toRows,
} from "./status";

describe("toRows", () => {
  it("shows the control plane offline when unreachable", () => {
    expect(toRows({ kind: "unreachable" })[0]).toEqual({
      label: "Control Plane",
      value: "offline",
      tone: "down",
    });
  });

  it("reports context engine and worker counts", () => {
    const rows = toRows({
      kind: "ok",
      status: {
        control_plane: { status: "ok" },
        database: { status: "ok" },
        context_engine: { status: "unavailable" },
        workers: { total: 3, online: 0 },
      },
    });
    expect(rows.map((r) => r.value)).toEqual(["connected", "offline", "0 online / 3"]);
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

  it("returns exited when session is exited", () => {
    const res = deriveActivityState({
      workerStatus: "online",
      sessionStatus: "exited",
      endedAt: new Date("2026-10-18T10:32:00Z").toISOString(),
      now,
    });
    expect(res.state).toBe("exited");
    expect(res.dot).toBe("grey");
    expect(res.label).toMatch(/^exited at \d{2}:\d{2}$/);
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
