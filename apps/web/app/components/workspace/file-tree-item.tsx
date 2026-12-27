"use client";

import type { ReactNode } from "react";
import { ChevronRight, File, Folder, FolderOpen, Link2, LoaderCircle, cn } from "@ro/ui";

import { type FolderState, type TreeRow, entryNote, gitBadge } from "@/lib/file-browser";
import { ExplorerNotice, TruncatedNote } from "./explorer-notice";
import { FolderMenu } from "./folder-menu";

const BADGE_TONE: Record<string, string> = {
  M: "text-amber-600 bg-amber-500/10 dark:text-amber-400 dark:bg-amber-400/10",
  A: "text-emerald-600 bg-emerald-500/10 dark:text-emerald-400 dark:bg-emerald-400/10",
  U: "text-emerald-600 bg-emerald-500/10 dark:text-emerald-400 dark:bg-emerald-400/10",
  R: "text-blue-600 bg-blue-500/10 dark:text-blue-400 dark:bg-blue-400/10",
  "!": "text-rose-600 bg-rose-500/10 dark:text-rose-400 dark:bg-rose-400/10",
};

/** One row of the Explorer's tree: a file or folder, its git badge and, for a folder, its menu and contents. */
export function FileTreeItem({
  row,
  state,
  selected,
  tabbable,
  itemRef,
  startBlock,
  onAct,
  onFocus,
  onRetry,
  onStartHere,
  children,
}: {
  row: TreeRow;
  state: FolderState | undefined;
  selected: boolean;
  tabbable: boolean;
  itemRef: (el: HTMLLIElement | null) => void;
  startBlock: (path: string) => string | null;
  onAct: () => void;
  onFocus: () => void;
  onRetry: () => void;
  onStartHere: (path: string) => void;
  children: ReactNode;
}) {
  const { entry, level, action, expanded } = row;
  const badge = gitBadge(entry.git);
  const note = entryNote(entry);
  const dim = entry.ignored || entry.invalid_name;
  const isFolder = action === "folder";
  const Glyph =
    entry.kind === "symlink" ? Link2 : isFolder ? (expanded ? FolderOpen : Folder) : File;
  const pad = { paddingLeft: `${4 + (level - 1) * 14}px` };

  return (
    <li
      ref={itemRef}
      role="treeitem"
      aria-level={level}
      aria-expanded={isFolder ? expanded : undefined}
      aria-selected={selected}
      aria-disabled={action === "none" || undefined}
      aria-busy={isFolder && expanded && state?.status === "loading" ? true : undefined}
      tabIndex={tabbable ? 0 : -1}
      data-testid="tree-item"
      data-name={entry.name}
      data-path={entry.path ?? undefined}
      data-kind={entry.kind}
      onFocus={(e) => e.target === e.currentTarget && onFocus()}
      className="tree-item outline-none"
    >
      <div
        className={cn(
          "tree-row group mx-1 flex min-w-0 items-center gap-1 rounded-md pr-1",
          selected
            ? "bg-blue-50 dark:bg-blue-950/40"
            : "hover:bg-zinc-100 dark:hover:bg-zinc-800/70",
        )}
      >
        <div
          onClick={onAct}
          title={note ?? entry.path ?? undefined}
          style={pad}
          className={cn(
            "flex min-w-0 flex-1 items-center gap-1 py-[3px]",
            action === "none" ? "cursor-default" : "cursor-pointer",
            dim && "opacity-55",
          )}
        >
          {isFolder ? (
            <ChevronRight
              aria-hidden="true"
              className={cn(
                "h-3.5 w-3.5 shrink-0 text-zinc-400 transition-transform",
                expanded && "rotate-90",
              )}
            />
          ) : (
            <span aria-hidden="true" className="w-3.5 shrink-0" />
          )}
          <Glyph
            aria-hidden="true"
            data-testid={entry.kind === "symlink" ? "link-icon" : undefined}
            className={cn(
              "h-3.5 w-3.5 shrink-0",
              isFolder ? "text-blue-500 dark:text-blue-400" : "text-zinc-400",
            )}
          />
          <span
            className={cn(
              "min-w-0 truncate",
              entry.ignored
                ? "text-zinc-400 dark:text-zinc-500"
                : "text-zinc-800 dark:text-zinc-200",
              entry.kind === "symlink" && "italic",
            )}
          >
            <bdi data-testid="tree-item-name">{entry.name}</bdi>
          </span>
          {entry.changed_inside && isFolder && (
            <span
              data-testid="changed-dot"
              title="Holds changes"
              className="h-1.5 w-1.5 shrink-0 rounded-full bg-amber-500"
            >
              <span className="sr-only">, holds changes</span>
            </span>
          )}
          {isFolder && expanded && state?.status === "loading" && !state.listing && (
            <LoaderCircle
              aria-hidden="true"
              className="h-3 w-3 shrink-0 animate-spin text-zinc-400"
            />
          )}
        </div>
        {badge && (
          <span
            data-testid="git-badge"
            title={badge.label}
            className={cn(
              "inline-flex h-4 min-w-4 shrink-0 items-center justify-center rounded px-0.5 text-center font-mono text-[10px] font-bold",
              BADGE_TONE[badge.letter],
            )}
          >
            <span aria-hidden="true">{badge.letter}</span>
            <span className="sr-only">{badge.label}</span>
          </span>
        )}
        {isFolder && entry.path && (
          <span className="folder-actions shrink-0 opacity-0 transition-opacity group-hover:opacity-100 group-focus-within:opacity-100 pointer-coarse:opacity-100 has-[[aria-expanded=true]]:opacity-100">
            <FolderMenu
              path={entry.path}
              block={startBlock(entry.path)}
              label={entry.name}
              testId="folder-menu"
              onStartHere={onStartHere}
            />
          </span>
        )}
      </div>
      {isFolder && expanded && state?.status === "error" && (
        <div style={{ paddingLeft: `${(level - 1) * 14}px` }}>
          <ExplorerNotice
            testId="folder-error"
            code={state.problem.code}
            problem={state.problem}
            compact
            onRetry={onRetry}
          />
        </div>
      )}
      {children}
      {isFolder && expanded && state?.listing?.truncated && (
        <div style={{ paddingLeft: `${level * 14}px` }}>
          <TruncatedNote />
        </div>
      )}
    </li>
  );
}
