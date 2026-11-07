"use client";

import { type KeyboardEvent, type ReactNode, useEffect, useRef, useState } from "react";
import type {
  DirectoryListing,
  FileEntry,
  TerminalRequest,
  TerminalSession,
  Worker,
} from "@ro/api-client";
import {
  ChevronRight,
  Copy,
  CornerLeftUp,
  Ellipsis,
  File,
  Folder,
  FolderOpen,
  GitBranch,
  Link2,
  LoaderCircle,
  Menu,
  MenuItem,
  PanelLeftClose,
  Play,
  RefreshCw,
  TriangleAlert,
  X,
  cn,
} from "@ro/ui";

import { folderName } from "@/lib/agent-folders";
import { writeClipboard } from "@/lib/clipboard";
import {
  type FilesProblem,
  type FolderState,
  TRUNCATED_LISTING_TEXT,
  type TreeRow,
  browserBlock,
  entryNote,
  gitBadge,
  gitSummary,
  msUntilIdle,
  pathSegments,
  rowKey,
  startHereBlock,
  treeKey,
  upTarget,
  visibleRows,
} from "@/lib/file-browser";
import type { FileTree } from "@/lib/hooks/use-file-tree";

interface FileExplorerProps {
  worker: Worker;
  tree: FileTree;
  /** The selected tab's folder, or "" for the projects root. */
  folder: string;
  sessions: TerminalSession[];
  requests: TerminalRequest[];
  /** The file the preview shows, marked in the tree. */
  previewing: string | null;
  /** The selected agent's last output, from its status frames: a refresh follows when it goes idle. */
  lastOutputUnixMs: number | undefined;
  variant: "panel" | "drawer";
  /** A file was chosen in the folder listed as `folder` (a key of the cache). */
  onOpenFile: (entry: FileEntry, folder: string) => void;
  onStartHere: (path: string) => void;
  /** Collapses the panel, or closes the drawer. */
  onClose: () => void;
  /** The Context section (D-069), shown above the files. */
  context?: ReactNode;
}

const iconButton =
  "inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-zinc-500 transition-colors hover:bg-zinc-100 hover:text-zinc-800 disabled:opacity-40 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100";

const BADGE_TONE: Record<string, string> = {
  M: "text-amber-600 bg-amber-500/10 dark:text-amber-400 dark:bg-amber-400/10",
  A: "text-emerald-600 bg-emerald-500/10 dark:text-emerald-400 dark:bg-emerald-400/10",
  U: "text-emerald-600 bg-emerald-500/10 dark:text-emerald-400 dark:bg-emerald-400/10",
  R: "text-blue-600 bg-blue-500/10 dark:text-blue-400 dark:bg-blue-400/10",
  "!": "text-rose-600 bg-rose-500/10 dark:text-rose-400 dark:bg-rose-400/10",
};

/**
 * The Explorer (spec §4.6): the selected tab's folder as a tree, up to the
 * projects root, with git badges. Read-only: a file opens in the preview,
 * a folder's menu starts an agent there or copies its path.
 */
