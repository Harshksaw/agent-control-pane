"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { StatusIndicator } from "@ro/ui";

import { api } from "@/lib/api";
import { toRows, type StatusResult } from "@/lib/status";

const POLL_MS = 5000;

/** Animated pulse ring shown while a fetch is in-flight */
function PollRing({ active }: { active: boolean }) {
  return (
    <span className="relative flex h-2 w-2 shrink-0">
      {active && (
        <span className="absolute inline-flex h-full w-full motion-safe:animate-ping rounded-full bg-emerald-400 opacity-75" />
      )}
      <span
        className={`relative inline-flex h-2 w-2 rounded-full transition-colors duration-300 ${
          active ? "bg-emerald-500" : "bg-zinc-400"
        }`}
      />
    </span>
  );
}

export function SystemStatusPanel() {
  const [result, setResult] = useState<StatusResult>({ kind: "loading" });
  const [fetching, setFetching] = useState(false);
  const [lastUpdated, setLastUpdated] = useState<Date | null>(null);
  const [secondsAgo, setSecondsAgo] = useState(0);
  const controllerRef = useRef<AbortController | null>(null);
  const busyRef = useRef(false);

  const load = useCallback((force = false) => {
    // Skip a scheduled poll while a request is still in flight; a manual
    // refresh (force) may replace it.
    if (busyRef.current && !force) return;
    controllerRef.current?.abort();
    const ctrl = new AbortController();
    controllerRef.current = ctrl;
    busyRef.current = true;
    setFetching(true);
    api
      .getSystemStatus({ signal: ctrl.signal })
      .then((status) => {
        setResult({ kind: "ok", status });
        setLastUpdated(new Date());
        setSecondsAgo(0);
      })
      .catch(() => {
        if (!ctrl.signal.aborted) setResult({ kind: "unreachable" });
      })
      .finally(() => {
        if (controllerRef.current !== ctrl) return;
        busyRef.current = false;
        if (!ctrl.signal.aborted) setFetching(false);
      });
  }, []);

  // Auto-poll. The first load is deferred so it does not call setState
  // synchronously inside the effect body.
  useEffect(() => {
    const kick = setTimeout(load, 0);
    const timer = setInterval(load, POLL_MS);
    return () => {
      clearTimeout(kick);
      clearInterval(timer);
      controllerRef.current?.abort();
    };
  }, [load]);

  // "X seconds ago" ticker
  useEffect(() => {
    if (!lastUpdated) return;
    const tick = setInterval(() => {
      setSecondsAgo(Math.floor((Date.now() - lastUpdated.getTime()) / 1000));
    }, 1000);
    return () => clearInterval(tick);
  }, [lastUpdated]);

  const rows = toRows(result);

  return (
    <div>
      <section className="mt-3 divide-y divide-zinc-200 rounded-lg border border-zinc-200 bg-white px-4 dark:divide-zinc-800 dark:border-zinc-800 dark:bg-zinc-900">
        {rows.map((row) => (
          <StatusIndicator key={row.label} {...row} />
        ))}
      </section>

      {/* Live poll indicator */}
      <div className="mt-2 flex items-center justify-between gap-2">
        <button
          type="button"
          onClick={() => load(true)}
          className="flex items-center gap-2 text-xs text-zinc-400 hover:text-zinc-600 dark:hover:text-zinc-300 transition-colors"
          title="Refresh now"
        >
          <PollRing active={fetching} />
          {fetching
            ? "Checking…"
            : lastUpdated
              ? `Updated ${secondsAgo === 0 ? "just now" : `${secondsAgo}s ago`}`
              : "Loading…"}
        </button>
        <span className="text-xs text-zinc-300 dark:text-zinc-600">
          auto-refreshes every {POLL_MS / 1000}s
        </span>
      </div>
    </div>
  );
}
