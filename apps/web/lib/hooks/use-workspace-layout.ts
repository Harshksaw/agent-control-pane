import { useCallback, useEffect, useState } from "react";

import { EXPLORER_KEY, EXPLORER_PANEL_MIN_WIDTH_PX } from "../file-browser";
import {
  RAIL_KEY,
  RAIL_MIN_WIDTH_PX,
  explorerMode,
  railOpenByDefault,
  workspaceShortcut,
} from "../workspace-layout";
import { useMediaQuery } from "./use-media-query";
import { usePersistedToggle } from "./use-persisted-toggle";

const railDefault = () => railOpenByDefault(window.innerWidth);
const explorerDefault = () => true;
const WIDE_QUERY = `(min-width: ${EXPLORER_PANEL_MIN_WIDTH_PX}px)`;

// The page has one terminal; give it the keyboard after the layout changes.
function focusTerminal() {
  requestAnimationFrame(() => {
    document.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea")?.focus();
  });
}

export interface WorkspaceLayout {
  railOpen: boolean | null;
  setRailOpen: (open: boolean) => void;
  explorerOpen: boolean | null;
  setExplorerOpen: (open: boolean) => void;
  setDrawerOpen: (open: boolean) => void;
  /** Where the Explorer shows now. */
  explorerMode: "panel" | "drawer" | null;
  /** A live terminal is on screen, so focus mode can start. */
  canFocus: boolean;
  inFocus: boolean;
  toggleFocus: () => void;
}

/**
 * The workspace's layout (§11.2): the rail is kept per browser; focus mode
 * lasts the visit and needs a live terminal on screen. The Explorer (spec
 * §4.6) is a panel from 1024 px, kept per browser like the rail; below
 * that a drawer the Files button opens. Also the rail and focus shortcuts.
 */
export function useWorkspaceLayout({
  terminalTab,
  canFocus,
}: {
  terminalTab: boolean;
  canFocus: boolean;
}): WorkspaceLayout {
  const [railOpen, setRailOpen] = usePersistedToggle(RAIL_KEY, railDefault);
  const [focusMode, setFocusMode] = useState(false);
  const [explorerOpen, setExplorerOpen] = usePersistedToggle(EXPLORER_KEY, explorerDefault);
  const wide = useMediaQuery(WIDE_QUERY);
  const [drawerOpen, setDrawerOpen] = useState(false);
  // The drawer belongs to narrow screens; widening the window ends it.
  if (wide && drawerOpen) setDrawerOpen(false);

  // Ended for good, not paused: a reconnect must not bring it back unasked.
  if (focusMode && !canFocus) setFocusMode(false);
  const inFocus = focusMode && canFocus;

  const toggleFocus = useCallback(() => {
    setFocusMode(!inFocus);
    focusTerminal();
  }, [inFocus]);

  // Shortcuts (§11.2); workspaceShortcut ignores keys typed into the terminal.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const shortcut = workspaceShortcut(e);
      if (
        shortcut === "rail" &&
        terminalTab &&
        !inFocus &&
        railOpen !== null &&
        window.innerWidth >= RAIL_MIN_WIDTH_PX
      ) {
        e.preventDefault();
        setRailOpen(!railOpen);
      } else if (shortcut === "focus" && canFocus) {
        e.preventDefault();
        toggleFocus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [terminalTab, canFocus, inFocus, railOpen, setRailOpen, toggleFocus]);

  return {
    railOpen,
    setRailOpen,
    explorerOpen,
    setExplorerOpen,
    setDrawerOpen,
    explorerMode: explorerMode({ terminalTab, inFocus, wide, explorerOpen, drawerOpen }),
    canFocus,
    inFocus,
    toggleFocus,
  };
}
