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

export function useServiceStatus(): ServiceStatusState {
  const [result, setResult] = useState<StatusResult>({ kind: "loading" });
  const [checkedAt, setCheckedAt] = useState<number | null>(null);
  const controller = useRef<AbortController | null>(null);

  const refresh = useCallback(() => {
    controller.current?.abort();
    const ctrl = new AbortController();
    controller.current = ctrl;
    api
      .getSystemStatus({ signal: ctrl.signal })
      // A malformed answer counts as unreachable, so the top bar never reads
      // a component that is not there.
      .then((status) =>
        setResult(isSystemStatus(status) ? { kind: "ok", status } : { kind: "unreachable" }),
      )
      .catch(() => {
        if (!ctrl.signal.aborted) setResult({ kind: "unreachable" });
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setCheckedAt(Date.now());
      });
  }, []);

  useVisibleInterval(refresh, SERVICE_STATUS_POLL_MS);
  useEffect(() => () => controller.current?.abort(), []);

  return { result, checkedAt, refresh };
}
