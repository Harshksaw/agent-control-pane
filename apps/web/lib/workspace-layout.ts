// Layout rules for the worker workspace (spec §11.2): when the right rail
// starts open, how its state is stored, and which keys toggle it and focus
// mode. Pure functions, so they are tested without a browser.

import type { FileTree } from "./hooks/use-file-tree";

/** Below this width the rail is absent (§5.3). */
export const RAIL_MIN_WIDTH_PX = 1024;
/** From this width the rail starts open; between the two it starts closed. */
export const RAIL_OPEN_WIDTH_PX = 1440;

export const RAIL_KEY = "ro.workspace.rail";
export const RAIL_MACHINE_KEY = "ro.workspace.rail.machine";
export const RAIL_ACTIVITY_KEY = "ro.workspace.rail.activity";
export const RAIL_UPDATE_KEY = "ro.workspace.rail.update";
export const RAIL_NOTES_KEY = "ro.workspace.rail.notes";

export function railOpenByDefault(viewportWidthPx: number): boolean {
  return viewportWidthPx >= RAIL_OPEN_WIDTH_PX;
}

type ReadableStorage = Pick<Storage, "getItem">;
type WritableStorage = Pick<Storage, "setItem">;

/** The stored choice, or null when there is none or storage is unavailable. */
export function readStoredToggle(storage: ReadableStorage | null, key: string): boolean | null {
  try {
    const v = storage?.getItem(key);
    if (v === "1") return true;
    if (v === "0") return false;
  } catch {
    // Private windows and blocked site data throw; fall back to the default.
  }
  return null;
}

/** Whether the choice was stored; false when storage is missing or throws. */
export function writeStoredToggle(
  storage: WritableStorage | null,
  key: string,
  value: boolean,
): boolean {
  if (!storage) return false;
  try {
    storage.setItem(key, value ? "1" : "0");
    return true;
  } catch {
    // Same as above: the choice then lasts only for this page.
    return false;
  }
}

/**
 * Whether a key event started inside a terminal. Every key typed there
 * belongs to the agent (`Ctrl-B` is the tmux prefix), so page shortcuts
 * never act on it. xterm takes keys through a textarea inside `.xterm`.
 */
export function isTerminalTarget(target: EventTarget | null): boolean {
  const el = target as { closest?: (selector: string) => unknown } | null;
  return typeof el?.closest === "function" && el.closest(".xterm") !== null;
}

/** Where the Explorer shows: a panel at 1024 px and up, a drawer below, or not at all. */
export interface ExplorerView {
  mode: "panel" | "drawer" | null;
  tree: FileTree;
  /** The selected agent's last output: the Explorer refreshes when it goes idle. */
  lastOutputUnixMs: number | undefined;
  /** Collapses the panel or closes the drawer. */
  onClose: () => void;
}

/**
 * Where the Explorer shows (spec §4.6): a panel from 1024 px when it is
 * open, a drawer below that when the Files button opened it, and nowhere on
 * other tabs, in focus mode, or before the width is known.
 */
export function explorerMode({
  terminalTab,
  inFocus,
  wide,
  explorerOpen,
  drawerOpen,
}: {
  terminalTab: boolean;
  inFocus: boolean;
  wide: boolean | null;
  explorerOpen: boolean | null;
  drawerOpen: boolean;
}): "panel" | "drawer" | null {
  if (!terminalTab || inFocus || wide === null) return null;
  if (wide) return explorerOpen === true ? "panel" : null;
  return drawerOpen ? "drawer" : null;
}

export type WorkspaceShortcut = "rail" | "focus";

/** `⌘.` / `Ctrl-.` toggles the rail; `⌘⇧F` / `Ctrl-Shift-F` toggles focus mode. */
export function workspaceShortcut(
  e: Pick<KeyboardEvent, "key" | "metaKey" | "ctrlKey" | "shiftKey" | "altKey" | "target">,
): WorkspaceShortcut | null {
  if (isTerminalTarget(e.target)) return null;
  if (!(e.metaKey || e.ctrlKey) || e.altKey) return null;
  if (e.key === "." && !e.shiftKey) return "rail";
  if (e.key.toLowerCase() === "f" && e.shiftKey) return "focus";
  return null;
}
