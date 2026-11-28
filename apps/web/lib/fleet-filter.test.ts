import { describe, expect, it } from "vitest";
import type { TerminalSession, Worker } from "@ro/api-client";

import { filterFromQuery, fleetHref, matchesFilter } from "./fleet-filter";

describe("the fleet filter in the URL (§11.1)", () => {
  it("reads ?filter=, anything unknown as all", () => {
    expect(filterFromQuery("online")).toBe("online");
    expect(filterFromQuery("running")).toBe("running");
    expect(filterFromQuery("offline")).toBe("offline");
    expect(filterFromQuery(null)).toBe("all");
    expect(filterFromQuery("busy")).toBe("all");
  });

  it("writes the filter and the tag, leaving out all and none", () => {
    expect(fleetHref("all", null)).toBe("/");
    expect(fleetHref("offline", null)).toBe("/?filter=offline");
    expect(fleetHref("all", "gpu")).toBe("/?tag=gpu");
    expect(fleetHref("running", "gpu box")).toBe("/?filter=running&tag=gpu+box");
  });

  it("matches running by the cards' rule", () => {
    const online = { status: "online" } as Worker;
    const offline = { status: "offline" } as Worker;
    const running = [{ status: "running" }] as TerminalSession[];
    expect(matchesFilter(online, running, "running")).toBe(true);
    expect(matchesFilter(online, [], "running")).toBe(false);
    expect(matchesFilter(offline, running, "running")).toBe(false);
    expect(matchesFilter(offline, [], "offline")).toBe(true);
    expect(matchesFilter(offline, [], "online")).toBe(false);
    expect(matchesFilter(offline, [], "all")).toBe(true);
  });
});
