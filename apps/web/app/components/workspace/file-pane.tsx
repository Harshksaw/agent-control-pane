"use client";

import { type KeyboardEvent, type PointerEvent, useRef } from "react";
import { Pin, X, cn } from "@ro/ui";

import { type FileTab, type FileTabs, activeTab } from "@/lib/file-tabs";
import { FilePreview } from "./file-preview";

interface FilePaneProps {
  workerId: string;
  state: FileTabs;
  /** The folder the Explorer shows: where a link starting with / begins. */
  root: string;
  onActivate: (path: string) => void;
  onPin: (path: string) => void;
  onClose: (path: string) => void;
  onCloseAll: () => void;
  onOpenFile: (path: string, anchor: string | null) => void;
  onGone: (path: string) => void;
}

/**
 * The files open beside the terminal: a strip of tabs over the active file's
 * preview. A tab shown in italics is the preview tab, which the next file
 * opened takes the place of; pinning keeps it.
 */
export function FilePane({
  workerId,
  state,
  root,
  onActivate,
  onPin,
  onClose,
  onCloseAll,
  onOpenFile,
  onGone,
}: FilePaneProps) {
  const active = activeTab(state);
  return (
    <section
      aria-label="Open files"
      data-testid="file-pane"
      className="flex h-full min-h-0 min-w-0 flex-1 flex-col gap-2"
    >
      <div
        role="tablist"
        aria-label="Open files"
        className="flex min-w-0 shrink-0 items-center gap-1 overflow-x-auto"
      >
        {state.tabs.map((tab) => (
          <FileTabButton
            key={tab.path}
            tab={tab}
            active={tab.path === state.active}
            onActivate={() => onActivate(tab.path)}
            onPin={() => onPin(tab.path)}
            onClose={() => onClose(tab.path)}
          />
        ))}
        {state.tabs.length > 1 && (
          <button
            type="button"
            data-testid="file-pane-close-all"
            onClick={onCloseAll}
            className="ml-auto shrink-0 rounded-md px-2 py-1 text-[11px] font-medium text-zinc-500 hover:bg-zinc-100 hover:text-zinc-800 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
          >
            Close all
          </button>
        )}
      </div>
      <div className="relative min-h-0 flex-1">
        {active && (
          <FilePreview
            key={active.path}
            variant="pane"
            workerId={workerId}
            entry={active}
            root={root}
            anchor={active.anchor}
            onOpenFile={onOpenFile}
            onClose={() => onClose(active.path)}
            onGone={onGone}
          />
        )}
      </div>
    </section>
  );
}

function FileTabButton({
  tab,
  active,
  onActivate,
  onPin,
  onClose,
}: {
  tab: FileTab;
  active: boolean;
  onActivate: () => void;
  onPin: () => void;
  onClose: () => void;
}) {
  return (
    <div
      data-testid="file-tab"
      data-path={tab.path}
      data-active={active}
      data-pinned={tab.pinned}
      className={cn(
        "group flex max-w-[11rem] shrink-0 items-center rounded-md border text-xs transition-colors",
        active
          ? "border-blue-300 bg-blue-50 text-blue-800 dark:border-blue-800 dark:bg-blue-950/50 dark:text-blue-200"
          : "border-zinc-200 bg-white text-zinc-600 hover:border-zinc-300 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-300",
      )}
    >
      <button
        type="button"
        role="tab"
        aria-selected={active}
        title={tab.path}
        onClick={onActivate}
        onDoubleClick={onPin}
        className={cn(
          "flex min-w-0 items-center gap-1 rounded-l-md py-1 pl-2 pr-1 outline-none focus-visible:ring-2 focus-visible:ring-blue-500",
          !tab.pinned && "italic",
        )}
      >
        {tab.pinned && <Pin aria-hidden="true" className="h-3 w-3 shrink-0" />}
        <span className="truncate">
          <bdi>{tab.name}</bdi>
        </span>
      </button>
      <button
        type="button"
        data-testid="file-tab-close"
        aria-label={`Close ${tab.name}`}
        onClick={onClose}
        className="mr-0.5 inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-zinc-400 hover:bg-zinc-200 hover:text-zinc-800 dark:hover:bg-zinc-700 dark:hover:text-zinc-100"
      >
        <X aria-hidden="true" className="h-3 w-3" />
      </button>
    </div>
  );
}

interface ResizerProps {
  /** The pane's share of the width, 0–1. */
  share: number;
  min: number;
  max: number;
  /** The element whose width the pane shares with the terminal. */
  container: React.RefObject<HTMLElement | null>;
  onChange: (share: number) => void;
  onCommit: (share: number) => void;
}

/** The drag handle between the terminal and the file pane. Arrow keys resize too. */
export function PaneResizer({ share, min, max, container, onChange, onCommit }: ResizerProps) {
  const dragging = useRef(false);
  const latest = useRef<number | null>(null);

  const shareAt = (clientX: number): number | null => {
    const box = container.current?.getBoundingClientRect();
    if (!box || box.width <= 0) return null;
    return (box.right - clientX) / box.width;
  };
  const clamp = (n: number) => Math.min(max, Math.max(min, n));

  const onPointerDown = (e: PointerEvent<HTMLDivElement>) => {
    dragging.current = true;
    latest.current = null;
    e.currentTarget.setPointerCapture(e.pointerId);
    e.preventDefault();
  };
  const onPointerMove = (e: PointerEvent<HTMLDivElement>) => {
    if (!dragging.current) return;
    const next = shareAt(e.clientX);
    if (next === null) return;
    latest.current = clamp(next);
    onChange(latest.current);
  };
  const end = (e: PointerEvent<HTMLDivElement>) => {
    if (!dragging.current) return;
    dragging.current = false;
    e.currentTarget.releasePointerCapture(e.pointerId);
    if (latest.current !== null) onCommit(latest.current);
  };
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const step = e.shiftKey ? 0.1 : 0.03;
    let next: number | null = null;
    // The pane is on the right: Left widens it, Right narrows it.
    if (e.key === "ArrowLeft") next = clamp(share + step);
    if (e.key === "ArrowRight") next = clamp(share - step);
    if (next === null) return;
    e.preventDefault();
    onChange(next);
    onCommit(next);
  };

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label="Resize file pane"
      aria-valuemin={Math.round(min * 100)}
      aria-valuemax={Math.round(max * 100)}
      aria-valuenow={Math.round(share * 100)}
      tabIndex={0}
      data-testid="file-pane-resizer"
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={end}
      onPointerCancel={end}
      onKeyDown={onKeyDown}
      className="group -mx-2 flex w-4 shrink-0 cursor-col-resize touch-none items-stretch justify-center outline-none"
    >
      <span className="my-2 w-px rounded bg-zinc-200 transition-colors group-hover:bg-blue-400 group-focus-visible:bg-blue-500 dark:bg-zinc-700" />
    </div>
  );
}
