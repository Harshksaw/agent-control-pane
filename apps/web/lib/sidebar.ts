// The sidebar's rules (dashboard spec §11.1, U13). Pure, so they are tested
// without a browser.

import type { Worker } from "@ro/api-client";

import { isTerminalTarget } from "./workspace-layout";

/** Below this width there is no sidebar; the top bar's menu button opens it as a drawer. */
export const SIDEBAR_MIN_WIDTH_PX = 1024;
/** From this width the sidebar starts expanded; from 1024 px to here, collapsed. */
export const SIDEBAR_OPEN_WIDTH_PX = 1280;
/** The choice kept per browser (D-031). */
export const SIDEBAR_KEY = "ro.shell.sidebar";

export function sidebarOpenByDefault(viewportWidthPx: number): boolean {
  return viewportWidthPx >= SIDEBAR_OPEN_WIDTH_PX;
}

/** Online first, then offline; each by name, then id so the order never jumps. */
export function sidebarOrder(workers: readonly Worker[]): Worker[] {
  const rank = (w: Worker) => (w.status === "online" ? 0 : 1);
  return [...workers].sort(
    (a, b) =>
      rank(a) - rank(b) ||
      a.display_name.localeCompare(b.display_name, undefined, { sensitivity: "base" }) ||
      a.id.localeCompare(b.id),
  );
}

/** A worker's workspace, on its terminal or its Details tab. */
export function workerHref(id: string, tab: "terminal" | "details" = "terminal"): string {
  const base = `/workers/${encodeURIComponent(id)}`;
  return tab === "terminal" ? base : `${base}?tab=${tab}`;
}

/**
 * `⌘B` / `Ctrl-B` toggles the sidebar, never from inside a terminal:
 * `Ctrl-B` is the tmux prefix there, and every key belongs to the agent.
 */
export function isSidebarShortcut(
  e: Pick<KeyboardEvent, "key" | "metaKey" | "ctrlKey" | "shiftKey" | "altKey" | "target">,
): boolean {
  if (isTerminalTarget(e.target)) return false;
  if (!(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return false;
  return e.key.toLowerCase() === "b";
}
