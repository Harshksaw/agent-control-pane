import { describe, expect, it } from "vitest";

import { clipboardKey, copyPreview, opensLink, osc52Text, safeLink } from "./terminal-keys";

const key = (k: string, mods: Partial<KeyboardEvent> = {}) => ({
  type: "keydown",
  key: k,
  code: /^[a-z]$/i.test(k) ? `Key${k.toUpperCase()}` : "",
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

  it("goes by the physical key on a non-Latin layout", () => {
    expect(clipboardKey(key("с", { code: "KeyC", ctrlKey: true }), true, false)).toBe("copy");
    expect(clipboardKey(key("м", { code: "KeyV", ctrlKey: true }), false, false)).toBe("paste");
    expect(clipboardKey(key("в", { code: "KeyD", ctrlKey: true }), true, false)).toBeNull();
  });

  it("ignores key-up, other keys and Alt combinations", () => {
    expect(clipboardKey({ ...key("c", { ctrlKey: true }), type: "keyup" }, true, false)).toBeNull();
    expect(clipboardKey(key("d", { ctrlKey: true }), true, false)).toBeNull();
    expect(clipboardKey(key("c", { ctrlKey: true, altKey: true }), true, false)).toBeNull();
  });
});

describe("opensLink", () => {
  const click = (mods: Partial<MouseEvent> = {}) => ({
    button: 0,
    ctrlKey: false,
    metaKey: false,
    ...mods,
  });

  it("opens on Ctrl+click, or Cmd+click on a Mac", () => {
    expect(opensLink(click({ ctrlKey: true }), false)).toBe(true);
    expect(opensLink(click({ metaKey: true }), true)).toBe(true);
  });

  it("opens on a direct tap on touch screens without modifier keys", () => {
    expect(opensLink(click(), false, true)).toBe(true);
    expect(opensLink(click(), true, true)).toBe(true);
    // Non-zero mouse button still refused on touch
    expect(opensLink(click({ button: 1 }), false, true)).toBe(false);
  });

  it("ignores a plain click on desktop, which ends every drag-select", () => {
    expect(opensLink(click(), false)).toBe(false);
    expect(opensLink(click(), true)).toBe(false);
  });

  it("ignores the other buttons and the other platform's modifier", () => {
    expect(opensLink(click({ button: 1, ctrlKey: true }), false)).toBe(false);
    expect(opensLink(click({ button: 2, ctrlKey: true }), false)).toBe(false);
    expect(opensLink(click({ ctrlKey: true }), true)).toBe(false);
    expect(opensLink(click({ metaKey: true }), false)).toBe(false);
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

describe("osc52Text", () => {
  const b64 = (text: string) => btoa(String.fromCharCode(...new TextEncoder().encode(text)));

  it("decodes the text to copy, UTF-8 included", () => {
    expect(osc52Text(`c;${b64("hello")}`)).toBe("hello");
    expect(osc52Text(`;${b64("naïve → ✓")}`)).toBe("naïve → ✓");
  });

  it("refuses a read, a clear and junk", () => {
    expect(osc52Text("c;?")).toBeNull();
    expect(osc52Text("c;")).toBeNull();
    expect(osc52Text("c;not base64!")).toBeNull();
    expect(osc52Text("no-separator")).toBeNull();
  });

  it("refuses a payload too large to be a copy", () => {
    expect(osc52Text(`c;${"A".repeat(4 * 1024 * 1024 + 4)}`)).toBeNull();
  });
});

describe("copyPreview", () => {
  it("shows a short line whole", () => {
    expect(copyPreview("npm test")).toBe('"npm test"');
  });

  it("reads CRLF and a final newline as a terminal writes them", () => {
    expect(copyPreview("one\r\ntwo\r\n")).toBe('"one" (2 lines)');
    expect(copyPreview("one\n")).toBe('"one"');
  });

  it("cuts a long first line and counts the lines", () => {
    expect(copyPreview(`${"x".repeat(70)}\nsecond\nthird`, 10)).toBe('"xxxxxxxxxx…" (3 lines)');
  });
});
