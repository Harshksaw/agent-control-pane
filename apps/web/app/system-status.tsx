"use client";

import { StatusIndicator } from "@ro/ui";

import type { ServiceStatusState } from "@/lib/hooks/use-service-status";
import { SERVICE_STATUS_POLL_MS } from "@/lib/hooks/use-service-status";
import { toRows } from "@/lib/status";
import { formatClock } from "@/lib/time";

/** The components and their versions, from the top bar's status poll (§11.1). */
export function SystemStatusPanel({ result, checkedAt, refresh }: ServiceStatusState) {
  return (
    <div data-testid="service-status-panel">
      <section className="divide-y divide-zinc-200 rounded-lg border border-zinc-200 bg-white px-4 dark:divide-zinc-800 dark:border-zinc-800 dark:bg-zinc-900">
        {toRows(result).map((row) => (
          <StatusIndicator key={row.label} {...row} />
        ))}
      </section>
      <div className="mt-2 flex items-center justify-between gap-2 text-xs text-zinc-400">
        <button
          type="button"
          onClick={refresh}
          className="hover:text-zinc-600 dark:hover:text-zinc-300 transition-colors"
          title="Check now"
        >
          {checkedAt === null
            ? "Checking…"
            : `Checked at ${formatClock(checkedAt, { seconds: true })}`}
        </button>
        <span className="text-zinc-300 dark:text-zinc-600">
          every {SERVICE_STATUS_POLL_MS / 1000} s
        </span>
      </div>
    </div>
  );
}
