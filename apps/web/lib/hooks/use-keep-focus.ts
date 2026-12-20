import { type RefObject, useRef } from "react";

/**
 * For dialogs that open with no trigger. On closing, the focus would land on
 * the page, which Insert takes for free: a file dropped from the terminal
 * mid-prompt would then insert on the owner's next key. These give the
 * focus back to whatever held it when they opened, the terminal included.
 * Spread the result on the dialog's content.
 */
export function useKeepFocus(terminal: RefObject<{ focus: () => void } | null>) {
  const returnFocus = useRef<Element | null>(null);
  return {
    onOpenAutoFocus: () => {
      returnFocus.current ??= document.activeElement;
    },
    onCloseAutoFocus: (e: Event) => {
      const el = returnFocus.current;
      returnFocus.current = null;
      if (el instanceof HTMLElement && el.isConnected && el !== document.body) {
        e.preventDefault();
        // Back to the terminal, a key held to close the dialog (Enter,
        // Escape) must not repeat into the agent.
        if (el.closest(".xterm") && terminal.current) terminal.current.focus();
        else el.focus();
      }
    },
  };
}

export type KeepFocus = ReturnType<typeof useKeepFocus>;
