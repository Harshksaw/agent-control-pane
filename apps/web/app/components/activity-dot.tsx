"use client";

import { useEffect, useState } from "react";
import type { TerminalSessionStatus, WorkerStatus } from "@ro/api-client";
import { deriveActivityState } from "@/lib/status";

interface ActivityDotProps {
  workerStatus: WorkerStatus;
  sessionStatus?: TerminalSessionStatus | null | undefined;
  lastOutputUnixMs?: number | null | undefined;
  endedAt?: string | null | undefined;
  lastHeartbeatAt?: string | null | undefined;
  showLabel?: boolean | undefined;
  className?: string | undefined;
}

/**
 * Activity indicator implementing spec §6.2:
 * - working: filled dot, pulsing, "working · 4s ago"
 * - idle: hollow dot, "idle · 23 min"
 * - exited: grey dot, "exited at 10:32"
 * - unknown: no dot, "last seen 2h ago"
 */
export function ActivityDot({
  workerStatus,
  sessionStatus,
  lastOutputUnixMs,
  endedAt,
  lastHeartbeatAt,
  showLabel = true,
  className = "",
}: ActivityDotProps) {
  // Re-render periodically so "working" -> "idle" transitions automatically after 10s
  const [now, setNow] = useState(0);
  useEffect(() => {
    const kick = setTimeout(() => setNow(Date.now()), 0);
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => {
      clearTimeout(kick);
      clearInterval(timer);
    };
  }, []);

  const info = deriveActivityState({
    workerStatus,
    sessionStatus,
    lastOutputUnixMs,
    endedAt,
    lastHeartbeatAt,
    now: now || undefined,
  });

  return (
    <div className={`inline-flex items-center gap-1.5 text-xs ${className}`}>
      {info.dot === "pulsing" && (
        <span className="relative flex h-2 w-2 shrink-0">
          <span className="absolute inline-flex h-full w-full motion-safe:animate-ping rounded-full bg-emerald-400 opacity-75" />
          <span className="relative inline-flex h-2 w-2 rounded-full bg-emerald-500 shadow-xs shadow-emerald-500/50" />
        </span>
      )}
      {info.dot === "hollow" && (
        <span className="inline-flex h-2 w-2 shrink-0 rounded-full border-2 border-blue-500/90 dark:border-blue-400" />
      )}
      {info.dot === "grey" && (
        <span className="inline-flex h-2 w-2 shrink-0 rounded-full bg-zinc-400 dark:bg-zinc-600" />
      )}
      {showLabel && (
        <span
          className={`font-mono text-xs ${
            info.state === "working"
              ? "text-emerald-600 dark:text-emerald-400 font-semibold"
              : info.state === "idle"
                ? "text-blue-600 dark:text-blue-400 font-medium"
                : "text-zinc-600 dark:text-zinc-400"
          }`}
        >
          {info.label}
        </span>
      )}
    </div>
  );
}
