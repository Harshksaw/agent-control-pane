import type { TerminalSession } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import { restoredPanel, restoredTab, viewKey, viewToSave } from "./workspace-view";

const session = (tmux_name: string) => ({ tmux_name }) as TerminalSession;

describe("workspace memory (D-078)", () => {
  it("selects the remembered tab only while its slot still has a session", () => {
    const sessions = [session("ro-main"), session("ro-ab2c")];
    expect(restoredTab({ tab: "ro-ab2c", panel: null }, sessions)).toBe("ro-ab2c");
    expect(restoredTab({ tab: "ro-gone", panel: null }, sessions)).toBeNull();
    expect(restoredTab({ tab: null, panel: "details" }, sessions)).toBeNull();
    expect(restoredTab(undefined, sessions)).toBeNull();
    expect(restoredTab({ tab: "ro-main", panel: null }, [])).toBeNull();
  });

  it("opens the remembered panel unless the URL names one", () => {
    expect(restoredPanel({ tab: null, panel: "activity" }, null)).toBe("activity");
    expect(restoredPanel({ tab: null, panel: "activity" }, "details")).toBeNull();
    expect(restoredPanel({ tab: null, panel: "terminal" }, null)).toBeNull();
    expect(restoredPanel({ tab: null, panel: null }, null)).toBeNull();
    expect(restoredPanel(undefined, null)).toBeNull();
  });

  it("saves only a tab that has started, and compares views by value", () => {
    expect(viewToSave("ro-main", "sessions")).toEqual({ tab: "ro-main", panel: "sessions" });
    expect(viewToSave(null, "terminal")).toBeNull();
    expect(viewKey({ tab: "ro-main", panel: "terminal" })).toBe(
      viewKey(viewToSave("ro-main", "terminal")),
    );
    expect(viewKey({ tab: "ro-main", panel: "terminal" })).not.toBe(
      viewKey({ tab: "ro-main", panel: "details" }),
    );
    expect(viewKey(null)).toBe(viewKey({ tab: null, panel: null }));
  });
});
