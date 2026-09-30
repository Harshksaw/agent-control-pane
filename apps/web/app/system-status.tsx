"use client";

import { useEffect, useState } from "react";

import { StatusIndicator } from "@ro/ui";

import { api } from "@/lib/api";
import { toRows, type StatusResult } from "@/lib/status";

const POLL_MS = 5000;

export function SystemStatusPanel() {
  const [result, setResult] = useState<StatusResult>({ kind: "loading" });

  useEffect(() => {
    const controller = new AbortController();
    const load = () =>
      api
        .getSystemStatus({ signal: controller.signal })
        .then((status) => setResult({ kind: "ok", status }))
        .catch(() => {
          if (!controller.signal.aborted) setResult({ kind: "unreachable" });
        });
    void load();
    const timer = setInterval(load, POLL_MS);
    return () => {
      controller.abort();
      clearInterval(timer);
    };
  }, []);

  return (
    <section className="mt-6 divide-y divide-zinc-200 rounded-lg border border-zinc-200 bg-white px-4 dark:divide-zinc-800 dark:border-zinc-800 dark:bg-zinc-900">
      {toRows(result).map((row) => (
        <StatusIndicator key={row.label} {...row} />
      ))}
    </section>
  );
}
