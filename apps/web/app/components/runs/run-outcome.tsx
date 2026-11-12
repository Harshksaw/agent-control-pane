"use client";

import type { Run } from "@ro/api-client";
import {
  Ban,
  CircleCheck,
  CircleDashed,
  CircleStop,
  CircleX,
  Clock,
  LoaderCircle,
  type LucideIcon,
  Timer,
  WifiOff,
  cn,
} from "@ro/ui";

import { type RunStatusKey, type RunTone, runStatus } from "@/lib/run-outcome";

const ICON: Record<RunStatusKey, LucideIcon> = {
  queued: Clock,
  running: LoaderCircle,
  stopping: CircleStop,
  succeeded: CircleCheck,
  failed: CircleX,
  cancelled: Ban,
  limit_reached: Timer,
  lost: WifiOff,
  ended: CircleDashed,
};

const TONE: Record<RunTone, string> = {
  active: "text-blue-700 dark:text-blue-300",
  ok: "text-emerald-700 dark:text-emerald-400",
  bad: "text-rose-700 dark:text-rose-400",
  warn: "text-amber-700 dark:text-amber-400",
  muted: "text-zinc-600 dark:text-zinc-400",
};

/** A run's outcome, or its state while active: an icon and a word, never colour alone. */
export function RunOutcome({
  run,
  size = "sm",
  className,
}: {
  run: Pick<Run, "state" | "outcome">;
  /** "lg" for a page's heading (the review page), "sm" in lists. */
  size?: "sm" | "lg";
  className?: string;
}) {
  const s = runStatus(run);
  const Icon = ICON[s.key];
  return (
    <span
      data-testid="run-outcome"
      data-outcome={s.key}
      className={cn(
        "inline-flex items-center gap-1.5 whitespace-nowrap",
        size === "lg" ? "font-semibold" : "font-medium",
        TONE[s.tone],
        className,
      )}
    >
      <Icon
        aria-hidden="true"
        className={cn(
          size === "lg" ? "h-5 w-5" : "h-4 w-4",
          "shrink-0",
          s.key === "running" && "motion-safe:animate-spin",
        )}
      />
      <span>{s.word}</span>
    </span>
  );
}
