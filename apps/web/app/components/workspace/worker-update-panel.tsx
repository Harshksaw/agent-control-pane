"use client";

import { useEffect, useRef, useState } from "react";
import type { Worker } from "@ro/api-client";
import { Badge, Button } from "@ro/ui";

import { api } from "@/lib/api";
import { outcomeText, updateProblemText, updateView, type UpdateTone } from "@/lib/worker-update";

const BADGE: Record<UpdateTone, "success" | "info" | "warning" | "destructive" | "secondary"> = {
  ok: "success",
  info: "info",
  warn: "warning",
  bad: "destructive",
  muted: "secondary",
};

/** How long a result stays on the panel before the next poll's state replaces it. */
const OUTCOME_MS = 12_000;

interface WorkerUpdatePanelProps {
  worker: Worker;
  /** Called after a request, so the page asks for the worker again soon. */
  onChanged: () => void;
}

/**
 * The worker's versions and what the owner can do about them (D-056):
 * Check for update and Update now. The worker decides: it installs only a
 * signed release the server offers, never during a run, never a downgrade.
 */
export function WorkerUpdatePanel({ worker, onChanged }: WorkerUpdatePanelProps) {
  const view = updateView(worker);
  const [asking, setAsking] = useState<"check" | "install" | null>(null);
  const [outcome, setOutcome] = useState<{ text: string; failed: boolean } | null>(null);
  const clearTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => () => void (clearTimer.current && clearTimeout(clearTimer.current)), []);

  if (!view) return null;

  const ask = async (kind: "check" | "install") => {
    if (asking) return;
    setAsking(kind);
    setOutcome(null);
    if (clearTimer.current) clearTimeout(clearTimer.current);
    try {
      const info =
        kind === "check"
          ? await api.checkWorkerUpdate(worker.id)
          : await api.installWorkerUpdate(worker.id);
      setOutcome({ text: outcomeText(kind, info), failed: false });
    } catch (err: unknown) {
      setOutcome({ text: updateProblemText(err), failed: true });
    } finally {
      setAsking(null);
      onChanged();
      clearTimer.current = setTimeout(() => setOutcome(null), OUTCOME_MS);
    }
  };

  const why = [
    !view.check.enabled && view.check.reason,
    !view.install.enabled && view.install.reason,
  ]
    .filter((r): r is string => Boolean(r))
    .filter((r, i, all) => all.indexOf(r) === i);

  return (
    <div data-testid="worker-update" className="space-y-3 text-xs">
      <div className="flex items-center justify-between gap-3">
        <span
          data-testid="worker-update-versions"
          className="font-mono text-zinc-900 dark:text-zinc-100"
        >
          {view.current || "unknown"}
          {view.offered && view.offered !== view.current && (
            <span className="text-zinc-500 dark:text-zinc-400"> → {view.offered}</span>
          )}
        </span>
        <Badge data-testid="worker-update-state" variant={BADGE[view.tone]}>
          {view.label}
        </Badge>
      </div>

      <p data-testid="worker-update-summary" className="text-zinc-600 dark:text-zinc-300">
        {view.summary}
      </p>
      {view.reason && (
        <p
          data-testid="worker-update-reason"
          className="font-mono text-[11px] text-amber-700 dark:text-amber-400"
        >
          {view.reason}
        </p>
      )}
      <p data-testid="worker-update-auto" className="text-zinc-500 dark:text-zinc-400">
        Auto-update: {view.autoUpdate ? "on" : "off"}
      </p>

      <div className="flex flex-wrap gap-2">
        <Button
          type="button"
          size="sm"
          variant="outline"
          data-testid="worker-update-check"
          disabled={!view.check.enabled || asking !== null}
          aria-describedby={why.length > 0 ? "worker-update-why" : undefined}
          onClick={() => void ask("check")}
        >
          {asking === "check" ? "Checking…" : "Check for update"}
        </Button>
        <Button
          type="button"
          size="sm"
          data-testid="worker-update-install"
          disabled={!view.install.enabled || asking !== null}
          aria-describedby={why.length > 0 ? "worker-update-why" : undefined}
          onClick={() => void ask("install")}
        >
          {asking === "install" ? "Asking…" : "Update now"}
        </Button>
      </div>

      {why.length > 0 && (
        <p
          id="worker-update-why"
          data-testid="worker-update-why"
          className="text-zinc-500 dark:text-zinc-400"
        >
          {why.join(" ")}
        </p>
      )}
      {outcome && (
        <p
          role="status"
          data-testid="worker-update-outcome"
          className={
            outcome.failed
              ? "text-red-600 dark:text-red-400"
              : "text-emerald-700 dark:text-emerald-400"
          }
        >
          {outcome.text}
        </p>
      )}
      <p className="text-[11px] text-zinc-400">
        Updating restarts the worker program. Your agents keep running in their terminals.
      </p>
    </div>
  );
}
