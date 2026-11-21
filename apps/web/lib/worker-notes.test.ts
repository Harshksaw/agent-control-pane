import { describe, expect, it } from "vitest";

import {
  addTags,
  charCount,
  normalizeNotes,
  normalizeTag,
  notesProblem,
  notesSummary,
  notesUpdate,
  tagCounts,
  tagFromQuery,
  tagSuggestions,
} from "./worker-notes";

describe("tags", () => {
  it("normalises as the server does", () => {
    expect(normalizeTag("  Acme API  ")).toBe("acme-api");
    expect(normalizeTag("client/acme")).toBe("client/acme");
    expect(normalizeTag("v1.2_x")).toBe("v1.2_x");
    expect(normalizeTag("a  \t b")).toBe("a-b");
  });

  it("refuses what the server refuses", () => {
    expect(normalizeTag("")).toBeNull();
    expect(normalizeTag("-gpu")).toBeNull();
    expect(normalizeTag(".x")).toBeNull();
    expect(normalizeTag("gpu!")).toBeNull();
    expect(normalizeTag("é")).toBeNull();
    expect(normalizeTag("a".repeat(32))).toBe("a".repeat(32));
    expect(normalizeTag("a".repeat(33))).toBeNull();
  });

  it("adds comma-separated tags, dropping duplicates and keeping order", () => {
    expect(addTags(["gpu"], "Acme API, gpu,, x")).toEqual({
      tags: ["gpu", "acme-api", "x"],
      problem: null,
    });
    expect(addTags(["gpu"], "   ")).toEqual({ tags: ["gpu"], problem: null });
  });

  it("says which typed tag is refused, and the limit of 12", () => {
    const bad = addTags([], "ok, -bad");
    expect(bad.tags).toBeNull();
    expect(bad.problem).toMatch(/^"-bad": Tags are up to 32 characters/);
    const twelve = Array.from({ length: 12 }, (_, i) => `t${i}`);
    expect(addTags(twelve, "t0").tags).toEqual(twelve);
    expect(addTags(twelve, "t12")).toEqual({ tags: null, problem: "At most 12 tags." });
  });

  it("counts the tags in use, sorted", () => {
    expect(
      tagCounts([{ tags: ["gpu", "acme"] }, { tags: ["gpu"] }, { tags: [] }, {} as never]),
    ).toEqual([
      { tag: "acme", count: 1 },
      { tag: "gpu", count: 2 },
    ]);
  });

  it("reads ?tag= as a tag", () => {
    expect(tagFromQuery(null)).toBeNull();
    expect(tagFromQuery("GPU")).toBe("gpu");
    expect(tagFromQuery("not a tag!")).toBeNull();
  });

  it("suggests tags in use that are not chosen and match the start", () => {
    const inUse = ["acme-api", "client/acme", "gpu"];
    expect(tagSuggestions(inUse, ["gpu"], "")).toEqual(["acme-api", "client/acme"]);
    expect(tagSuggestions(inUse, [], "C")).toEqual(["client/acme"]);
    expect(tagSuggestions(inUse, [], "zz")).toEqual([]);
    expect(tagSuggestions(inUse, [], "", 1)).toEqual(["acme-api"]);
  });
});

describe("notes", () => {
  it("normalises line endings and trims", () => {
    expect(normalizeNotes("\r\n  Runs X.\r\nRepo in ~/x.\n\n")).toBe("Runs X.\nRepo in ~/x.");
  });

  it("counts characters as the server does", () => {
    expect(charCount("😀a")).toBe(2);
    expect(notesProblem("😀".repeat(4000))).toBeNull();
    expect(notesProblem("😀".repeat(4001))).toBe("At most 4000 characters.");
  });

  it("allows newline and tab but no other control character", () => {
    expect(notesProblem("a\n\tb")).toBeNull();
    expect(notesProblem("a\u0007b")).toMatch(/control characters/);
    expect(notesProblem("a\rb")).toMatch(/control characters/);
    expect(notesProblem("a\u0085b")).toMatch(/control characters/);
  });

  it("uses the first line as the summary", () => {
    expect(notesSummary(null)).toBeNull();
    expect(notesSummary("")).toBeNull();
    expect(notesSummary("Runs the API.\nRepo in ~/src.")).toBe("Runs the API.");
  });
});

describe("notesUpdate", () => {
  const worker = { tags: ["gpu"], notes: "Runs X." };

  it("sends nothing when nothing changed", () => {
    expect(notesUpdate(worker, ["gpu"], "  Runs X.\r\n")).toEqual({});
  });

  it("sends only the changed field", () => {
    expect(notesUpdate(worker, ["gpu", "x"], "Runs X.")).toEqual({ tags: ["gpu", "x"] });
    expect(notesUpdate(worker, ["gpu"], "Runs Y.")).toEqual({ notes: "Runs Y." });
  });

  it("clears with an empty list and null", () => {
    expect(notesUpdate(worker, [], "  ")).toEqual({ tags: [], notes: null });
    expect(notesUpdate({ tags: [], notes: null }, [], "")).toEqual({});
  });

  it("notices a reorder", () => {
    expect(notesUpdate({ tags: ["a", "b"], notes: null }, ["b", "a"], "")).toEqual({
      tags: ["b", "a"],
    });
  });
});
