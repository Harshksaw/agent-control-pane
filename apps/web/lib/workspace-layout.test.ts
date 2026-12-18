import { describe, expect, it } from "vitest";

import {
  explorerMode,
  isTerminalTarget,
  railOpenByDefault,
  readStoredToggle,
  workspaceShortcut,
  writeStoredToggle,
} from "./workspace-layout";

function memoryStorage() {
  const items = new Map<string, string>();
  return {
    items,
    getItem: (k: string) => items.get(k) ?? null,
    setItem: (k: string, v: string) => void items.set(k, v),
  };
}

const throwing = {
  getItem: () => {
    throw new Error("SecurityError");
  },
  setItem: () => {
    throw new Error("QuotaExceededError");
  },
};

// Stands in for a DOM element: inside a terminal or not.
const el = (inTerminal: boolean) => ({ closest: () => (inTerminal ? {} : null) });

const key = (
  k: string,
  mods: Partial<Record<"meta" | "ctrl" | "shift" | "alt", boolean>> = {},
  inTerminal = false,
) => ({
  key: k,
  metaKey: !!mods.meta,
  ctrlKey: !!mods.ctrl,
  shiftKey: !!mods.shift,
  altKey: !!mods.alt,
  target: el(inTerminal) as unknown as EventTarget,
});

describe("rail default", () => {
  it("starts open from 1440 px and closed below", () => {
    expect(railOpenByDefault(1920)).toBe(true);
    expect(railOpenByDefault(1440)).toBe(true);
    expect(railOpenByDefault(1439)).toBe(false);
    expect(railOpenByDefault(1024)).toBe(false);
  });
});

describe("stored toggles", () => {
  it("round-trips a choice and reports none when unset", () => {
    const s = memoryStorage();
    expect(readStoredToggle(s, "k")).toBeNull();
    writeStoredToggle(s, "k", false);
    expect(readStoredToggle(s, "k")).toBe(false);
    writeStoredToggle(s, "k", true);
    expect(readStoredToggle(s, "k")).toBe(true);
  });

  it("ignores a value it did not write", () => {
    const s = memoryStorage();
    s.items.set("k", "true");
    expect(readStoredToggle(s, "k")).toBeNull();
  });

  it("survives storage that throws or is missing", () => {
    expect(readStoredToggle(throwing, "k")).toBeNull();
    expect(writeStoredToggle(throwing, "k", true)).toBe(false);
    expect(readStoredToggle(null, "k")).toBeNull();
    expect(writeStoredToggle(null, "k", true)).toBe(false);
    expect(writeStoredToggle(memoryStorage(), "k", true)).toBe(true);
  });
});

describe("workspace shortcuts", () => {
  it("maps ⌘. and Ctrl-. to the rail", () => {
    expect(workspaceShortcut(key(".", { meta: true }))).toBe("rail");
    expect(workspaceShortcut(key(".", { ctrl: true }))).toBe("rail");
  });

  it("maps ⌘⇧F and Ctrl-Shift-F to focus mode", () => {
    expect(workspaceShortcut(key("F", { meta: true, shift: true }))).toBe("focus");
    expect(workspaceShortcut(key("f", { ctrl: true, shift: true }))).toBe("focus");
  });

  it("leaves other keys alone", () => {
    expect(workspaceShortcut(key("."))).toBeNull();
    expect(workspaceShortcut(key("f", { ctrl: true }))).toBeNull();
    expect(workspaceShortcut(key(".", { ctrl: true, alt: true }))).toBeNull();
    expect(workspaceShortcut(key("Escape"))).toBeNull();
  });

  it("never acts on keys typed into the terminal", () => {
    expect(workspaceShortcut(key(".", { ctrl: true }, true))).toBeNull();
    expect(workspaceShortcut(key("f", { ctrl: true, shift: true }, true))).toBeNull();
  });
});

describe("terminal target", () => {
  it("recognises an element inside .xterm and nothing else", () => {
    expect(isTerminalTarget(el(true) as unknown as EventTarget)).toBe(true);
    expect(isTerminalTarget(el(false) as unknown as EventTarget)).toBe(false);
    expect(isTerminalTarget(null)).toBe(false);
    expect(isTerminalTarget({} as EventTarget)).toBe(false);
  });
});

describe("explorerMode", () => {
  const base = {
    terminalTab: true,
    inFocus: false,
    wide: true as boolean | null,
    explorerOpen: true as boolean | null,
    drawerOpen: false,
  };

  it("is a panel from 1024 px while open, else nowhere", () => {
    expect(explorerMode(base)).toBe("panel");
    expect(explorerMode({ ...base, explorerOpen: false })).toBeNull();
    expect(explorerMode({ ...base, explorerOpen: null })).toBeNull();
    // The drawer belongs to narrow screens.
    expect(explorerMode({ ...base, explorerOpen: false, drawerOpen: true })).toBeNull();
  });

  it("is a drawer below 1024 px once opened", () => {
    expect(explorerMode({ ...base, wide: false })).toBeNull();
    expect(explorerMode({ ...base, wide: false, drawerOpen: true })).toBe("drawer");
  });

  it("is nowhere on other tabs, in focus mode, or before the width is known", () => {
    expect(explorerMode({ ...base, terminalTab: false })).toBeNull();
    expect(explorerMode({ ...base, inFocus: true })).toBeNull();
    expect(explorerMode({ ...base, wide: null, drawerOpen: true })).toBeNull();
  });
});
