"use client";

import { useEffect, useId, useRef, useState } from "react";
import type { Worker } from "@ro/api-client";
import { Badge, Button, cn } from "@ro/ui";

import { api } from "@/lib/api";
import {
  autoUpdateProblemText,
  autoUpdateSavedText,
  autoUpdateSwitch,
} from "@/lib/worker-controls";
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

type Asking = "check" | "install" | "auto";

/**
 * The worker's versions and what the owner can do about them (D-056):
 * Check for update and Update now, and the auto-update switch (D-057). The
 * worker decides: it installs only a signed release the server offers,
 * never during a run, never a downgrade. One request at a time: the control
 * plane relays one update request per worker.
 */
export function WorkerUpdatePanel({ worker, onChanged }: WorkerUpdatePanelProps) {
  const view = updateView(worker);
  const [asking, setAsking] = useState<Asking | null>(null);
  const [outcome, setOutcome] = useState<{ text: string; failed: boolean } | null>(null);
  // The setting the worker answered with, until a poll shows the same.
  const [pending, setPending] = useState<boolean | null>(null);
  const clearTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const pendingTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(
    () => () => {
      if (clearTimer.current) clearTimeout(clearTimer.current);
      if (pendingTimer.current) clearTimeout(pendingTimer.current);
    },
    [],
  );
  const ids = useId();
  // A poll that agrees with the answer ends the override.
  if (pending !== null && worker.update && worker.update.auto_update === pending) {
    setPending(null);
  }
  const sw = autoUpdateSwitch(worker, asking === "auto", pending);

  if (!view || !sw) return null;

  const ask = async (kind: Asking) => {
    if (asking) return;
    setAsking(kind);
    setOutcome(null);
    if (clearTimer.current) clearTimeout(clearTimer.current);
    try {
      if (kind === "auto") {
        const enabled = !sw.checked;
        const info = await api.setWorkerAutoUpdate(worker.id, enabled);
        setPending(info.auto_update);
        // A later change made elsewhere wins after a while.
        if (pendingTimer.current) clearTimeout(pendingTimer.current);
        pendingTimer.current = setTimeout(() => setPending(null), OUTCOME_MS);
        setOutcome({ text: autoUpdateSavedText(enabled, info), failed: false });
      } else {
        const info =
          kind === "check"
            ? await api.checkWorkerUpdate(worker.id)
            : await api.installWorkerUpdate(worker.id);
        setOutcome({ text: outcomeText(kind, info), failed: false });
      }
    } catch (err: unknown) {
      setOutcome({
        text: kind === "auto" ? autoUpdateProblemText(err) : updateProblemText(err),
        failed: true,
      });
    } finally {
      setAsking(null);
      onChanged();
      clearTimer.current = setTimeout(() => setOutcome(null), OUTCOME_MS);
    }
  };

  const switchLabelId = `${ids}-auto-label`;
  const switchWhyId = `${ids}-auto-why`;
  // While its own change is saving the switch keeps the keyboard focus:
  // aria-disabled, not disabled (ask ignores a second press).
  const switchBlocked = sw.reason !== "" || (asking !== null && asking !== "auto");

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
      <div data-testid="worker-update-auto" className="space-y-1">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span id={switchLabelId} className="font-medium text-zinc-700 dark:text-zinc-200">
            Auto-update
          </span>
          <button
            type="button"
            role="switch"
            data-testid="worker-update-auto-switch"
            aria-checked={sw.checked}
            aria-labelledby={switchLabelId}
            aria-describedby={sw.reason || sw.note ? switchWhyId : undefined}
            aria-busy={asking === "auto"}
            aria-disabled={asking === "auto" || undefined}
            disabled={switchBlocked}
            onClick={() => void ask("auto")}
            className={cn(
              "relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors",
              "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-blue-500 focus-visible:ring-offset-2 dark:focus-visible:ring-offset-zinc-900",
              "disabled:cursor-not-allowed disabled:opacity-60",
              sw.checked
                ? "border-blue-600 bg-blue-600 dark:border-blue-500 dark:bg-blue-500"
                : "border-zinc-300 bg-zinc-200 dark:border-zinc-600 dark:bg-zinc-700",
            )}
          >
            <span
              aria-hidden="true"
              className={cn(
                "inline-block size-3.5 rounded-full bg-white shadow transition-transform",
                sw.checked ? "translate-x-4" : "translate-x-0.5",
              )}
            />
          </button>
          <span
            data-testid="worker-update-auto-state"
            aria-live="polite"
            className="text-zinc-600 dark:text-zinc-300"
          >
            {sw.text}
          </span>
          {sw.downloading && (
            <Badge data-testid="worker-update-auto-downloading" variant="info">
              downloading
            </Badge>
          )}
        </div>
        {(sw.reason || sw.note) && (
          <p
            id={switchWhyId}
            data-testid="worker-update-auto-why"
            className="text-zinc-500 dark:text-zinc-400"
          >
            {[sw.reason, sw.note].filter(Boolean).join(" ")}
          </p>
        )}
      </div>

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
