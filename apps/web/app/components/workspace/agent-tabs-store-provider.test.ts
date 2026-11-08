import { createElement } from "react";
import { renderToString } from "react-dom/server";
import { describe, expect, it } from "vitest";

import { AgentTabsStoreProvider, useAgentTabsStore } from "./agent-tabs-store-provider";

function Snapshot() {
  const selected = useAgentTabsStore((state) => state.tabs.selected);
  const persisted = useAgentTabsStore(
    (state) => state.tabs.dismissed.length + state.tabs.byHome.length,
  );
  return createElement("output", null, `${selected ?? "none"}:${persisted}`);
}

function render(workerId: string): string {
  return renderToString(
    createElement(AgentTabsStoreProvider, { workerId }, createElement(Snapshot)),
  );
}

describe("AgentTabsStoreProvider", () => {
  it("uses the same empty initial snapshot for every server/client scope", () => {
    expect(render("worker_a")).toBe("<output>none:0</output>");
    expect(render("worker_a")).toBe("<output>none:0</output>");
    expect(render("worker_b")).toBe("<output>none:0</output>");
  });
});
