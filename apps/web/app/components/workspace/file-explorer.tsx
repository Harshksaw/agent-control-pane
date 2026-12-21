"use client";

import type { ReactNode } from "react";
import type { FileEntry, TerminalRequest, TerminalSession, Worker } from "@ro/api-client";
import { GitBranch, LoaderCircle, PanelLeftClose, RefreshCw, X, cn } from "@ro/ui";

import { folderName } from "@/lib/agent-folders";
import { type FolderState, browserBlock, gitSummary, startHereBlock } from "@/lib/file-browser";
import { useExplorerRefresh } from "@/lib/hooks/use-explorer-refresh";
import type { FileTree as FileTreeData } from "@/lib/hooks/use-file-tree";
import { ExplorerNotice, TruncatedNote, iconButton } from "./explorer-notice";
import { PathBar } from "./explorer-path-bar";
import { FileTree } from "./file-tree";
import { FolderMenu } from "./folder-menu";

interface FileExplorerProps {
  worker: Worker;
  tree: FileTreeData;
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

  useExplorerRefresh({ top, blocked: blockCode, lastOutputUnixMs, refresh });

  const startBlock = (path: string) => startHereBlock(path, worker, sessions, requests);
  const loading = state?.status === "loading";
  const git = gitSummary(listing?.git);

  let body: ReactNode;
  if (block) {
    body = <ExplorerNotice testId="explorer-blocked" code={block.code} problem={block} />;
  } else if (!listing) {
    body =
      state?.status === "error" ? (
        <ExplorerNotice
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
          <ExplorerNotice
            testId="explorer-error"
            code={state.problem.code}
            problem={state.problem}
            compact
            onRetry={() => void refresh(top)}
          />
        )}
        <FileTree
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
          {git && <GitLine git={git} />}
        </div>
      )}

      <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden py-1">{body}</div>
    </section>
  );
}

/** The listed folder's git branch and sync, or that git could not answer. */
function GitLine({ git }: { git: NonNullable<ReturnType<typeof gitSummary>> }) {
  return (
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
  );
}
