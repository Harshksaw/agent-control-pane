/**
 * Puts text on the clipboard. Plain http has no clipboard API, so there it
 * fills the copy event itself, which works only during a click or key. Focus
 * stays put: moving it would send the agent focus-out and focus-in when it
 * has asked for focus reports.
 */
export async function writeClipboard(text: string): Promise<void> {
  if (navigator.clipboard && window.isSecureContext) {
    await navigator.clipboard.writeText(text);
    return;
  }
  const fill = (ev: ClipboardEvent) => {
    ev.clipboardData?.setData("text/plain", text);
    ev.preventDefault();
    // xterm.js would fill it again from its own selection.
    ev.stopImmediatePropagation();
  };
  document.addEventListener("copy", fill, { capture: true });
  try {
    if (!document.execCommand("copy")) throw new Error("copy refused");
  } finally {
    document.removeEventListener("copy", fill, { capture: true });
  }
}
