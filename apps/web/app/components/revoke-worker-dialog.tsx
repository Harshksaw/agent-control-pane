"use client";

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

interface RevokeWorkerDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Revokes; the dialog closes when it resolves and says it failed when it throws. */
  onConfirm: () => Promise<void>;
}

/**
 * Revoke's confirmation (spec §5.2, U5), the same from the Details tab and
 * from a sidebar row's ⋯ menu (§11.1). It holds no API knowledge itself.
 */
export function RevokeWorkerDialog({ open, onOpenChange, onConfirm }: RevokeWorkerDialogProps) {
  const [revoking, setRevoking] = useState(false);
  const [failed, setFailed] = useState(false);

  const confirm = async () => {
    setRevoking(true);
    setFailed(false);
    try {
      await onConfirm();
      onOpenChange(false);
    } catch {
      setFailed(true);
    } finally {
      setRevoking(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (revoking) return;
        setFailed(false);
        onOpenChange(next);
      }}
    >
      <DialogContent data-testid="revoke-confirm-dialog">
        <DialogHeader>
          <DialogTitle>Revoke this worker?</DialogTitle>
          <DialogDescription>
            The worker&apos;s credential will be revoked and its connection closed. The machine must
            be joined again with a new code to reconnect.
          </DialogDescription>
        </DialogHeader>

        {failed && (
          <p
            role="alert"
            data-testid="revoke-error"
            className="text-sm text-rose-600 dark:text-rose-400"
          >
            The worker could not be revoked. Try again.
          </p>
        )}

        <DialogFooter className="mt-4 gap-2">
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={revoking}
          >
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            data-testid="confirm-revoke-button"
            onClick={() => void confirm()}
            disabled={revoking}
          >
            {revoking ? "Revoking…" : "Revoke worker"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
