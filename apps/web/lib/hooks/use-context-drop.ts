import { type ClipboardEvent, type DragEvent, useEffect, useRef, useState } from "react";

import { hasPendingUpload, namePastedFiles } from "../context-slot";
import type { ContextSlot } from "./use-context-slot";

export interface DropHandlers {
  onDragEnter?: (e: DragEvent) => void;
  onDragOver?: (e: DragEvent) => void;
  onDragLeave?: (e: DragEvent) => void;
  onDrop?: (e: DragEvent) => void;
}

const hasFiles = (e: DragEvent) => Array.from(e.dataTransfer.types).includes("Files");

/**
 * Files dropped on the terminal or the Explorer, or pasted into the
 * terminal, go to the selected project's context slot (spec §4.6, D-069).
 * `folder` is null for the Home tab, which has none; `block` says why the
 * slot cannot take files now.
 */
export function useContextDrop({
  folder,
  block,
  context,
}: {
  folder: string | null;
  block: { text: string } | null;
  context: ContextSlot;
}) {
  // A counter, since entering a child leaves its parent.
  const dragDepth = useRef(0);
  const [dragging, setDragging] = useState(false);
  const [pasteNotice, setPasteNotice] = useState<string | null>(null);
  const pastePreparing = useRef(false);
  const pasteAwaiting = useRef<number | null>(null);
  const activeUploads = useRef(context.uploads);
  useEffect(() => {
    activeUploads.current = context.uploads;
    if (
      pasteAwaiting.current !== null &&
      context.uploads.some((upload) => upload.id === pasteAwaiting.current)
    ) {
      pasteAwaiting.current = null;
      pastePreparing.current = false;
    }
  }, [context.uploads]);

  const dropHandlers: DropHandlers =
    folder === null
      ? {}
      : {
          onDragEnter: (e) => {
            if (!hasFiles(e)) return;
            e.preventDefault();
            dragDepth.current += 1;
            setDragging(true);
          },
          onDragOver: (e) => {
            if (!hasFiles(e)) return;
            // Without this the browser opens the file in place of the page.
            e.preventDefault();
            e.dataTransfer.dropEffect = block ? "none" : "copy";
          },
          onDragLeave: (e) => {
            if (!hasFiles(e)) return;
            dragDepth.current = Math.max(0, dragDepth.current - 1);
            if (dragDepth.current === 0) setDragging(false);
          },
          onDrop: (e) => {
            if (!hasFiles(e)) return;
            e.preventDefault();
            dragDepth.current = 0;
            setDragging(false);
            if (block) return;
            context.add(folder, Array.from(e.dataTransfer.files));
          },
        };

  // File clipboard items belong to the context slot; ordinary text is left
  // to xterm.js so its normal and bracketed-paste behavior stays unchanged.
  const onTerminalPaste = (event: ClipboardEvent<HTMLDivElement>) => {
    if (!(event.target as Element).closest(".xterm")) return;
    const files = Array.from(event.clipboardData.files);
    if (!files.length) return;
    event.preventDefault();
    event.stopPropagation();
    if (folder === null || block) {
      setPasteNotice(block?.text ?? "Home does not have a context folder.");
      return;
    }
    if (pastePreparing.current) {
      setPasteNotice("A pasted file is being prepared. Paste again in a moment.");
      return;
    }
    if (hasPendingUpload(context.uploads)) {
      setPasteNotice("Wait for the current upload to finish, then paste again.");
      return;
    }
    setPasteNotice(null);
    pastePreparing.current = true;
    const named = namePastedFiles(files);
    void context
      .refresh(folder)
      .then((known) => {
        if (known === null) {
          setPasteNotice("Could not check the context folder. Try pasting again.");
          pastePreparing.current = false;
        } else if (hasPendingUpload(activeUploads.current)) {
          setPasteNotice("Wait for the current upload to finish, then paste again.");
          pastePreparing.current = false;
        } else {
          const id = context.add(folder, named, known);
          if (id === undefined) pastePreparing.current = false;
          else pasteAwaiting.current = id;
        }
      })
      .catch(() => {
        setPasteNotice("Could not check the context folder. Try pasting again.");
        pastePreparing.current = false;
      });
  };

  return {
    /** A file is being dragged over a drop target. */
    dragging,
    dropHandlers,
    pasteNotice,
    dismissPasteNotice: () => setPasteNotice(null),
    onTerminalPaste,
  };
}
