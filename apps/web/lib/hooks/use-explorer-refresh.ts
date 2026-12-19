import { useEffect } from "react";

import { msUntilIdle } from "../file-browser";

/**
 * When the Explorer lists its folder again (spec §4.6): when shown, when the
 * top folder changes and when the worker comes back; also when the window
 * regains focus, and when the agent stops working, which is when files have
 * usually just changed. No polling. Nothing while `blocked`.
 */
export function useExplorerRefresh({
  top,
  blocked,
  lastOutputUnixMs,
  refresh,
}: {
  top: string;
  /** Why the worker cannot list files now, or null. */
  blocked: string | null;
  lastOutputUnixMs: number | undefined;
  refresh: (folder: string) => Promise<void> | void;
}) {
  useEffect(() => {
    if (blocked) return;
    const kick = setTimeout(() => void refresh(top), 0);
    return () => clearTimeout(kick);
  }, [top, blocked, refresh]);

  useEffect(() => {
    if (blocked) return;
    const onFocus = () => void refresh(top);
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [top, blocked, refresh]);

  useEffect(() => {
    if (blocked) return;
    const wait = msUntilIdle(lastOutputUnixMs, Date.now());
    if (wait === null) return;
    const timer = setTimeout(() => void refresh(top), wait + 100);
    return () => clearTimeout(timer);
  }, [lastOutputUnixMs, top, blocked, refresh]);
}
