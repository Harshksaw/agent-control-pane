import { describe, expect, it } from "vitest";

import { clipboardKey, safeLink } from "./terminal-keys";

const key = (k: string, mods: Partial<KeyboardEvent> = {}) => ({
  type: "keydown",
  key: k,
  ctrlKey: false,
  metaKey: false,
  shiftKey: false,
  altKey: false,
  ...mods,
});

describe("clipboardKey", () => {
  it("copies on Ctrl+C only when text is selected", () => {
    expect(clipboardKey(key("c", { ctrlKey: true }), true, false)).toBe("copy");
    expect(clipboardKey(key("c", { ctrlKey: true }), false, false)).toBeNull();
  });

  it("always copies on Ctrl+Shift+C", () => {
    expect(clipboardKey(key("C", { ctrlKey: true, shiftKey: true }), false, false)).toBe("copy");
  });

  it("pastes on Ctrl+V and Ctrl+Shift+V", () => {
    expect(clipboardKey(key("v", { ctrlKey: true }), false, false)).toBe("paste");
    expect(clipboardKey(key("V", { ctrlKey: true, shiftKey: true }), false, false)).toBe("paste");
  });

  it("uses Cmd on a Mac and leaves Ctrl to the agent", () => {
    expect(clipboardKey(key("c", { metaKey: true }), false, true)).toBe("copy");
    expect(clipboardKey(key("v", { metaKey: true }), false, true)).toBe("paste");
    expect(clipboardKey(key("c", { ctrlKey: true }), true, true)).toBeNull();
    expect(clipboardKey(key("v", { ctrlKey: true }), false, true)).toBeNull();
  });

  it("ignores key-up, other keys and Alt combinations", () => {
    expect(clipboardKey({ ...key("c", { ctrlKey: true }), type: "keyup" }, true, false)).toBeNull();
    expect(clipboardKey(key("d", { ctrlKey: true }), true, false)).toBeNull();
    expect(clipboardKey(key("c", { ctrlKey: true, altKey: true }), true, false)).toBeNull();
  });
});

describe("safeLink", () => {
  it("allows http and https", () => {
    expect(safeLink("https://example.com/a?b=1")).toBe("https://example.com/a?b=1");
    expect(safeLink("http://localhost:3000")).toBe("http://localhost:3000/");
  });

  it("refuses other schemes and junk", () => {
    expect(safeLink("javascript:alert(1)")).toBeNull();
    expect(safeLink("file:///etc/passwd")).toBeNull();
    expect(safeLink("not a url")).toBeNull();
  });
});
