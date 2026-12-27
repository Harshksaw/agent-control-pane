"use client";

import { TriangleAlert, cn } from "@ro/ui";

import { type FilesProblem, TRUNCATED_LISTING_TEXT } from "@/lib/file-browser";

/** The Explorer's small square buttons. */
export const iconButton =
  "inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-zinc-500 transition-colors hover:bg-zinc-100 hover:text-zinc-800 disabled:opacity-40 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100";

export function TruncatedNote() {
  return (
    <p data-testid="explorer-truncated" className="px-3 py-1.5 text-[11px] italic text-zinc-400">
      {TRUNCATED_LISTING_TEXT}
    </p>
  );
}

/** A state in words; files_stuck and not_supported get no Retry, as retrying now cannot help. */
export function ExplorerNotice({
  testId,
  code,
  problem,
  compact = false,
  onRetry,
}: {
  testId: string;
  code: string;
  problem: FilesProblem;
  compact?: boolean;
  onRetry?: () => void;
}) {
  const retry =
    onRetry && code !== "not_supported" && code !== "worker_offline" && code !== "files_stuck";
  return (
    <div
      data-testid={testId}
      data-code={code}
      role={compact ? "status" : "alert"}
      className={cn(
        "mx-2 my-1 rounded-lg border px-2.5 py-2 text-xs",
        code === "worker_offline" || code === "not_supported"
          ? "border-zinc-200 bg-zinc-50 text-zinc-600 dark:border-zinc-800 dark:bg-zinc-950/40 dark:text-zinc-300"
          : "border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-200",
      )}
    >
      <p className="flex items-start gap-1.5">
        {code !== "worker_offline" && code !== "not_supported" && (
          <TriangleAlert aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />
        )}
        <span data-testid={`${testId}-text`}>{problem.text}</span>
      </p>
      {problem.detail && (
        <p className="mt-1 break-words font-mono text-[11px] opacity-80">
          <bdi data-testid={`${testId}-detail`}>{problem.detail}</bdi>
        </p>
      )}
      {retry && (
        <button
          type="button"
          data-testid={`${testId}-retry`}
          onClick={onRetry}
          className="mt-1.5 text-xs font-semibold underline hover:no-underline"
        >
          Try again
        </button>
      )}
    </div>
  );
}
