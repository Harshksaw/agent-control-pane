"use client";

import { createContext, useCallback, useContext, useMemo, useRef, useState } from "react";
import type { TerminalSession, Worker } from "@ro/api-client";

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
  /**
   * Each online worker's sessions as last read (D-086); a worker whose read
   * failed has an empty list, an offline worker none.
   */
  sessionsByWorker: Record<string, TerminalSession[]>;
  /** Reads the list now. */
  refresh: () => Promise<void>;
  /** Puts a worker the API just returned (after a rename, say) in place of ours. */
  replace: (worker: Worker) => void;
}

const WorkersContext = createContext<WorkersState | null>(null);

/**
 * One `listWorkers` poll for every signed-in page (spec §11.3): the shell's
 * switcher and top bar and the fleet read the same list, every 5 s while
 * visible. Beside it, each online worker's sessions (D-086), so the top
 * bar's "running" and the fleet's cards agree.
 */
export function WorkersProvider({ children }: { children: React.ReactNode }) {
  const [workers, setWorkers] = useState<Worker[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);
  const [sessionsByWorker, setSessionsByWorker] = useState<Record<string, TerminalSession[]>>({});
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

  // Each online worker's sessions; asked again at once when the set changes.
  const onlineIds = useMemo(
    () =>
      workers
        .filter((w) => w.status === "online")
        .map((w) => w.id)
        .join(","),
    [workers],
  );
  // Batches can overlap when a worker is slow; the newest one to finish
  // applies, as with listWorkers above, so one slow worker never freezes all.
  const sessionsSeq = useRef(0);
  const sessionsApplied = useRef(0);
  const loadSessions = useCallback(async () => {
    if (document.visibilityState === "hidden") return;
    const seq = ++sessionsSeq.current;
    const ids = onlineIds === "" ? [] : onlineIds.split(",");
    const results = await Promise.all(
      ids.map(async (id) => {
        try {
          return { id, list: await api.listWorkerSessions(id) };
        } catch {
          return { id, list: [] };
        }
      }),
    );
    if (seq < sessionsApplied.current) return;
    sessionsApplied.current = seq;
    const mapping: Record<string, TerminalSession[]> = {};
    for (const res of results) mapping[res.id] = res.list;
    setSessionsByWorker(mapping);
  }, [onlineIds]);
  useVisibleInterval(loadSessions, WORKERS_POLL_MS);

  const value = useMemo(
    () => ({ workers, loaded, failed, sessionsByWorker, refresh, replace }),
    [workers, loaded, failed, sessionsByWorker, refresh, replace],
  );
  return <WorkersContext.Provider value={value}>{children}</WorkersContext.Provider>;
}

/** The shared workers list; only inside AppShell, which provides it. */
export function useWorkers(): WorkersState {
  const state = useContext(WorkersContext);
  if (state === null) throw new Error("useWorkers is used outside WorkersProvider (AppShell)");
  return state;
}
