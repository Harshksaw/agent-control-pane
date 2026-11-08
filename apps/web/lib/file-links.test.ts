import { describe, expect, it } from "vitest";

import {
  basename,
  dirname,
  fileHash,
  isMarkdown,
  readFileHash,
  resolveLink,
  slugify,
} from "./file-links";
import {
  MAX_FILE_TABS,
  activeTab,
  clampPaneShare,
  fileTabsReducer,
  noFileTabs,
  readPaneShare,
} from "./file-tabs";

const ROOT = "/home/ro-agent/projects/shop";
const README = `${ROOT}/README.md`;
const PLAN = `${ROOT}/docs/plan.md`;

describe("Markdown links (lib/file-links.ts)", () => {
  it("knows Markdown by name", () => {
    expect(isMarkdown("README.md")).toBe(true);
    expect(isMarkdown("notes.MARKDOWN")).toBe(true);
    expect(isMarkdown("main.go")).toBe(false);
    expect(isMarkdown("md")).toBe(false);
  });

  it("resolves relative links against the file's folder", () => {
    expect(resolveLink("docs/plan.md", README, ROOT)).toEqual({
      kind: "file",
      path: PLAN,
      anchor: null,
    });
    expect(resolveLink("./plan.md#steps", PLAN, ROOT)).toEqual({
      kind: "file",
      path: PLAN,
      anchor: "steps",
    });
    expect(resolveLink("../README.md", PLAN, ROOT)).toEqual({
      kind: "file",
      path: README,
      anchor: null,
    });
    expect(resolveLink("my%20notes.md?raw=1", README, ROOT)).toEqual({
      kind: "file",
      path: `${ROOT}/my notes.md`,
      anchor: null,
    });
  });

  it("resolves a leading slash against the Explorer's folder, as a repository's root", () => {
    expect(resolveLink("/docs/plan.md", README, ROOT)).toEqual({
      kind: "file",
      path: PLAN,
      anchor: null,
    });
  });

  it("never leaves the Explorer's folder", () => {
    expect(resolveLink("../../etc/passwd", README, ROOT)).toEqual({ kind: "blocked" });
    expect(resolveLink("/../../../etc/passwd", README, ROOT)).toEqual({ kind: "blocked" });
    expect(resolveLink("%2e%2e/%2e%2e/secret", README, ROOT)).toEqual({ kind: "blocked" });
  });

  it("keeps headings, web pages and nothing else", () => {
    expect(resolveLink("#install-steps", README, ROOT)).toEqual({
      kind: "anchor",
      id: "install-steps",
    });
    expect(resolveLink("https://example.com/x", README, ROOT)).toEqual({
      kind: "external",
      url: "https://example.com/x",
    });
    expect(resolveLink("mailto:a@b.c", README, ROOT).kind).toBe("external");
    for (const bad of [
      "javascript:alert(1)",
      "JAVASCRIPT:x",
      "data:text/html,x",
      "file:///etc/passwd",
      "//evil.example/x",
      "",
      "%zz",
    ]) {
      expect(resolveLink(bad, README, ROOT)).toEqual({ kind: "blocked" });
    }
  });

  it("slugs headings as GitHub does", () => {
    expect(slugify("Install Steps")).toBe("install-steps");
    expect(slugify("What's new? (v2)")).toBe("whats-new-v2");
    expect(slugify("Café déjà vu")).toBe("café-déjà-vu");
  });

  it("splits paths", () => {
    expect(dirname(PLAN)).toBe(`${ROOT}/docs`);
    expect(dirname("/README.md")).toBe("/");
    expect(basename(PLAN)).toBe("plan.md");
  });

  it("keeps the open file in the fragment, round trip", () => {
    const path = `${ROOT}/docs/a b&c=d#e.md`;
    const hash = fileHash(path);
    expect(hash.startsWith("#file=")).toBe(true);
    expect(readFileHash(hash)).toBe(path);
    expect(fileHash(null)).toBe("");
    expect(readFileHash("")).toBeNull();
    expect(readFileHash("#file=relative/path")).toBeNull();
    expect(readFileHash("#tab=terminal")).toBeNull();
  });
});

describe("file tabs (lib/file-tabs.ts)", () => {
  const open = (path: string, pin = false) =>
    ({ type: "open", path, name: basename(path), pin }) as const;

  it("replaces the unpinned tab, as an editor's preview tab", () => {
    let s = fileTabsReducer(noFileTabs, open(README));
    s = fileTabsReducer(s, open(PLAN));
    expect(s.tabs.map((t) => t.path)).toEqual([PLAN]);
    expect(s.active).toBe(PLAN);
  });

  it("keeps pinned tabs and adds after them", () => {
    let s = fileTabsReducer(noFileTabs, open(README, true));
    s = fileTabsReducer(s, open(PLAN));
    s = fileTabsReducer(s, open(`${ROOT}/a.txt`));
    expect(s.tabs.map((t) => [t.name, t.pinned])).toEqual([
      ["README.md", true],
      ["a.txt", false],
    ]);
    s = fileTabsReducer(s, { type: "pin", path: `${ROOT}/a.txt` });
    s = fileTabsReducer(s, open(PLAN));
    expect(s.tabs.map((t) => t.name)).toEqual(["README.md", "a.txt", "plan.md"]);
  });

  it("re-opening a file shows its tab and can pin it", () => {
    let s = fileTabsReducer(noFileTabs, open(README));
    s = fileTabsReducer(s, open(README, true));
    expect(s.tabs).toHaveLength(1);
    expect(activeTab(s)?.pinned).toBe(true);
  });

  it("closing the shown tab shows its neighbour", () => {
    let s = noFileTabs;
    for (const p of ["/a", "/b", "/c"]) s = fileTabsReducer(s, open(p, true));
    s = fileTabsReducer(s, { type: "activate", path: "/b" });
    s = fileTabsReducer(s, { type: "close", path: "/b" });
    expect(s.active).toBe("/c");
    s = fileTabsReducer(s, { type: "close", path: "/c" });
    expect(s.active).toBe("/a");
    s = fileTabsReducer(s, { type: "close", path: "/a" });
    expect(s).toEqual({ tabs: [], active: null });
  });

  it("caps the tabs, closing the oldest", () => {
    let s = noFileTabs;
    for (let i = 0; i <= MAX_FILE_TABS; i++) s = fileTabsReducer(s, open(`/f${i}`, true));
    expect(s.tabs).toHaveLength(MAX_FILE_TABS);
    expect(s.tabs[0]?.path).toBe("/f1");
    expect(s.active).toBe(`/f${MAX_FILE_TABS}`);
  });

  it("keeps the pane's width sensible", () => {
    expect(clampPaneShare(0.1)).toBe(0.25);
    expect(clampPaneShare(0.9)).toBe(0.75);
    expect(clampPaneShare(Number.NaN)).toBe(0.45);
    expect(readPaneShare(null)).toBe(0.45);
    expect(readPaneShare({ getItem: () => "0.6" })).toBe(0.6);
    expect(
      readPaneShare({
        getItem: () => {
          throw new Error("blocked");
        },
      }),
    ).toBe(0.45);
  });
});
