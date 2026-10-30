"use client";

import { useEffect, useId, useRef, useState } from "react";
import type { TerminalSession, Worker } from "@ro/api-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@ro/ui";

import { api } from "@/lib/api";
import {
  endAllProblemText,
  endAllQuestion,
  endAllResultText,
  endAllView,
  restartAccepted,
  restartBaseline,
  restartProblemText,
  restartRetryAfterMs,
  restartView,
  type RestartTrack,
} from "@/lib/worker-controls";

/** How long a result stays on the panel. */
const RESULT_MS = 30_000;
/** How long "Restarted" stays once the worker is back. */
const BACK_MS = 12_000;

/** What the page keeps for the controls, so they survive moving between the rail and Details. */
export interface WorkerControlsState {
  sessions: TerminalSession[];
  restart: RestartTrack | null;
  onRestartTrack: (track: RestartTrack | null) => void;
}

interface WorkerControlsProps extends WorkerControlsState {
  worker: Worker;
  /** Called after a request, so the page asks for the worker again soon. */
  onChanged: () => void;
}

type Asking = "restart" | "end-all";

/**
 * Restart worker and End all agents (D-057). Both ask first. A restart is
 * followed until the worker's last_connected_at moves on; End all says
 * what it sent and which tabs it skipped, and why.
 */