export function FileExplorer({
  worker,
  tree,
  folder,
  sessions,
  requests,
  previewing,
  lastOutputUnixMs,
  variant,
  onOpenFile,
  onStartHere,
  onClose,
  context,
}: FileExplorerProps) {
  const top = tree.topFor(folder);
  const state: FolderState | undefined = tree.cache[top];
  const listing = state?.listing;
  const block = browserBlock(worker);
  const blockCode = block?.code ?? null;
  const { refresh } = tree;

  // Listed when shown, when the top changes and when the worker comes back.
  useEffect(() => {
    if (blockCode) return;
    const kick = setTimeout(() => void refresh(top), 0);
    return () => clearTimeout(kick);
  }, [top, blockCode, refresh]);

  // Also when the window regains focus, and when the agent stops working
  // (§4.6): that is when files have usually just changed. No polling.
  useEffect(() => {
    if (blockCode) return;
    const onFocus = () => void refresh(top);
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [top, blockCode, refresh]);
  useEffect(() => {
    if (blockCode) return;
    const wait = msUntilIdle(lastOutputUnixMs, Date.now());
    if (wait === null) return;
    const timer = setTimeout(() => void refresh(top), wait + 100);
    return () => clearTimeout(timer);
  }, [lastOutputUnixMs, top, blockCode, refresh]);

  const startBlock = (path: string) => startHereBlock(path, worker, sessions, requests);
  const loading = state?.status === "loading";
  const git = gitSummary(listing?.git);

  let body: ReactNode;
  if (block) {
    body = <Notice testId="explorer-blocked" code={block.code} problem={block} />;
  } else if (!listing) {
    body =
      state?.status === "error" ? (
        <Notice
          testId="explorer-error"
          code={state.problem.code}
          problem={state.problem}
          onRetry={() => void refresh(top)}
        />
      ) : (
        <p
          data-testid="explorer-loading"
          className="flex items-center gap-2 px-3 py-3 text-xs text-zinc-500"
        >
          <LoaderCircle aria-hidden="true" className="h-3.5 w-3.5 animate-spin" />
          Loading files…
        </p>
      );
  } else {
    body = (
      <>
        {state?.status === "error" && (
          <Notice
            testId="explorer-error"
            code={state.problem.code}
            problem={state.problem}
            compact
            onRetry={() => void refresh(top)}
          />
        )}
        <Tree
          top={top}
          tree={tree}
          previewing={previewing}
          startBlock={startBlock}
          onOpenFile={onOpenFile}
          onStartHere={onStartHere}
        />
        {listing.entries.length === 0 && (
          <p data-testid="explorer-empty" className="px-3 py-2 text-xs text-zinc-400">
            This folder is empty.
          </p>
        )}
        {listing.truncated && <TruncatedNote />}
      </>
    );
  }

  return (
    <section
      data-testid="file-explorer"
      data-variant={variant}
      aria-label="Files"
      className={cn(
        "flex min-h-0 min-w-0 flex-col overflow-hidden bg-white dark:bg-zinc-900",
        variant === "panel"
          ? "rounded-xl border border-zinc-200 shadow-sm dark:border-zinc-800"
          : "h-full",
      )}
    >
      {context}
      <div className="flex shrink-0 items-center gap-1 border-b border-zinc-200/80 px-2 py-1.5 dark:border-zinc-800">
        <h2 className="min-w-0 flex-1 px-1 font-mono text-[11px] font-semibold uppercase tracking-wider text-zinc-500 dark:text-zinc-400">
          Files
        </h2>
        {listing && !block && (
          <FolderMenu
            path={listing.path}
            block={startBlock(listing.path)}
            label="This folder"
            testId="explorer-top-menu"
            onStartHere={onStartHere}
          />
        )}
        <button
          type="button"
          data-testid="explorer-refresh"
          aria-label="Refresh files"
          title="Refresh"
          disabled={block !== null || loading}
          onClick={() => void refresh(top)}
          className={iconButton}
        >
          <RefreshCw aria-hidden="true" className={cn("h-3.5 w-3.5", loading && "animate-spin")} />
        </button>
        <button
          type="button"
          data-testid="explorer-close"
          aria-label={variant === "panel" ? "Hide files" : "Close files"}
          title={variant === "panel" ? "Hide files" : "Close"}
          onClick={onClose}
          className={iconButton}
        >
          {variant === "panel" ? (
            <PanelLeftClose aria-hidden="true" className="h-3.5 w-3.5" />
          ) : (
            <X aria-hidden="true" className="h-4 w-4" />
          )}
        </button>
      </div>

      {listing && !block && (
        <div className="shrink-0 space-y-1 border-b border-zinc-200/80 px-2 py-1.5 dark:border-zinc-800">
          <PathBar
            listing={listing}
            back={top !== folder && folder !== "" ? folderName(folder) || folder : null}
            onGo={(path) => tree.navigate(folder, path)}
            onBack={() => tree.navigate(folder, folder)}
          />
          {git && (
            <p
              data-testid="explorer-git"
              className="flex min-w-0 items-center gap-1.5 px-1 font-mono text-[11px] text-zinc-500 dark:text-zinc-400"
              title={git.unavailable ? "git failed or timed out; no badges" : undefined}
            >
              <GitBranch aria-hidden="true" className="h-3 w-3 shrink-0" />
              {git.unavailable ? (
                <span>git unavailable</span>
              ) : (
                <>
                  <bdi
                    data-testid="explorer-branch"
                    className="truncate font-semibold text-zinc-700 dark:text-zinc-200"
                  >
                    {git.branch}
                  </bdi>
                  {git.sync && (
                    <span data-testid="explorer-sync" className="shrink-0">
                      {git.sync}
                    </span>
                  )}
                </>
              )}
            </p>
          )}
        </div>
      )}

      <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden py-1">{body}</div>
    </section>
  );
}

function TruncatedNote() {
  return (
    <p data-testid="explorer-truncated" className="px-3 py-1.5 text-[11px] italic text-zinc-400">
      {TRUNCATED_LISTING_TEXT}
    </p>
  );
}

/** A state in words; files_stuck and not_supported get no Retry, as retrying now cannot help. */
function Notice({
  testId,
  code,
  problem,
  compact = false,
  onRetry,
}: {
  testId: string;
  code: string;
  problem: FilesProblem;
  compact?: boolean;
  onRetry?: () => void;
}) {
  const retry =
    onRetry && code !== "not_supported" && code !== "worker_offline" && code !== "files_stuck";
  return (
    <div
      data-testid={testId}
      data-code={code}
      role={compact ? "status" : "alert"}
      className={cn(
        "mx-2 my-1 rounded-lg border px-2.5 py-2 text-xs",
        code === "worker_offline" || code === "not_supported"
          ? "border-zinc-200 bg-zinc-50 text-zinc-600 dark:border-zinc-800 dark:bg-zinc-950/40 dark:text-zinc-300"
          : "border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-200",
      )}
    >
      <p className="flex items-start gap-1.5">
        {code !== "worker_offline" && code !== "not_supported" && (
          <TriangleAlert aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />
        )}
        <span data-testid={`${testId}-text`}>{problem.text}</span>
      </p>
      {problem.detail && (
        <p className="mt-1 break-words font-mono text-[11px] opacity-80">
          <bdi data-testid={`${testId}-detail`}>{problem.detail}</bdi>
        </p>
      )}
      {retry && (
        <button
          type="button"
          data-testid={`${testId}-retry`}
          onClick={onRetry}
          className="mt-1.5 text-xs font-semibold underline hover:no-underline"
        >
          Try again
        </button>
      )}
    </div>
  );
}

/** "All projects / projects / shop-api", ↑ one level up, and back to the tab's folder once moved. */
function PathBar({
  listing,
  back,
  onGo,
  onBack,
}: {
  listing: DirectoryListing;
  /** The tab folder's name, when the tree shows another folder. */
  back: string | null;
  onGo: (path: string) => void;
  onBack: () => void;
}) {
  const segments = pathSegments(listing.path, listing.root);
  const up = upTarget(listing);
  const scroller = useRef<HTMLOListElement>(null);
  // The current folder, at the end, stays in view.
  useEffect(() => {
    const el = scroller.current;
    if (el) el.scrollLeft = el.scrollWidth;
  }, [listing.path]);

  return (
    <nav aria-label="Folder path" className="flex min-w-0 items-center gap-1">
      <button
        type="button"
        data-testid="explorer-up"
        aria-label="Up one folder"
        title="Up one folder"
        disabled={up === null}
        onClick={() => up !== null && onGo(up)}
        className={iconButton}
      >
        <CornerLeftUp aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
      <ol
        ref={scroller}
        data-testid="explorer-path"
        className="flex min-w-0 flex-1 items-center overflow-x-auto whitespace-nowrap font-mono text-[11px] scrollbar-subtle"
      >
        {segments.map((s, i) => {
          const last = i === segments.length - 1;
          return (
            <li key={s.path || "root"} className="flex shrink-0 items-center">
              {i > 0 && <span className="px-0.5 text-zinc-300 dark:text-zinc-600">/</span>}
              {last ? (
                <span
                  aria-current="location"
                  data-testid="explorer-path-segment"
                  className="font-semibold text-zinc-800 dark:text-zinc-100"
                  title={s.path}
                >
                  <bdi>{s.label}</bdi>
                </span>
              ) : (
                <button
                  type="button"
                  data-testid="explorer-path-segment"
                  title={s.path}
                  onClick={() => onGo(s.path)}
                  className="rounded px-0.5 text-zinc-500 hover:text-blue-600 hover:underline dark:text-zinc-400 dark:hover:text-blue-400"
                >
                  <bdi>{s.label}</bdi>
                </button>
              )}
            </li>
          );
        })}
      </ol>
      {back !== null && (
        <button
          type="button"
          data-testid="explorer-back"
          title="Back to this tab's folder"
          onClick={onBack}
          className="flex min-w-0 max-w-[45%] shrink-0 items-center gap-0.5 rounded px-1 font-mono text-[11px] text-blue-600 hover:underline dark:text-blue-400"
        >
          <span aria-hidden="true">↩</span>
          <bdi className="truncate">{back}</bdi>
        </button>
      )}
    </nav>
  );
}

function FolderMenu({
  path,
  block,
  label,
  testId,
  onStartHere,
}: {
  path: string;
  block: string | null;
  label: string;
  testId: string;
  onStartHere: (path: string) => void;
}) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(t);
  }, [copied]);
  return (
    <Menu
      label={`${label}: actions`}
      align="end"
      data-testid={`${testId}-content`}
      trigger={(props) => (
        <button
          {...props}
          data-testid={testId}
          aria-label={copied ? "Path copied" : "Folder actions"}
          title={copied ? "Path copied" : "Folder actions"}
          tabIndex={-1}
          className={cn(iconButton, "h-6 w-6")}
        >
          <Ellipsis aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      )}
    >
      <MenuItem
        data-testid="folder-start-here"
        icon={<Play />}
        disabledReason={block}
        onSelect={() => onStartHere(path)}
      >
        Start agent here
      </MenuItem>
      <MenuItem
        data-testid="folder-copy-path"
        icon={<Copy />}
        onSelect={() => {
          writeClipboard(path).then(
            () => setCopied(true),
            () => {},
          );
        }}
      >
        Copy path
      </MenuItem>
    </Menu>
  );
}

