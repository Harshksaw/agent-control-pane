import { useEffect } from "react";

/**
 * Calls `tick` at once, then every `ms` while the tab is visible, and again
 * when a hidden tab comes back (spec §11.3). A new `tick` (its inputs
 * changed) starts over with an immediate call, so callers pass a stable
 * function from useCallback.
 */
export function useVisibleInterval(tick: () => unknown, ms: number, enabled = true): void {
  useEffect(() => {
    if (!enabled) return;
    const kick = setTimeout(tick, 0);
    const interval = setInterval(() => {
      if (document.visibilityState !== "hidden") tick();
    }, ms);
    const onVisibility = () => {
      if (document.visibilityState === "visible") tick();
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      clearTimeout(kick);
      clearInterval(interval);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [tick, ms, enabled]);
}
