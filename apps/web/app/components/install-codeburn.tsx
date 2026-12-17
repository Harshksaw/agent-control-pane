"use client";

import { useState } from "react";
import type { Worker } from "@ro/api-client";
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
  readerInstallProblemText,
  readerInstallQuestion,
  readerInstallView,
} from "@/lib/usage-reader";

/**
 * Install CodeBurn from the dashboard (D-088): a button where the worker can
 * install it, a confirmation that says what runs, and the install's progress
 * from the worker's usage_reader. Renders nothing when there is nothing to
 * offer, so the section's command to run by hand stays the way to do it.
 */
export function InstallCodeBurn({
  worker,
  testId,
  onChanged,
}: {
  worker: Worker;
  testId: string;
  /** Called after a request, so the page asks for the worker again soon. */
  onChanged?: (() => void) | undefined;
}) {
  const [asking, setAsking] = useState(false);
  const [sending, setSending] = useState(false);
  // The reported_at of the status the click was made on, once taken.
  const [startedOn, setStartedOn] = useState<string | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const view = readerInstallView(worker.usage_reader, sending, startedOn);
  if (view.kind === "hidden") return null;

  const id = `${testId}-install`;
  const offer = view.kind === "offer" ? view : view.kind === "failed" && view.label ? view : null;
  const label = offer ? (view.kind === "offer" ? view.label : `Try again: ${offer.label}`) : "";
  // From the status, not the view: the view turns to installing while the
  // request is on its way, with the question still open.
  const version = worker.usage_reader?.offered_version ?? "";
  const question = readerInstallQuestion(worker.display_name, version);

  const send = async () => {
    const clickedOn = worker.usage_reader?.reported_at ?? null;
    setSending(true);
    setProblem(null);
    try {
      await api.installUsageReader(worker.id);
      setStartedOn(clickedOn);
      setAsking(false);
      onChanged?.();
    } catch (err: unknown) {
      setStartedOn(null);
      setAsking(false);
      setProblem(readerInstallProblemText(err));
    } finally {
      setSending(false);
    }
  };

  return (
    <div data-testid={id} data-state={view.kind} className="space-y-2">
      {view.kind !== "offer" && (
        <p
          data-testid={`${id}-text`}
          className={
            view.kind === "failed"
              ? "text-rose-700 dark:text-rose-400"
              : view.kind === "installed"
                ? "text-emerald-700 dark:text-emerald-400"
                : "text-zinc-600 dark:text-zinc-300"
          }
          role={view.kind === "installing" ? "status" : undefined}
        >
          {view.text}
        </p>
      )}
      {offer && (
        <Button
          type="button"
          size="sm"
          data-testid={`${id}-button`}
          onClick={() => {
            setProblem(null);
            setAsking(true);
          }}
        >
          {label}
        </Button>
      )}
      {problem && (
        <p data-testid={`${id}-problem`} className="text-rose-700 dark:text-rose-400">
          {problem}
        </p>
      )}

      <Dialog open={asking} onOpenChange={(open) => !open && !sending && setAsking(false)}>
        <DialogContent data-testid={`${id}-dialog`}>
          <div className="space-y-4">
            <DialogHeader className="border-b-0 pb-0">
              <DialogTitle>{question.title}</DialogTitle>
              <DialogDescription
                data-testid={`${id}-dialog-text`}
                className="text-sm leading-relaxed"
              >
                {question.body}
              </DialogDescription>
            </DialogHeader>
            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={() => setAsking(false)}
                disabled={sending}
              >
                Cancel
              </Button>
              <Button
                type="button"
                data-testid={`${id}-confirm`}
                onClick={() => void send()}
                disabled={sending}
              >
                {sending ? "Asking the worker…" : `Install CodeBurn ${version}`}
              </Button>
            </DialogFooter>
          </div>
        </DialogContent>
      </Dialog>
    </div>
  );
}
