import { describe, expect, it } from "vitest";

import { toRows } from "./status";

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
