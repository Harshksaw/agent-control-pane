"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";

import type { ServiceStatusState } from "@/lib/hooks/use-service-status";
import { combinedHealth, serviceHealth, type FleetCounts, type ServiceHealth } from "@/lib/status";
import { isTerminalTarget } from "@/lib/workspace-layout";
import { SystemStatusPanel } from "../system-status";

const HEALTH_DOT: Record<ServiceHealth, string> = {
  ok: "bg-emerald-500",
  degraded: "bg-amber-500",
  down: "bg-rose-500",
  unknown: "bg-zinc-400",
};

const HEALTH_WORD: Record<ServiceHealth, string> = {
  ok: "all components ok",
  degraded: "degraded",
  down: "down",
  unknown: "checking",
};

/** Open state for a small popover that closes on a click outside it and on Esc. */
function usePopover() {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !isTerminalTarget(e.target)) setOpen(false);
    };
    document.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [open]);
  return { open, setOpen, ref };
}

/**
 * `● 2/3 online · ◉ 1 running · ○ 1 offline` (§11.1). Each number links to
 * the fleet with its filter; a zero is hidden, except online.
 */
export function FleetNumbers({
  counts,
  onNavigate,
}: {
  counts: FleetCounts;
  onNavigate?: () => void;
}) {
  const link =
    "inline-flex items-center gap-1.5 rounded px-1 py-0.5 hover:bg-zinc-100 dark:hover:bg-zinc-800 transition-colors";
  return (
    <span
      data-testid="fleet-numbers"
      className="flex flex-wrap items-center gap-x-1.5 gap-y-1 font-mono text-[11px] text-zinc-600 dark:text-zinc-300"
    >
      <Link
        href="/?filter=online"
        onClick={() => onNavigate?.()}
        data-testid="fleet-online-count"
        className={`${link} font-medium text-emerald-700 dark:text-emerald-400`}
      >
        <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
        {counts.online}/{counts.total} online
      </Link>
      {counts.running > 0 && (
        <>
          <span className="text-zinc-300 dark:text-zinc-700">·</span>
          <Link
            href="/?filter=running"
            onClick={() => onNavigate?.()}
            data-testid="fleet-running-count"
            className={`${link} font-semibold text-blue-600 dark:text-blue-400`}
          >
            <span className="h-1.5 w-1.5 rounded-full bg-blue-500 ring-2 ring-blue-500/30" />
            {counts.running} running
          </Link>
        </>
      )}
      {counts.offline > 0 && (
        <>
          <span className="text-zinc-300 dark:text-zinc-700">·</span>
          <Link
            href="/?filter=offline"
            onClick={() => onNavigate?.()}
            data-testid="fleet-offline-count"
            className={`${link} text-zinc-500 dark:text-zinc-400`}
          >
            <span className="h-1.5 w-1.5 rounded-full border border-zinc-400" />
            {counts.offline} offline
          </Link>
        </>
      )}
    </span>
  );
}

function Dot({ health }: { health: ServiceHealth }) {
  return <span className={`h-2.5 w-2.5 shrink-0 rounded-full ${HEALTH_DOT[health]}`} />;
}

const popoverPanel =
  "fixed inset-x-3 top-12 mt-1 sm:absolute sm:inset-x-auto sm:right-0 sm:top-full sm:mt-2 sm:w-80 rounded-lg border border-zinc-200 bg-white p-3 shadow-xl dark:border-zinc-800 dark:bg-zinc-900 z-50";

/** The service health dot and its popover of components and versions (§11.1). */
export function ServiceHealthButton({ status }: { status: ServiceStatusState }) {
  const { open, setOpen, ref } = usePopover();
  const health = serviceHealth(status.result);
  return (
    <div className="relative" ref={ref}>
      <button
        type="button"
        data-testid="service-health-button"
        data-health={health}
        aria-label={`Service status: ${HEALTH_WORD[health]}`}
        title={`Service status: ${HEALTH_WORD[health]}`}
        aria-haspopup="true"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
        className="flex h-8 w-8 items-center justify-center rounded-full hover:bg-zinc-100 dark:hover:bg-zinc-800 transition-colors"
      >
        <Dot health={health} />
      </button>
      {open && (
        <div className={popoverPanel}>
          <p className="mb-2 text-[11px] font-medium uppercase tracking-wider text-zinc-400">
            Service status
          </p>
          <SystemStatusPanel {...status} />
        </div>
      )}
    </div>
  );
}

/** Below 1024 px: one dot, the worse of the fleet and the service, with both in its popover (§11.1). */
export function CombinedStatusButton({
  counts,
  status,
}: {
  counts: FleetCounts;
  status: ServiceStatusState;
}) {
  const { open, setOpen, ref } = usePopover();
  const health = combinedHealth(counts, serviceHealth(status.result));
  return (
    <div className="relative" ref={ref}>
      <button
        type="button"
        data-testid="combined-status-button"
        data-health={health}
        aria-label={`Fleet and service status: ${HEALTH_WORD[health]}`}
        title={`Fleet and service status: ${HEALTH_WORD[health]}`}
        aria-haspopup="true"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
        className="flex h-8 w-8 items-center justify-center rounded-full hover:bg-zinc-100 dark:hover:bg-zinc-800 transition-colors"
      >
        <Dot health={health} />
      </button>
      {open && (
        <div className={popoverPanel}>
          <p className="mb-1.5 text-[11px] font-medium uppercase tracking-wider text-zinc-400">
            Workers
          </p>
          <FleetNumbers counts={counts} onNavigate={() => setOpen(false)} />
          <p className="mb-2 mt-3 text-[11px] font-medium uppercase tracking-wider text-zinc-400">
            Service status
          </p>
          <SystemStatusPanel {...status} />
        </div>
      )}
    </div>
  );
}