export function WorkerControls({
  worker,
  sessions,
  restart,
  onRestartTrack,
  onChanged,
}: WorkerControlsProps) {
  const ids = useId();
  const [now, setNow] = useState(() => Date.now());
  const [confirm, setConfirm] = useState<{ kind: Asking; count: number } | null>(null);
  const [sending, setSending] = useState(false);
  const [restartOutcome, setRestartOutcome] = useState<string | null>(null);
  const [endOutcome, setEndOutcome] = useState<{
    summary: string;
    skipped: string[];
    failed: boolean;
  } | null>(null);
  const timers = useRef<Partial<Record<"restart" | "end", ReturnType<typeof setTimeout>>>>({});
  useEffect(() => {
    const t = timers.current;
    return () => Object.values(t).forEach(clearTimeout);
  }, []);

  const rv = restartView(worker, restart, now);
  const ev = endAllView(worker, sessions);

  // A clock for the 60 s wait and the one-a-minute limit, only while either runs.
  const mine = restart !== null && restart.workerId === worker.id ? restart : null;
  const ticking = mine !== null && (rv.phase === "restarting" || now < mine.notBeforeMs);
  useEffect(() => {
    if (!ticking) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [ticking]);

  // "Restarted" stays a while, then the panel stops following it.
  const back = rv.phase === "back";
  useEffect(() => {
    if (!back || !mine) return;
    const t = setTimeout(() => onRestartTrack({ ...mine, acceptedAtMs: null }), BACK_MS);
    return () => clearTimeout(t);
  }, [back, mine, onRestartTrack]);

  const show = (which: "restart" | "end", clear: () => void) => {
    if (timers.current[which]) clearTimeout(timers.current[which]);
    timers.current[which] = setTimeout(clear, RESULT_MS);
  };

  const doRestart = async () => {
    const since = restartBaseline(worker);
    setRestartOutcome(null);
    try {
      await api.restartWorker(worker.id);
      const t = Date.now();
      onRestartTrack(restartAccepted(worker, since, t));
      setNow(t);
    } catch (err: unknown) {
      const wait = restartRetryAfterMs(err);
      if (wait !== null) {
        const t = Date.now();
        onRestartTrack({
          workerId: worker.id,
          acceptedAtMs: null,
          sinceMs: since,
          notBeforeMs: t + wait,
        });
        setNow(t);
      }
      setRestartOutcome(restartProblemText(err));
      show("restart", () => setRestartOutcome(null));
    }
  };

  const doEndAll = async () => {
    setEndOutcome(null);
    try {
      const result = await api.endAllTerminals(worker.id);
      setEndOutcome({ ...endAllResultText(result, sessions), failed: false });
    } catch (err: unknown) {
      setEndOutcome({ summary: endAllProblemText(err), skipped: [], failed: true });
    }
    show("end", () => setEndOutcome(null));
  };

  const send = async () => {
    if (!confirm || sending) return;
    setSending(true);
    try {
      await (confirm.kind === "restart" ? doRestart() : doEndAll());
    } finally {
      setSending(false);
      setConfirm(null);
      onChanged();
    }
  };

  // The dialog keeps its words while it closes.
  const [shown, setShown] = useState(confirm);
  if (confirm !== null && confirm !== shown) setShown(confirm);

  const restartWhyId = `${ids}-restart-why`;
  const endWhyId = `${ids}-end-why`;
  const question =
    shown?.kind === "end-all"
      ? endAllQuestion(worker, shown.count)
      : {
          title: `Restart ${worker.display_name}?`,
          body: "The worker program stops and starts again, usually within seconds. Its agents keep running in their terminals, and open terminals reconnect. The folders are not touched. It refuses while a supervised run is active.",
        };

  return (
    <div
      data-testid="worker-controls"
      className="space-y-2 border-t border-zinc-100 pt-3 text-xs dark:border-zinc-800"
    >
      <div className="flex flex-wrap gap-2">
        <Button
          type="button"
          size="sm"
          variant="outline"
          data-testid="worker-restart"
          disabled={!rv.enabled || sending}
          aria-describedby={rv.reason ? restartWhyId : undefined}
          onClick={() => setConfirm({ kind: "restart", count: 0 })}
        >
          {rv.phase === "restarting" ? "Restarting…" : "Restart worker"}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="outline"
          data-testid="worker-end-all"
          disabled={!ev.enabled || sending}
          aria-describedby={ev.reason ? endWhyId : undefined}
          onClick={() => setConfirm({ kind: "end-all", count: ev.count })}
          className="text-red-700 dark:text-red-400"
        >
          {ev.label}
        </Button>
      </div>

      {rv.reason && (
        <p
          id={restartWhyId}
          data-testid="worker-restart-why"
          className="text-zinc-500 dark:text-zinc-400"
        >
          Restart worker: {rv.reason}
        </p>
      )}
      {ev.reason && (
        <p
          id={endWhyId}
          data-testid="worker-end-all-why"
          className="text-zinc-500 dark:text-zinc-400"
        >
          End all agents: {ev.reason}
        </p>
      )}

      {/* Live regions stay mounted, so a screen reader hears each change. */}
      <div aria-live="polite" className="space-y-2">
        {rv.status && (
          <p
            data-testid="worker-restart-status"
            data-phase={rv.phase}
            className={
              rv.phase === "late"
                ? "text-amber-700 dark:text-amber-400"
                : rv.phase === "back"
                  ? "text-emerald-700 dark:text-emerald-400"
                  : "text-zinc-600 dark:text-zinc-300"
            }
          >
            {rv.status}
          </p>
        )}
        {restartOutcome && (
          <p data-testid="worker-restart-outcome" className="text-red-600 dark:text-red-400">
            {restartOutcome}
          </p>
        )}
        {endOutcome && (
          <div
            data-testid="worker-end-all-outcome"
            className={
              endOutcome.failed
                ? "text-red-600 dark:text-red-400"
                : "text-zinc-700 dark:text-zinc-200"
            }
          >
            <p>{endOutcome.summary}</p>
            {endOutcome.skipped.length > 0 && (
              <ul className="mt-1 list-disc space-y-0.5 pl-4 text-zinc-500 dark:text-zinc-400">
                {endOutcome.skipped.map((line, i) => (
                  <li key={i}>{line}</li>
                ))}
              </ul>
            )}
          </div>
        )}
      </div>

      <Dialog
        open={confirm !== null}
        onOpenChange={(open) => !open && !sending && setConfirm(null)}
      >
        <DialogContent data-testid="worker-control-dialog">
          <div className="space-y-4">
            <DialogHeader className="border-b-0 pb-0">
              <DialogTitle>{question.title}</DialogTitle>
              <DialogDescription
                data-testid="worker-control-dialog-text"
                className="text-sm leading-relaxed"
              >
                {question.body}
              </DialogDescription>
            </DialogHeader>
            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => setConfirm(null)}
                disabled={sending}
              >
                Cancel
              </Button>
              <Button
                type="button"
                data-testid="worker-control-confirm"
                variant={shown?.kind === "end-all" ? "destructive" : "default"}
                onClick={() => void send()}
                disabled={sending}
              >
                {shown?.kind === "end-all"
                  ? sending
                    ? "Ending…"
                    : shown.count === 1
                      ? "End 1 agent"
                      : `End ${shown.count} agents`
                  : sending
                    ? "Asking the worker…"
                    : "Restart worker"}
              </Button>
            </DialogFooter>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
