"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { api } from "@/lib/api";
import { isSystemStatus, type StatusResult } from "@/lib/status";
import { useVisibleInterval } from "./use-visible-interval";

/** The top bar's service health is read every 30 s while the tab is visible (§11.1). */
export const SERVICE_STATUS_POLL_MS = 30_000;

export interface ServiceStatusState {
  result: StatusResult;
  /** When the last answer arrived (ms), or null before the first. */
  checkedAt: number | null;
  /** Reads the status now, replacing a read in flight. */
  refresh: () => void;
}

/** A read that takes longer than this counts as unreachable. */
export const SERVICE_STATUS_TIMEOUT_MS = 10_000;

/** `enabled` false (the focus layout, which hides the top bar) stops the poll. */
export function useServiceStatus(enabled = true): ServiceStatusState {
  const [result, setResult] = useState<StatusResult>({ kind: "loading" });
  const [checkedAt, setCheckedAt] = useState<number | null>(null);
  const controller = useRef<AbortController | null>(null);

  // A scheduled read waits for the one in flight; only a manual refresh
  // replaces it. A read that hangs times out as unreachable, so the dot never
  // keeps showing the last good answer.
  const read = useCallback((replace: boolean) => {
    if (controller.current && !replace) return;
    controller.current?.abort();
    const ctrl = new AbortController();
    controller.current = ctrl;
    let timedOut = false;
    const timer = setTimeout(() => {
      timedOut = true;
      ctrl.abort();
    }, SERVICE_STATUS_TIMEOUT_MS);
    const current = () => timedOut || !ctrl.signal.aborted;
    api
      .getSystemStatus({ signal: ctrl.signal })
      // A malformed answer counts as unreachable, so the top bar never reads
      // a component that is not there.
      .then((status) => {
        if (current())
          setResult(isSystemStatus(status) ? { kind: "ok", status } : { kind: "unreachable" });
      })
      .catch(() => {
        if (current()) setResult({ kind: "unreachable" });
      })
      .finally(() => {
        clearTimeout(timer);
        if (controller.current === ctrl) controller.current = null;
        if (current()) setCheckedAt(Date.now());
      });
  }, []);
  const refresh = useCallback(() => read(true), [read]);
  const tick = useCallback(() => read(false), [read]);

  useVisibleInterval(tick, SERVICE_STATUS_POLL_MS, enabled);
  useEffect(() => () => controller.current?.abort(), []);

  return { result, checkedAt, refresh };
}
