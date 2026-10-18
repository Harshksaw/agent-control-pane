import { describe, expect, it } from "vitest";

import {
  ICON_COLORS,
  ICON_GLYPHS,
  defaultIcon,
  iconOf,
  nameProblem,
  randomName,
} from "./worker-appearance";

describe("worker icons", () => {
  it("lists every glyph and colour once, in the API's order", () => {
    expect(ICON_GLYPHS).toHaveLength(24);
    expect(new Set(ICON_GLYPHS).size).toBe(24);
    expect(ICON_GLYPHS[0]).toBe("server");
    expect(ICON_COLORS).toEqual([
      "red",
      "orange",
      "amber",
      "emerald",
      "teal",
      "sky",
      "violet",
      "pink",
    ]);
  });

  it("derives the same valid icon from an id every time", () => {
    const id = "worker_01jabcdefghjkmnpqrstvwxyz0";
    const icon = defaultIcon(id);
    expect(defaultIcon(id)).toEqual(icon);
    expect(ICON_GLYPHS).toContain(icon.glyph);
    expect(ICON_COLORS).toContain(icon.color);
  });

  it("spreads derived icons across glyphs and colours", () => {
    const icons = Array.from({ length: 200 }, (_, i) => defaultIcon(`worker_${i}`));
    expect(new Set(icons.map((i) => i.glyph)).size).toBeGreaterThan(12);
    expect(new Set(icons.map((i) => i.color)).size).toBe(8);
  });

  it("prefers the owner's icon over the derived one", () => {
    expect(iconOf({ id: "worker_x", icon: { glyph: "cat", color: "pink" } })).toEqual({
      glyph: "cat",
      color: "pink",
    });
    expect(iconOf({ id: "worker_x", icon: null })).toEqual(defaultIcon("worker_x"));
  });
});

describe("worker names", () => {
  it("makes adjective-animal names", () => {
    for (let i = 0; i < 100; i++) expect(randomName()).toMatch(/^[a-z]+-[a-z]+$/);
    expect(randomName(() => 0)).toBe("agile-badger");
    expect(randomName(() => 0.999)).toBe("zesty-zebra");
  });

  it("accepts what the API accepts and explains the rest", () => {
    expect(nameProblem("build-box")).toBeNull();
    expect(nameProblem("  spaced  ")).toBeNull();
    expect(nameProblem("東京のマシン")).toBeNull();
    expect(nameProblem("a".repeat(64))).toBeNull();
    expect(nameProblem("")).toMatch(/Enter a name/);
    expect(nameProblem("   ")).toMatch(/Enter a name/);
    expect(nameProblem("a".repeat(65))).toMatch(/64/);
    expect(nameProblem("tab\there")).toMatch(/control/);
  });
});
