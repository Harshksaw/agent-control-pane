"use client";

import type { Run } from "@ro/api-client";
import { ArrowRight, TriangleAlert } from "@ro/ui";

import { formatAgentLabel } from "@/lib/agents";
import { formatDuration, repoName, runDurationMs, stopReasonText } from "@/lib/run-review";

import { RunOutcome } from "../runs/run-outcome";

/** §4.1: outcome, why it stopped, then agent, worker, repo@base → branch, and the time it took. */
export function VerdictLine({
  run,
  workerName,
  nowMs,
}: {
  run: Run;
  workerName: string;
  nowMs: number;
}) {
  const e = run.execution;
  const active = run.state !== "ended";
  return (
    <div data-testid="run-verdict" aria-live={active ? "polite" : undefined}>
      <h1 className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-lg">
        <RunOutcome run={run} size="lg" />
        <span
          data-testid="run-stop-reason"
          className="text-base font-medium text-zinc-800 dark:text-zinc-200"
        >
          {stopReasonText(run)}
        </span>
      </h1>
      <div
        data-testid="run-meta"
        className="mt-2 space-y-1 text-sm text-zinc-600 dark:text-zinc-400"
      >
        <p className="flex flex-wrap items-center gap-x-2">
          <span data-testid="run-agent">{formatAgentLabel(run.agent_type)}</span>
          <span aria-hidden>·</span>
          <span data-testid="run-worker">{workerName}</span>
        </p>
        <p className="flex min-w-0 flex-wrap items-center gap-x-2">
          <span
            data-testid="run-where"
            className="inline-flex min-w-0 flex-wrap items-center gap-x-1 font-mono text-xs"
          >
            <span title={run.repo_path} className="break-all">
              {repoName(run.repo_path)}@{run.base_ref}
            </span>
            <ArrowRight aria-hidden className="size-3.5 shrink-0" />
            <span className="sr-only">to</span>
            <span className="break-all">{e?.branch ?? "no branch yet"}</span>
          </span>
          <span aria-hidden>·</span>
          <span data-testid="run-duration" className="tabular-nums">
            {active
              ? `${formatDuration(runDurationMs(run, nowMs))} so far`
              : `took ${formatDuration(runDurationMs(run, nowMs))}`}
          </span>
        </p>
      </div>
    </div>
  );
}

/** §4: what the record itself admits, each on its own line, never hidden. */
export function IntegrityNotices({ run, nowMs }: { run: Run; nowMs: number }) {
  const e = run.execution;
  if (!e) return null;
  const notes: { id: string; text: string }[] = [];
  if (e.received_late) {
    notes.push({
      id: "received-late",
      text: "The worker's report arrived after this run was recorded lost; what you see is what the worker reported.",
    });
  }
  if (e.integrity_errors > 0) {
    notes.push({
      id: "integrity-errors",
      text: `${e.integrity_errors === 1 ? "1 event was" : `${e.integrity_errors} events were`} sent again by the worker with different content; the first copy is kept.`,
    });
  }
  if (e.leftover_pids.length > 0) {
    notes.push({
      id: "leftover-pids",
      text: `Processes still found after the stop: ${e.leftover_pids.join(", ")}. Not verified stopped.`,
    });
  }
  if (run.state !== "ended" && e.reachability?.unreachable) {
    const ago = formatDuration(nowMs - Date.parse(e.reachability.last_heard_at));
    notes.push({
      id: "unreachable",
      text: `Nothing heard from the worker for ${ago}. The run may still be going.`,
    });
  }
  if (notes.length === 0) return null;
  return (
    <ul className="mt-3 space-y-1.5" data-testid="run-notices">
      {notes.map((n) => (
        <li
          key={n.id}
          data-testid={`notice-${n.id}`}
          className="flex items-start gap-2 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-900 dark:border-amber-900/50 dark:bg-amber-950/40 dark:text-amber-200"
        >
          <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          <span>{n.text}</span>
        </li>
      ))}
    </ul>
  );
}
