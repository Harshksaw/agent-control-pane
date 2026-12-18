"use client";

import type { Worker, WorkerUpdate } from "@ro/api-client";

import { RenameWorkerDialog } from "../rename-worker-dialog";
import { RevokeWorkerDialog } from "../revoke-worker-dialog";
import { RemoveWorkerDialog } from "./remove-worker-dialog";

export type WorkerDialog = "rename" | "revoke" | "remove";

/**
 * The worker's dialogs, at most one open: rename and icon (§12.3), revoke
 * (§5.2, U5) and remove (D-060). They hold no API knowledge; the page
 * passes the calls.
 */
export function WorkerDialogs({
  worker,
  open,
  onOpenChange,
  onSave,
  onRevoke,
  onRemove,
  onOnline,
}: {
  worker: Worker;
  open: WorkerDialog | null;
  onOpenChange: (dialog: WorkerDialog | null) => void;
  onSave: (update: WorkerUpdate) => Promise<void>;
  onRevoke: () => Promise<void>;
  onRemove: () => Promise<void>;
  onOnline: () => void;
}) {
  const props = (name: WorkerDialog) => ({
    open: open === name,
    onOpenChange: (next: boolean) => onOpenChange(next ? name : null),
  });
  return (
    <>
      <RenameWorkerDialog
        worker={worker}
        {...props("rename")}
        onSave={async (update) => {
          await onSave(update);
          onOpenChange(null);
        }}
      />
      <RevokeWorkerDialog {...props("revoke")} onConfirm={onRevoke} />
      <RemoveWorkerDialog
        worker={worker}
        {...props("remove")}
        onConfirm={onRemove}
        onOnline={onOnline}
      />
    </>
  );
}
