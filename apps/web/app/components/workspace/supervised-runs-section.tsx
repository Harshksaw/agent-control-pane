"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import type { Worker } from "@ro/api-client";
import { Badge, Button, Check, Copy } from "@ro/ui";

import { writeClipboard } from "@/lib/clipboard";
import { RUNS_ON_COMMAND, SETUP_RUN_USER_COMMAND, runsOffer } from "@/lib/run-form";

/** A command to run on the worker, with a button that copies it. */
export function CopyCommand({ command, testId }: { command: string; testId: string }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(t);
  }, [copied]);
  return (
    <div
      data-testid={testId}
      className="mt-2 flex min-w-0 items-center justify-between gap-2 rounded-lg bg-zinc-950 px-3 py-2 font-mono text-xs text-zinc-100"
    >
      <code className="min-w-0 truncate select-all text-blue-200">{command}</code>
      <button
        type="button"
        data-testid={`${testId}-copy`}
        aria-label={copied ? `Copied: ${command}` : `Copy: ${command}`}
        onClick={() => {
          writeClipboard(command).then(
            () => setCopied(true),
            () => {},
          );
        }}
        className="inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-1 text-zinc-300 transition-colors hover:bg-zinc-800 hover:text-white focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-blue-500/60"
      >
        {copied ? (
          <Check aria-hidden="true" className="h-3.5 w-3.5" />
        ) : (
          <Copy aria-hidden="true" className="h-3.5 w-3.5" />
        )}
        <span>{copied ? "Copied" : "Copy"}</span>
      </button>
    </div>
  );
}

/**
 * The worker's Supervised runs state (Run UI design §1, §6) from
 * Worker.supervised_runs: off, with the one command that turns it on; on
 * without a run user, the mock agent only, with the fix; or on. New run
 * opens the form with this worker chosen.
 */
export function SupervisedRunsSection({ worker }: { worker: Worker }) {
  const offer = runsOffer(worker);
  const newRunHref = `/runs/new?worker=${encodeURIComponent(worker.id)}`;
  const canRun = offer === "on" || offer === "no_run_user";

  return (
    <div data-testid="supervised-runs" data-offer={offer} className="space-y-3 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="flex items-center gap-2">
          {offer === "on" && (
            <Badge variant="success" data-testid="supervised-runs-state">
              On
            </Badge>
          )}
          {offer === "no_run_user" && (
            <Badge variant="warning" data-testid="supervised-runs-state">
              On · mock agent only
            </Badge>
          )}
          {offer === "off" && (
            <Badge variant="secondary" data-testid="supervised-runs-state">
              Off
            </Badge>
          )}
          {(offer === "offline" || offer === "unknown") && (
            <Badge variant="outline" data-testid="supervised-runs-state">
              {offer === "offline" ? "Unknown while offline" : "Not available"}
            </Badge>
          )}
        </span>
        {canRun ? (
          <Button asChild size="sm" variant="secondary">
            <Link href={newRunHref} data-testid="supervised-runs-new-run">
              New run
            </Link>
          </Button>
        ) : (
          <Button
            size="sm"
            variant="secondary"
            disabled
            data-testid="supervised-runs-new-run"
            aria-describedby="supervised-runs-why"
          >
            New run
          </Button>
        )}
      </div>

      {offer === "on" && (
        <p className="text-zinc-600 dark:text-zinc-400">
          This worker takes supervised runs. Each runs as its run user, in its own clone, and comes
          back as a branch to review.{" "}
          <Link href={`/runs?worker=${encodeURIComponent(worker.id)}`} className="underline">
            Its runs
          </Link>
        </p>
      )}

      {offer === "no_run_user" && (
        <div>
          <p className="text-zinc-600 dark:text-zinc-400">
            Supervised runs are on, but the worker has no run user, so only the mock agent can run.
            For Claude Code or Codex, run this on the worker:
          </p>
          <CopyCommand command={SETUP_RUN_USER_COMMAND} testId="supervised-runs-fix" />
        </div>
      )}

      {offer === "off" && (
        <div id="supervised-runs-why">
          <p className="text-zinc-600 dark:text-zinc-400">
            This worker does not take supervised runs. To turn them on, run this on the worker:
          </p>
          <CopyCommand command={RUNS_ON_COMMAND} testId="supervised-runs-command" />
          <p className="mt-2 text-zinc-500 dark:text-zinc-400">
            It restarts the worker. <code className="font-mono">ro-worker runs status</code> says
            what is still missing.
          </p>
        </div>
      )}

      {offer === "offline" && (
        <p id="supervised-runs-why" className="text-zinc-600 dark:text-zinc-400">
          The worker is offline. What it offers is known once it connects again.
        </p>
      )}
      {offer === "unknown" && (
        <p id="supervised-runs-why" className="text-zinc-600 dark:text-zinc-400">
          This control plane does not serve supervised runs.
        </p>
      )}
    </div>
  );
}
