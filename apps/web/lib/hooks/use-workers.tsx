"use client";

import { createContext, useCallback, useContext, useMemo, useRef, useState } from "react";
import type { Worker } from "@ro/api-client";

import { api } from "@/lib/api";
import { useVisibleInterval } from "./use-visible-interval";

export const WORKERS_POLL_MS = 5000;

export interface WorkersState {
  /** The account's workers as last read; kept through a failed read. */
  workers: Worker[];
  /** False until the first read answers, either way. */
  loaded: boolean;
  /** The last read failed. */
  failed: boolean;
  /** Reads the list now. */
  refresh: () => Promise<void>;
  /** Puts a worker the API just returned (after a rename, say) in place of ours. */
  replace: (worker: Worker) => void;
}

const WorkersContext = createContext<WorkersState | null>(null);

/**
 * One `listWorkers` poll for every signed-in page (spec §11.3): the shell's
 * switcher and the fleet read the same list, every 5 s while visible.
 */
export function WorkersProvider({ children }: { children: React.ReactNode }) {
  const [workers, setWorkers] = useState<Worker[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);
  // Reads can overlap (the poll, a refresh); only the newest answer counts,
  // and a replaced worker is not undone by a read started before it.
  const started = useRef(0);
  const applied = useRef(0);

  const refresh = useCallback(async () => {
    if (document.visibilityState === "hidden") return;
    const seq = ++started.current;
    try {
      const list = await api.listWorkers();
      if (seq < applied.current) return;
      applied.current = seq;
      setWorkers(list);
      setFailed(false);
    } catch (err) {
      if (seq < applied.current) return;
      console.warn("Failed to refresh workers", err);
      setFailed(true);
    } finally {
      setLoaded(true);
    }
  }, []);

  const replace = useCallback((worker: Worker) => {
    applied.current = ++started.current;
    setWorkers((ws) => ws.map((w) => (w.id === worker.id ? worker : w)));
  }, []);

  useVisibleInterval(refresh, WORKERS_POLL_MS);

  const value = useMemo(
    () => ({ workers, loaded, failed, refresh, replace }),
    [workers, loaded, failed, refresh, replace],
  );
  return <WorkersContext.Provider value={value}>{children}</WorkersContext.Provider>;
}

/** The shared workers list; only inside AppShell, which provides it. */
export function useWorkers(): WorkersState {
  const state = useContext(WorkersContext);
  if (state === null) throw new Error("useWorkers is used outside WorkersProvider (AppShell)");
  return state;
}