/** The tree (WAI-ARIA tree view): one tab stop, the arrow keys move. */
function Tree({
  top,
  tree,
  previewing,
  startBlock,
  onOpenFile,
  onStartHere,
}: {
  top: string;
  tree: FileTree;
  previewing: string | null;
  startBlock: (path: string) => string | null;
  /** A file was chosen in the folder listed as `folder` (a key of the cache). */
  onOpenFile: (entry: FileEntry, folder: string) => void;
  onStartHere: (path: string) => void;
}) {
  const rows = visibleRows(top, tree.cache, tree.expanded);
  const [focused, setFocused] = useState<string | null>(null);
  const items = useRef(new Map<string, HTMLLIElement>());
  // The tab stop: the focused row while it is on screen, else the first.
  const tabStop = rows.some((r) => r.key === focused) ? focused : (rows[0]?.key ?? null);

  const moveTo = (key: string) => {
    setFocused(key);
    items.current.get(key)?.focus();
  };

  const act = (row: TreeRow) => {
    setFocused(row.key);
    if (row.action === "folder") {
      if (row.expanded) tree.collapse(row.key);
      else tree.expand(row.key);
    } else if (row.action === "file") {
      onOpenFile(row.entry, row.parentKey ?? top);
    }
  };

  const onKeyDown = (e: KeyboardEvent<HTMLUListElement>) => {
    // Keys in a row's menu are the menu's.
    const target = e.target as HTMLElement;
    if (target.getAttribute("role") !== "treeitem") return;
    if (e.key === "ContextMenu" || (e.shiftKey && e.key === "F10")) {
      // The folder's menu, from the keyboard.
      const trigger = target.querySelector<HTMLButtonElement>(
        ":scope > .tree-row [data-testid=folder-menu]",
      );
      if (trigger) {
        e.preventDefault();
        trigger.click();
      }
      return;
    }
    const result = treeKey(rows, tabStop, e.key);
    if (!result) return;
    e.preventDefault();
    switch (result.kind) {
      case "focus":
        moveTo(result.key);
        break;
      case "expand":
        tree.expand(result.key);
        break;
      case "collapse":
        tree.collapse(result.key);
        break;
      case "open":
        act(result.row);
        break;
    }
  };

  const byKey = new Map(rows.map((r) => [r.key, r]));
  const renderLevel = (folder: string, level: number): ReactNode => {
    const listing = tree.cache[folder]?.listing;
    if (!listing) return null;
    return listing.entries.map((entry, i) => {
      const key = rowKey(folder, entry, i);
      const row = byKey.get(key);
      if (!row || row.level !== level) return null;
      return (
        <Item
          key={key}
          row={row}
          state={row.action === "folder" ? tree.cache[key] : undefined}
          selected={previewing !== null && previewing === entry.path}
          tabbable={tabStop === key}
          itemRef={(el) => {
            if (el) items.current.set(key, el);
            else items.current.delete(key);
          }}
          startBlock={startBlock}
          onAct={() => act(row)}
          onFocus={() => setFocused(key)}
          onRetry={() => tree.expand(key)}
          onStartHere={onStartHere}
        >
          {row.expanded && tree.cache[key]?.listing && (
            <ul role="group">{renderLevel(key, level + 1)}</ul>
          )}
        </Item>
      );
    });
  };

  return (
    <ul
      role="tree"
      aria-label="Files"
      data-testid="file-tree"
      onKeyDown={onKeyDown}
      className="min-w-0 text-[13px]"
    >
      {renderLevel(top, 1)}
    </ul>
  );
}

function Item({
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
          <Notice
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
