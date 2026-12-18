"use client";

import { ApiError, type Worker } from "@ro/api-client";
import { useState } from "react";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@ro/ui";

interface RemoveWorkerDialogProps {
  worker: Worker;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /**
   * Removes; the page moves on when it resolves. A throw is a refusal, which
   * the dialog explains and stays open for.
   */
  onConfirm: () => Promise<void>;
  /** The control plane refused because the worker is online: look again. */
  onOnline: () => void;
}

/**
 * Remove's confirmation (D-060). It holds no API knowledge itself; a refusal
 * stays in the dialog and says why.
 */
export function RemoveWorkerDialog({
  worker,
  open,
  onOpenChange,
  onConfirm,
  onOnline,
}: RemoveWorkerDialogProps) {
  const [removing, setRemoving] = useState(false);
  const [removeError, setRemoveError] = useState<{ code: string; text: string } | null>(null);
  // Each opening starts without the last refusal.
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    if (open) setRemoveError(null);
  }

  const confirm = async () => {
    setRemoving(true);
    setRemoveError(null);
    try {
      await onConfirm();
      // Stays "Removing…" while the page leaves.
      return;
    } catch (err) {
      const code = err instanceof ApiError ? err.problem?.code : undefined;
      if (code === "worker_online") {
        setRemoveError({
          code,
          text: "This worker reconnected, so it can't be removed. Stop ro-worker on the machine, or revoke it, first.",
        });
        onOnline();
      } else if (code === "executions_unended") {
        setRemoveError({
          code,
          text: "A run is still open on this worker. It can be removed once every run on it has ended.",
        });
      } else {
        console.error("Failed to remove worker", err);
        setRemoveError({ code: "failed", text: "The worker could not be removed. Try again." });
      }
    }
    setRemoving(false);
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!removing) onOpenChange(next);
      }}
    >
      <DialogContent data-testid="remove-confirm-dialog">
        <DialogHeader>
          <DialogTitle className="break-words">Remove {worker.display_name}?</DialogTitle>
          <DialogDescription>
            It disappears from your fleet and can no longer connect. Its history is kept. If the
            machine joins again, it comes back with its history.
          </DialogDescription>
        </DialogHeader>

        {/* "It reconnected" no longer holds once the poll sees it offline again. */}
        {removeError && !(removeError.code === "worker_online" && worker.status === "offline") ? (
          <p
            role="alert"
            data-testid="remove-worker-error"
            className="rounded-md border border-rose-200 bg-rose-50 px-3 py-2 text-sm text-rose-800 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-200"
          >
            {removeError.text}
          </p>
        ) : (
          worker.status !== "offline" && (
            // The worker came online while the dialog was open (the page polls).
            <p
              role="status"
              data-testid="remove-worker-online-hint"
              className="text-sm text-zinc-600 dark:text-zinc-400"
            >
              This worker is online. Stop ro-worker on the machine, or revoke it, to remove it.
            </p>
          )
        )}

        <DialogFooter className="mt-4 gap-2">
          <Button
            type="button"
            variant="outline"
            data-testid="cancel-remove-button"
            onClick={() => onOpenChange(false)}
            disabled={removing}
          >
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            data-testid="confirm-remove-button"
            onClick={confirm}
            disabled={removing || worker.status !== "offline"}
          >
            {removing ? "Removing…" : "Remove"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
