"use client";

import { type ReactNode, useRef } from "react";

import { FILE_PANE_MAX, FILE_PANE_MIN, writePaneShare } from "@/lib/file-tabs";
import type { FileTabsState } from "@/lib/hooks/use-file-tabs";
import { FilePane, PaneResizer } from "./file-pane";
import { FilePreview } from "./file-preview";

/**
 * The terminal and the files open beside it (spec §4.6). From 1024 px they
 * share the width; below that the active file covers the terminal. The
 * terminal stays mounted either way, and in focus mode no file shows.
 */
export function TerminalSplit({
  workerId,
  root,
  fileTabs,
  wide,
  inFocus,
  onGone,
  children,
}: {
  workerId: string;
  /** The folder relative links resolve against. */
  root: string;
  fileTabs: FileTabsState;
  wide: boolean;
  inFocus: boolean;
  /** A file that is no longer there: its folder's listing is stale. */
  onGone: (path: string) => void;
  /** The terminal column. */
  children: ReactNode;
}) {
  const split = useRef<HTMLDivElement>(null);
  const { files, dispatch, current, followLink, share, setShare } = fileTabs;
  const shown = current && !inFocus ? current : null;
  return (
    <div ref={split} className="flex min-h-0 min-w-0 flex-1 gap-4">
      <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">
        {children}
        {shown && !wide && (
          <FilePreview
            key={shown.path}
            workerId={workerId}
            entry={shown}
            root={root}
            anchor={shown.anchor}
            onOpenFile={followLink}
            onClose={() => dispatch({ type: "closeAll" })}
            onGone={onGone}
          />
        )}
      </div>
      {shown && wide && (
        <>
          <PaneResizer
            share={share}
            min={FILE_PANE_MIN}
            max={FILE_PANE_MAX}
            container={split}
            onChange={setShare}
            onCommit={(next) => writePaneShare(window.localStorage, next)}
          />
          <div
            data-testid="file-pane-column"
            style={{ flexBasis: `${share * 100}%` }}
            className="flex min-h-0 min-w-0 shrink-0 grow-0 flex-col"
          >
            <FilePane
              workerId={workerId}
              state={files}
              root={root}
              onActivate={(path) => dispatch({ type: "activate", path })}
              onPin={(path) => dispatch({ type: "pin", path })}
              onClose={(path) => dispatch({ type: "close", path })}
              onCloseAll={() => dispatch({ type: "closeAll" })}
              onOpenFile={followLink}
              onGone={onGone}
            />
          </div>
        </>
      )}
    </div>
  );
}
