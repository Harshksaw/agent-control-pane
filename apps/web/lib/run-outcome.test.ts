import { describe, expect, it } from "vitest";

import { isActiveRun, runStatus } from "./run-outcome";

describe("runStatus", () => {
  it("names an active run by its state", () => {
    expect(runStatus({ state: "queued", outcome: null }).word).toBe("Queued");
    expect(runStatus({ state: "running", outcome: null }).word).toBe("Running");
    expect(runStatus({ state: "stopping", outcome: null })).toMatchObject({
      key: "stopping",
      word: "Stopping",
      active: true,
    });
  });

  it("names an ended run by its outcome", () => {
    const words = (["succeeded", "failed", "cancelled", "limit_reached", "lost"] as const).map(
      (outcome) => runStatus({ state: "ended", outcome }).word,
    );
    expect(words).toEqual(["Succeeded", "Failed", "Cancelled", "Limit reached", "Lost"]);
    expect(runStatus({ state: "ended", outcome: "succeeded" }).active).toBe(false);
  });

  it("gives every word a tone, so colour is never the only sign", () => {
    expect(runStatus({ state: "ended", outcome: "failed" }).tone).toBe("bad");
    expect(runStatus({ state: "ended", outcome: "limit_reached" }).tone).toBe("warn");
  });

  it("says Ended for an ended run without a known outcome", () => {
    expect(runStatus({ state: "ended", outcome: null })).toMatchObject({
      key: "ended",
      word: "Ended",
    });
  });
});

describe("isActiveRun", () => {
  it("is every state but ended", () => {
    expect(isActiveRun({ state: "queued" })).toBe(true);
    expect(isActiveRun({ state: "stopping" })).toBe(true);
    expect(isActiveRun({ state: "ended" })).toBe(false);
  });
});
