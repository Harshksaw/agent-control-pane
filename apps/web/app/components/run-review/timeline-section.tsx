"use client";

import { useState } from "react";
import { Button, cn } from "@ro/ui";

import { foldTail, type TimelineItem, type TimelineTone } from "@/lib/run-review";

const DOT: Record<TimelineTone, string> = {
  default: "bg-zinc-400 dark:bg-zinc-500",
  ok: "bg-emerald-500",
  bad: "bg-red-500",
  warn: "bg-amber-500",
  muted: "bg-zinc-300 dark:bg-zinc-700",
};

function clock(at: string): string {
  const d = new Date(at);
  return Number.isNaN(d.getTime())
    ? ""
    : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

/** §4.6: where it stopped. Newest last; the newest 50 unless all are asked for. */
export function TimelineSection({ items, loaded }: { items: TimelineItem[]; loaded: boolean }) {
  const [showAll, setShowAll] = useState(false);
  const folded = foldTail(items, showAll);
  return (
    <section aria-labelledby="run-timeline-h" data-testid="run-timeline">
      <h2 id="run-timeline-h" className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
        Where it stopped
      </h2>
      {folded.hidden > 0 && (
        <Button
          variant="secondary"
          size="sm"
          className="mt-2"
          data-testid="timeline-show-all"
          onClick={() => setShowAll(true)}
        >
          Show all {items.length} events ({folded.hidden} earlier)
        </Button>
      )}
      {items.length === 0 ? (
        <p className="mt-2 text-sm text-zinc-600 dark:text-zinc-400">
          {loaded ? "Nothing recorded yet." : "Loading the timeline…"}
        </p>
      ) : (
        <ol className="mt-2 space-y-0">
          {folded.shown.map((it) => (
            <li
              key={it.id}
              data-testid="timeline-event"
              data-kind={it.kind}
              className="relative flex gap-3 border-l border-zinc-200 py-1.5 pl-4 dark:border-zinc-800"
            >
              <span
                aria-hidden
                className={cn("absolute -left-[4.5px] top-3 size-2 rounded-full", DOT[it.tone])}
              />
              <div className="min-w-0 flex-1">
                <p
                  className={cn(
                    "break-words text-sm",
                    it.tone === "muted"
                      ? "text-zinc-600 dark:text-zinc-400"
                      : "text-zinc-900 dark:text-zinc-100",
                  )}
                >
                  {it.title}
                </p>
                {it.detail && (
                  <p className="break-words text-xs text-zinc-600 dark:text-zinc-400">
                    {it.detail}
                  </p>
                )}
              </div>
              <span className="shrink-0 pt-0.5 text-right text-xs tabular-nums text-zinc-500 dark:text-zinc-400">
                <time dateTime={it.at}>{clock(it.at)}</time>
                {it.seq !== null && <span className="hidden sm:inline"> · #{it.seq}</span>}
              </span>
            </li>
          ))}
        </ol>
      )}
      <p
        data-testid="timeline-not-stored"
        className="mt-3 text-xs text-zinc-500 dark:text-zinc-400"
      >
        Tool output and the agent&apos;s messages are not stored, so they are not shown here.
      </p>
    </section>
  );
}
