import type { Worker } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import { isSidebarShortcut, sidebarOpenByDefault, sidebarOrder, workerHref } from "./sidebar";

function worker(id: string, display_name: string, status: Worker["status"]): Worker {
  return { id, display_name, status } as Worker;
}

describe("sidebarOrder", () => {
  it("puts online workers first, each group by name, case aside", () => {
    const list = [
      worker("w1", "zeta", "offline"),
      worker("w2", "beta", "online"),
      worker("w3", "Alpha", "offline"),
      worker("w4", "alpha", "online"),
    ];
    expect(sidebarOrder(list).map((w) => w.id)).toEqual(["w4", "w2", "w3", "w1"]);
  });

  it("breaks a tie on name by id, and leaves the input alone", () => {
    const list = [worker("w9", "box", "online"), worker("w1", "box", "online")];
    expect(sidebarOrder(list).map((w) => w.id)).toEqual(["w1", "w9"]);
    expect(list[0]!.id).toBe("w9");
  });
});

describe("sidebarOpenByDefault", () => {
  it("is expanded from 1280 px and collapsed below", () => {
    expect(sidebarOpenByDefault(1280)).toBe(true);
    expect(sidebarOpenByDefault(1440)).toBe(true);
    expect(sidebarOpenByDefault(1279)).toBe(false);
    expect(sidebarOpenByDefault(1024)).toBe(false);
  });
});

describe("workerHref", () => {
  it("opens the terminal, or the Details tab", () => {
    expect(workerHref("wrk_1")).toBe("/workers/wrk_1");
    expect(workerHref("wrk 1", "details")).toBe("/workers/wrk%201?tab=details");
  });
});

describe("isSidebarShortcut", () => {
  const key = (over: Partial<KeyboardEvent>) =>
    ({
      key: "b",
      metaKey: false,
      ctrlKey: false,
      shiftKey: false,
      altKey: false,
      target: null,
      ...over,
    }) as KeyboardEvent;

  it("is ⌘B or Ctrl-B", () => {
    expect(isSidebarShortcut(key({ metaKey: true }))).toBe(true);
    expect(isSidebarShortcut(key({ ctrlKey: true, key: "B" }))).toBe(true);
  });

  it("is nothing else", () => {
    expect(isSidebarShortcut(key({}))).toBe(false);
    expect(isSidebarShortcut(key({ ctrlKey: true, shiftKey: true }))).toBe(false);
    expect(isSidebarShortcut(key({ ctrlKey: true, altKey: true }))).toBe(false);
    expect(isSidebarShortcut(key({ ctrlKey: true, key: "k" }))).toBe(false);
  });

  it("never fires from inside a terminal (Ctrl-B is the tmux prefix)", () => {
    const inTerminal = { closest: (s: string) => (s === ".xterm" ? {} : null) };
    expect(
      isSidebarShortcut(key({ ctrlKey: true, target: inTerminal as unknown as EventTarget })),
    ).toBe(false);
  });
});
