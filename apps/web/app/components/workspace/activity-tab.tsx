"use client";

import { TriangleAlert, cn } from "@ro/ui";

import type { ActivityLine } from "@/lib/agent-activity";
import { formatTimeAgo } from "@/lib/status";

interface ActivityTabProps {
  lines: ActivityLine[];
}

/**
 * The worker's agent activity, newest first (spec §4.9): starts, changes,
 * ends and the worker's refusals. Built from the sessions and the requests
 * the page already has, until the ledger's timeline has an API (B4).
 */
export function ActivityTab({ lines }: ActivityTabProps) {
  return (
    <div
      data-testid="activity-tab-content"
      className="rounded-xl border border-zinc-200 bg-white p-4 shadow-sm sm:p-6 dark:border-zinc-800 dark:bg-zinc-900"
    >
      <h3 className="text-base font-semibold text-zinc-900 dark:text-zinc-100">Activity</h3>
      {lines.length === 0 ? (
        <p className="mt-3 text-sm text-zinc-500 dark:text-zinc-400">Nothing yet.</p>
      ) : (
        <ul
          className="mt-3 divide-y divide-zinc-100 dark:divide-zinc-800"
          data-testid="activity-lines"
        >
          {lines.map((l) => (
            <li
              key={l.key}
              data-testid="activity-line"
              className="flex items-start gap-3 py-2 text-sm"
            >
              <span
                className="w-20 shrink-0 pt-px font-mono text-[11px] text-zinc-400"
                title={new Date(l.atMs).toLocaleString()}
              >
                {formatTimeAgo(l.atMs)}
              </span>
              <div className="min-w-0 flex-1">
                <p
                  className={cn(
                    "flex items-center gap-1.5",
                    l.tone === "warning"
                      ? "font-medium text-amber-800 dark:text-amber-300"
                      : "text-zinc-800 dark:text-zinc-200",
                  )}
                >
                  {l.tone === "warning" && (
                    <TriangleAlert aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
                  )}
                  {l.text}
                </p>
                {l.detail && (
                  <p className="mt-0.5 break-words font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
                    {l.detail}
                  </p>
                )}
              </div>
            </li>
          ))}
        </ul>
      )}
      <p className="mt-4 text-xs text-zinc-400">
        From this machine&apos;s terminal sessions and recent refusals. Earlier connections,
        disconnects and input counts come with the full activity history.
      </p>
    </div>
  );
}
