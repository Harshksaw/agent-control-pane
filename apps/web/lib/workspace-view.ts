// Workspace memory (D-078): the tab and panel the owner last selected on a
// worker's page, kept by the control plane so any device opens the page
// where the owner left it. Pure, so it is tested without a browser.

import type { TerminalSession, WorkerPanel, WorkerView } from "@ro/api-client";

/** How long the selection must stay put before it is saved. */
export const VIEW_SAVE_MS = 1000;

const PANELS: readonly WorkerPanel[] = ["terminal", "activity", "sessions", "details"];

/**
 * The tab to select on the first load: the remembered one, if a session
 * still runs or ran in it. A tab's key is its tmux name once it has a
 * session, so the key is the remembered name. Otherwise null, and the
 * first tab is selected as before.
 */
export function restoredTab(
  view: WorkerView | null | undefined,
  sessions: TerminalSession[],
): string | null {
  const tab = view?.tab;
  return tab && sessions.some((s) => s.tmux_name === tab) ? tab : null;
}

/**
 * The panel to open on the first load: the remembered one, unless the URL
 * names one (a link wins) or it is the terminal, which needs no change.
 */
export function restoredPanel(
  view: WorkerView | null | undefined,
  urlPanel: string | null,
): WorkerPanel | null {
  const panel = view?.panel;
  if (urlPanel || !panel || panel === "terminal" || !PANELS.includes(panel)) return null;
  return panel;
}

/**
 * The view to save, or null when there is nothing to save yet: a tab that
 * has not started has no tmux name, and saving it would forget the last
 * real one.
 */
export function viewToSave(tmuxName: string | null, panel: WorkerPanel): WorkerView | null {
  return tmuxName ? { tab: tmuxName, panel } : null;
}

/** A key that is equal for equal views, to save only on a change. */
export function viewKey(view: WorkerView | null | undefined): string {
  return `${view?.tab ?? ""}\u0000${view?.panel ?? ""}`;
}
