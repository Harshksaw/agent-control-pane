/** What the browser terminal does with a key instead of sending it to the agent. */
export type ClipboardKey = "copy" | "paste" | null;

type Key = Pick<
  KeyboardEvent,
  "type" | "key" | "code" | "ctrlKey" | "metaKey" | "shiftKey" | "altKey"
>;

/**
 * Picks out the clipboard shortcuts xterm.js would otherwise send to the
 * agent as control bytes.
 *
 * - Copy: Cmd+C on a Mac; Ctrl+C elsewhere, but only with a selection, so a
 *   bare Ctrl+C still interrupts the agent. Ctrl+Shift+C always copies.
 * - Paste: Cmd+V on a Mac; Ctrl+V or Ctrl+Shift+V elsewhere. A Mac's Ctrl+V
 *   still reaches the agent as ^V.
 */
export function clipboardKey(ev: Key, hasSelection: boolean, isMac: boolean): ClipboardKey {
  if (ev.type !== "keydown" || ev.altKey) return null;
  const mod = isMac ? ev.metaKey && !ev.ctrlKey : ev.ctrlKey && !ev.metaKey;
  if (!mod) return null;
  // On a non-Latin layout ev.key is, say, Cyrillic "с"; the browser's own
  // shortcuts go by the physical key, so these do too.
  const key = /^[a-z]$/i.test(ev.key)
    ? ev.key.toLowerCase()
    : ev.code.replace(/^Key/, "").toLowerCase();
  if (key === "c") return ev.shiftKey || isMac || hasSelection ? "copy" : null;
  if (key === "v") return "paste";
  return null;
}

/**
 * Reports whether a click on a link opens it: a left click with Ctrl (Cmd on
 * a Mac), or on a touch/coarse pointer device, a direct tap with no modifier keys.
 * A plain click on desktop would also fire at the end of a drag that selects the
 * URL to copy it.
 */
export function opensLink(
  ev: Pick<MouseEvent, "button" | "ctrlKey" | "metaKey">,
  isMac: boolean,
  isCoarse = false,
): boolean {
  if (ev.button !== 0) return false;
  if (isMac ? ev.metaKey : ev.ctrlKey) return true;
  return isCoarse && !ev.ctrlKey && !ev.metaKey;
}

/**
 * Returns the URL to open for a link in terminal output, or null. Only http
 * and https open: the bytes come from the agent, and a javascript: or file:
 * link must not run in the dashboard's origin.
 */
export function safeLink(uri: string): string | null {
  try {
    const url = new URL(uri);
    return url.protocol === "http:" || url.protocol === "https:" ? url.href : null;
  } catch {
    return null;
  }
}

/** The largest OSC 52 payload taken, in base64 characters (3 MiB of text). */
const OSC52_MAX = 4 * 1024 * 1024;

/**
 * Returns the text an OSC 52 sequence asks to copy, or null. Its data is
 * "targets;base64". A "?" asks to read the clipboard, which the agent must
 * never see, so it is refused like an empty payload (clear) or one that does
 * not decode.
 */
export function osc52Text(data: string): string | null {
  const sep = data.indexOf(";");
  if (sep < 0) return null;
  const b64 = data.slice(sep + 1);
  if (b64 === "" || b64 === "?" || b64.length > OSC52_MAX) return null;
  try {
    const bin = atob(b64);
    return new TextDecoder().decode(Uint8Array.from(bin, (c) => c.charCodeAt(0)));
  } catch {
    return null;
  }
}

/**
 * Describes text waiting to be copied, so the user sees what a click puts on
 * the clipboard: its first line, cut short, and how many lines there are.
 */
export function copyPreview(text: string, width = 60): string {
  const lines = text.replace(/\r?\n$/, "").split(/\r?\n/);
  const first = lines[0] ?? "";
  const head = first.length > width ? `${first.slice(0, width)}…` : first;
  return lines.length > 1 ? `"${head}" (${lines.length} lines)` : `"${head}"`;
}
