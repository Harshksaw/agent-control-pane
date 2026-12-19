import type { TerminalSession, Worker, WorkerPanel } from "@ro/api-client";
import { type RefObject, useCallback, useEffect, useRef, useState } from "react";

import { api } from "../api";
import { VIEW_SAVE_MS, restoredPanel, restoredTab, viewKey, viewToSave } from "../workspace-view";

export interface RestoredView {
  /** Takes each polled answer; acts on the first only. */
  restore: (worker: Worker, sessions: TerminalSession[]) => void;
  /** True once the first answer was restored; nothing is saved before. */
  ready: boolean;
  /** The key of the view the control plane holds, to save only on a change. */
  saved: RefObject<string>;
}

/**
 * Workspace memory (D-078): the first answer selects the tab and panel the
 * owner last chose, on any device. A panel in the URL wins over the
 * remembered one. `useSaveWorkspaceView` saves later changes.
 */
export function useRestoreWorkspaceView({
  urlPanel,
  onSelectTab,
  onOpenPanel,
}: {
  urlPanel: string | null;
  onSelectTab: (key: string) => void;
  onOpenPanel: (panel: WorkerPanel) => void;
}): RestoredView {
  const initialPanel = useRef(urlPanel);
  const restored = useRef(false);
  const saved = useRef("");
  const [ready, setReady] = useState(false);

  const restore = useCallback(
    (w: Worker, s: TerminalSession[]) => {
      if (restored.current) return;
      restored.current = true;
      saved.current = viewKey(w.view);
      const tab = restoredTab(w.view, s);
      if (tab) onSelectTab(tab);
      const panel = restoredPanel(w.view, initialPanel.current);
      if (panel) onOpenPanel(panel);
      setReady(true);
    },
    [onSelectTab, onOpenPanel],
  );

  return { restore, ready, saved };
}

/** Saves the selected tab and panel once they settle, for every device (D-078). */
export function useSaveWorkspaceView(
  workerId: string,
  view: RestoredView,
  selectedTmux: string | null,
  panel: WorkerPanel,
): void {
  const { ready, saved } = view;
  useEffect(() => {
    if (!ready) return;
    const next = viewToSave(selectedTmux, panel);
    if (!next || viewKey(next) === saved.current) return;
    const timer = setTimeout(() => {
      saved.current = viewKey(next);
      api.setWorkerView(workerId, next).catch(() => {
        saved.current = "";
      });
    }, VIEW_SAVE_MS);
    return () => clearTimeout(timer);
  }, [ready, saved, selectedTmux, panel, workerId]);
}
