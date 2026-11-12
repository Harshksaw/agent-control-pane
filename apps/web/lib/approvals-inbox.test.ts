import type { PendingApproval } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import {
  answeredText,
  badgeText,
  firstLine,
  pruneAnswered,
  timeLeft,
  waiting,
} from "./approvals-inbox";

function pending(id: string): PendingApproval {
  return {
    id,
    execution_id: "exec_1",
    title: "npm test",
    kind: "execute",
    paths: [],
    asked_at: "2026-11-11T09:00:00Z",
    expires_at: "2026-11-11T09:30:00Z",
    outcome: null,
    decided_by: null,
    decided_at: null,
    run_id: "arun_1",
    run_task: "Fix the test",
  };
}

describe("waiting", () => {
  it("leaves out what this page answered", () => {
    const list = [pending("a"), pending("b"), pending("c")];
    expect(waiting(list, new Map([["b", "deny"]])).map((a) => a.id)).toEqual(["a", "c"]);
  });

  it("keeps everything when nothing was answered", () => {
    expect(waiting([pending("a")], new Map())).toHaveLength(1);
  });
});

describe("pruneAnswered", () => {
  it("forgets answers the list no longer has and keeps the rest", () => {
    const answered = new Map([
      ["a", "allow_once" as const],
      ["gone", "deny" as const],
    ]);
    expect([...pruneAnswered([pending("a"), pending("b")], answered)]).toEqual([
      ["a", "allow_once"],
    ]);
  });
});

describe("badgeText", () => {
  it("is empty at zero and caps at 99+", () => {
    expect(badgeText(0)).toBe("");
    expect(badgeText(-1)).toBe("");
    expect(badgeText(7)).toBe("7");
    expect(badgeText(99)).toBe("99");
    expect(badgeText(100)).toBe("99+");
  });
});

describe("timeLeft", () => {
  const now = Date.parse("2026-11-11T09:00:00Z");
  it("counts down in seconds, minutes and hours", () => {
    expect(timeLeft("2026-11-11T09:00:42Z", now)).toBe("42s left");
    expect(timeLeft("2026-11-11T09:04:05Z", now)).toBe("4m 05s left");
    expect(timeLeft("2026-11-11T10:07:00Z", now)).toBe("1h 07m left");
  });

  it("says Expired at or past the time, and for a bad date", () => {
    expect(timeLeft("2026-11-11T09:00:00Z", now)).toBe("Expired");
    expect(timeLeft("2026-11-11T08:59:00Z", now)).toBe("Expired");
    expect(timeLeft("not a date", now)).toBe("Expired");
  });
});

describe("firstLine", () => {
  it("takes the first non-blank line, trimmed", () => {
    expect(firstLine("\n  Fix the date test  \nthen run it")).toBe("Fix the date test");
    expect(firstLine("")).toBe("");
  });
});

describe("answeredText", () => {
  it("says the answer and whether it reached the worker", () => {
    expect(answeredText("allow_once", true)).toBe("Allowed once: sent to the worker");
    expect(answeredText("deny", false)).toBe("Denied: sent when the worker reconnects");
  });
});
