import { describe, expect, it } from "vitest";

import {
  formatClock,
  formatFullTime,
  formatTimeAgo,
  formatWhen,
  formatWhenPhrase,
  parseTime,
} from "./time";

// Local times, so the expectations hold in any time zone.
const now = new Date(2026, 10, 16, 14, 55, 30).getTime();
const at = (d: number, h: number, m: number, y = 2026, mo = 10) =>
  new Date(y, mo, d, h, m).getTime();

describe("formatWhen", () => {
  it("is relative under an hour", () => {
    expect(formatWhen(now - 2_000, now)).toBe("just now");
    expect(formatWhen(now - 4_000 - 1_000, now)).toBe("5s ago");
    expect(formatWhen(now - 23 * 60_000, now)).toBe("23 min ago");
    expect(formatWhen(now - 59 * 60_000, now)).toBe("59 min ago");
  });

  it("counts a time ahead of now as now", () => {
    expect(formatWhen(now + 30_000, now)).toBe("just now");
  });

  it("shows the time today, 24-hour", () => {
    expect(formatWhen(at(16, 9, 5), now, "en-US")).toBe("09:05");
    expect(formatWhen(at(16, 0, 10), now, "en-GB")).toBe("00:10");
  });

  it("says Yesterday, across a month end too", () => {
    expect(formatWhen(at(15, 15, 5), now, "en-GB")).toBe("Yesterday 15:05");
    const firstOfMonth = new Date(2026, 11, 1, 8, 0).getTime();
    expect(formatWhen(at(30, 23, 50), firstOfMonth, "en-GB")).toBe("Yesterday 23:50");
  });

  it("shows the date before that, with the year only when it differs", () => {
    expect(formatWhen(at(14, 15, 5), now, "en-GB")).toBe("14 Nov 15:05");
    expect(formatWhen(at(14, 15, 5), now, "en-US")).toBe("Nov 14 15:05");
    expect(formatWhen(at(16, 15, 5, 2025, 9), now, "en-GB")).toBe("16 Oct 2025 15:05");
  });

  it("is empty for an unreadable time", () => {
    expect(formatWhen(Number.NaN, now)).toBe("");
    expect(formatWhen(parseTime(null), now)).toBe("");
  });
});

describe("formatClock and formatFullTime", () => {
  it("uses a 24-hour clock in every locale", () => {
    expect(formatClock(at(16, 15, 5), { locale: "en-US" })).toBe("15:05");
    expect(
      formatClock(new Date(2026, 10, 16, 15, 5, 7).getTime(), { seconds: true, locale: "en-US" }),
    ).toBe("15:05:07");
    const full = formatFullTime(new Date(2026, 10, 16, 15, 5, 7).getTime(), "en-US");
    expect(full).toContain("15:05:07");
    expect(full).toContain("2026");
    expect(full).not.toMatch(/[AP]M/);
  });
});

describe("formatTimeAgo", () => {
  it("keeps going past an hour", () => {
    expect(formatTimeAgo(now - 3 * 3_600_000, now)).toBe("3h ago");
    expect(formatTimeAgo(now - 50 * 3_600_000, now)).toBe("2d ago");
  });
});

describe("formatWhenPhrase", () => {
  it("reads after a verb", () => {
    expect(formatWhenPhrase(now - 4 * 60_000, now)).toBe("4 min ago");
    expect(formatWhenPhrase(at(16, 10, 32), now, "en-GB")).toBe("at 10:32");
    expect(formatWhenPhrase(at(15, 15, 5), now, "en-GB")).toBe("yesterday at 15:05");
    expect(formatWhenPhrase(at(14, 15, 5), now, "en-GB")).toBe("on 14 Nov at 15:05");
    expect(formatWhenPhrase(Number.NaN, now)).toBe("");
  });
});
