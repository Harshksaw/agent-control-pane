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
 * a Mac). A plain click would also fire at the end of a drag that selects the
 * URL to copy it.
 */
export function opensLink(
  ev: Pick<MouseEvent, "button" | "ctrlKey" | "metaKey">,
  isMac: boolean,
): boolean {
  return ev.button === 0 && (isMac ? ev.metaKey : ev.ctrlKey);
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
