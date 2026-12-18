import { ApiError, type TerminalSession, type Worker, type WorkerUpdate } from "@ro/api-client";
import {
  type Dispatch,
  type SetStateAction,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";

import { api } from "../api";
import { useVisibleInterval } from "./use-visible-interval";

/** After a command, look again sooner than the 5 s poll: a start takes about a second. */
const FOLLOW_UP_MS = [800, 2500];

export interface WorkerData {
  worker: Worker | null;
  sessions: TerminalSession[];
  /** For a change shown before the control plane confirms it (a tab's name). */
  setSessions: Dispatch<SetStateAction<TerminalSession[]>>;
  loading: boolean;
  notFound: boolean;
  loadFailed: boolean;
  /** Asks again now. */
  reload: () => Promise<void>;
  /** Asks again a few times soon, after a command the polls will show. */
  refreshSoon: () => void;
  /** Saves a change; the answer replaces the worker and outranks any poll on its way. */
  saveWorker: (update: WorkerUpdate) => Promise<void>;
  /** Revokes the worker; throws when the control plane refuses. */
  revoke: () => Promise<void>;
  /** Removes the worker (D-060); one already gone counts as removed. Throws a refusal. */
  remove: () => Promise<void>;
}

/**
 * One worker and its sessions for the workspace (spec §5.1, §11.3), polled
 * every 5 s while the tab is visible. `onPolled` hears each answer whose
 * sessions arrived, newest only, so the agent tabs follow the same list.
 */
export function useWorker(
  workerId: string,
  onPolled: (worker: Worker, sessions: TerminalSession[]) => void,
): WorkerData {
  const [worker, setWorker] = useState<Worker | null>(null);
  const [sessions, setSessions] = useState<TerminalSession[]>([]);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);

  const polled = useRef(onPolled);
  useEffect(() => {
    polled.current = onPolled;
  });

  // Polls can overlap (the interval, a follow-up after a command); only the
  // newest answer counts, so an older one never undoes a newer one.
  const pollSeq = useRef(0);
  const appliedSeq = useRef(0);

  const reload = useCallback(async () => {
    if (document.visibilityState === "hidden") return;
    const seq = ++pollSeq.current;
    try {
      // A failed sessions poll keeps the previous list: dropping it would
      // unmount the live terminal and lose its scrollback.
      const [w, s] = await Promise.all([
        api.getWorker(workerId),
        api.listWorkerSessions(workerId).catch(() => null),
      ]);
      if (seq < appliedSeq.current) return;
      appliedSeq.current = seq;
      setWorker(w);
      if (s !== null) {
        setSessions(s);
        polled.current(w, s);
      }
      setNotFound(false);
      setLoadFailed(false);
    } catch (err: unknown) {
      if (seq < appliedSeq.current) return;
      if (
        err &&
        typeof err === "object" &&
        "status" in err &&
        (err as { status: number }).status === 404
      ) {
        setNotFound(true);
      } else {
        setLoadFailed(true);
      }
    } finally {
      setLoading(false);
    }
  }, [workerId]);

  // 5 s visible polling (§5.1)
  useVisibleInterval(reload, 5000);

  const followUps = useRef<ReturnType<typeof setTimeout>[]>([]);
  useEffect(() => {
    const timers = followUps.current;
    return () => timers.forEach(clearTimeout);
  }, []);
  const refreshSoon = useCallback(() => {
    followUps.current.push(...FOLLOW_UP_MS.map((ms) => setTimeout(reload, ms)));
  }, [reload]);

  // The dialog or editor shows the server's error; the saved worker replaces
  // ours, and a poll already on its way can no longer put the old one back.
  const saveWorker = useCallback(
    async (update: WorkerUpdate) => {
      const saved = await api.updateWorker(workerId, update);
      appliedSeq.current = ++pollSeq.current;
      setWorker(saved);
    },
    [workerId],
  );

  const revoke = useCallback(() => api.revokeWorker(workerId), [workerId]);
  const remove = useCallback(async () => {
    try {
      await api.removeWorker(workerId);
    } catch (err) {
      if (!(err instanceof ApiError && err.status === 404)) throw err;
    }
  }, [workerId]);

  return {
    worker,
    sessions,
    setSessions,
    loading,
    notFound,
    loadFailed,
    reload,
    refreshSoon,
    saveWorker,
    revoke,
    remove,
  };
}
