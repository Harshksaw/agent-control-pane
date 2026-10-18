import { describe, expect, it } from "vitest";

import { activity, toRows } from "./status";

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

describe("activity", () => {
  const now = 1_700_000_000_000;

  it("is working while bytes are recent", () => {
    expect(activity("STATE_RUNNING", now - 500, now)).toBe("working");
  });

  it("is idle after two quiet seconds", () => {
    expect(activity("STATE_RUNNING", now - 2_500, now)).toBe("idle");
  });

  it("is stopped once the agent exits, however recent the output", () => {
    expect(activity("STATE_EXITED", now - 10, now)).toBe("stopped");
  });
});
