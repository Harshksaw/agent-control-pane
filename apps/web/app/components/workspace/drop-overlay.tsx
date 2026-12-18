"use client";

import { Paperclip, cn } from "@ro/ui";

import { folderName } from "@/lib/agent-folders";

/** Why a file pasted into the terminal was not added. */
export function PasteNotice({ text, onDismiss }: { text: string; onDismiss: () => void }) {
  return (
    <div
      data-testid="context-paste-unavailable"
      role="alert"
      className="absolute right-3 top-3 z-30 rounded-lg bg-amber-100 px-3 py-2 text-xs text-amber-900"
    >
      {text}{" "}
      <button type="button" aria-label="Dismiss" onClick={onDismiss}>
        ×
      </button>
    </div>
  );
}

/** Over a drop target while a file is dragged: where it goes, or why it cannot. */
export function DropOverlay({ folder, block }: { folder: string; block: { text: string } | null }) {
  return (
    <div
      data-testid="context-drop-overlay"
      className={cn(
        "pointer-events-none absolute inset-0 z-20 flex items-center justify-center rounded-xl border-2 border-dashed",
        block
          ? "border-zinc-400 bg-zinc-100/85 dark:bg-zinc-900/85"
          : "border-blue-500 bg-blue-50/85 dark:bg-blue-950/70",
      )}
    >
      <p className="flex items-center gap-2 px-4 text-center text-sm font-semibold text-zinc-800 dark:text-zinc-100">
        <Paperclip aria-hidden="true" className="h-4 w-4 shrink-0" />
        {block ? (
          block.text
        ) : (
          <span>
            Add to <bdi>{folderName(folder) || folder}</bdi>&apos;s context
          </span>
        )}
      </p>
    </div>
  );
}
