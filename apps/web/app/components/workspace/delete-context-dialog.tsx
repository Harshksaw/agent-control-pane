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

import type { KeepFocus } from "@/lib/hooks/use-keep-focus";

export interface ContextFileTarget {
  folder: string;
  name: string;
}

/** Asks before a file is deleted from a project's context slot (D-069). */
export function DeleteContextDialog({
  target,
  onClose,
  onDelete,
  keepFocus,
}: {
  target: ContextFileTarget | null;
  onClose: () => void;
  /** Rejects with the reason to show. */
  onDelete: (folder: string, name: string) => Promise<void>;
  keepFocus: KeepFocus;
}) {
  const [error, setError] = useState<string | null>(null);
  const [removing, setRemoving] = useState(false);
  // Each file asked about starts without the last one's error.
  const [asked, setAsked] = useState(target);
  if (asked !== target) {
    setAsked(target);
    if (target) setError(null);
  }

  return (
    <Dialog open={target !== null} onOpenChange={(open) => !open && !removing && onClose()}>
      <DialogContent data-testid="context-delete-dialog" {...keepFocus}>
        <DialogHeader>
          <DialogTitle>
            Delete <bdi>{target?.name}</bdi>?
          </DialogTitle>
          <DialogDescription>
            It is removed from this folder&apos;s context on the machine, and agents here can no
            longer read it. This cannot be undone.
          </DialogDescription>
        </DialogHeader>
        {error && (
          <p
            data-testid="context-delete-error"
            role="alert"
            className="text-sm text-rose-600 dark:text-rose-400"
          >
            {error}
          </p>
        )}
        <DialogFooter className="mt-4 gap-2">
          <Button type="button" variant="outline" disabled={removing} onClick={onClose}>
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            data-testid="context-delete-confirm"
            disabled={removing}
            onClick={() => {
              if (!target) return;
              setRemoving(true);
              setError(null);
              onDelete(target.folder, target.name)
                .then(onClose)
                .catch((err: unknown) => setError(err instanceof Error ? err.message : String(err)))
                .finally(() => setRemoving(false));
            }}
          >
            {removing ? "Deleting…" : "Delete"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
