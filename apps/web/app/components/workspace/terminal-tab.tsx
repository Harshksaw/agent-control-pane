"use client";

import { type ReactNode, useCallback, useEffect, useId, useReducer, useRef, useState } from "react";
import type { FileEntry, TerminalRequest, TerminalSession, Worker } from "@ro/api-client";
import { Dialog, DialogTitle, DrawerContent, cn } from "@ro/ui";

import {
  type AgentTab,
  addAgentBlock,
  commandsBlock,
  startAgainBlock,
  startHomeOffer,
} from "@/lib/agent-tabs";
import { EXPLORER_PANEL_MIN_WIDTH_PX } from "@/lib/file-browser";
import { basename, dirname, fileHash, readFileHash } from "@/lib/file-links";
import {
  FILE_PANE_MAX,
  FILE_PANE_MIN,
  activeTab,
  fileTabsReducer,
  noFileTabs,
  readPaneShare,
  writePaneShare,
} from "@/lib/file-tabs";
import type { FileTree } from "@/lib/hooks/use-file-tree";
import { useMediaQuery } from "@/lib/hooks/use-media-query";
import { commandErrorText } from "@/lib/terminal-commands";
import type { SessionStatus } from "@/lib/terminal-wire";
import { AgentTabMenu } from "./agent-menu";
import { AgentPanel } from "./agent-panel";
import { AgentTabStrip } from "./agent-tab-strip";
import { type AgentChange, ConfirmAgentDialog } from "./confirm-agent-dialog";
import { FileExplorer } from "./file-explorer";
import { FilePane, PaneResizer } from "./file-pane";
import { FilePreview } from "./file-preview";
import { type StartDialogMode, StartAgentDialog } from "./start-agent-dialog";
import { HOME_HINT, StartHomeDialog } from "./start-home-dialog";

/** Where the Explorer shows: a panel at 1024 px and up, a drawer below, or not at all. */
export interface ExplorerView {
  mode: "panel" | "drawer" | null;
  tree: FileTree;
  /** The selected agent's last output: the Explorer refreshes when it goes idle. */
  lastOutputUnixMs: number | undefined;
  /** Collapses the panel or closes the drawer. */
  onClose: () => void;
}

interface TerminalTabProps {
  worker: Worker;
  sessions: TerminalSession[];
  tabs: AgentTab[];
  selected: AgentTab | null;
  /** Requests in view: pending or refused, the page's own included. */
  requests: TerminalRequest[];
  /** The last status frame seen for each session, by id. */
  frames: Record<string, SessionStatus>;
  inFocus: boolean;
  /** The right rail, when it is open. */
  rail: ReactNode;
  explorer: ExplorerView;
  onSelect: (key: string) => void;
  onStart: (agentType: string, directory: string) => Promise<void>;
  /** Starts the worker's Home tab (D-046) with this agent. */
  onStartHome: (agentType: string) => Promise<void>;
  onRestart: (session: TerminalSession, agentType: string, directory?: string) => Promise<void>;
  onEnd: (session: TerminalSession) => Promise<void>;
  onDismiss: (requestId: string) => void;
  onClose: (tab: AgentTab) => void;
  onStatus: (sessionId: string, status: SessionStatus) => void;
}

/**
 * The Terminal tab (spec §4.9): a tab per agent over the terminal, "+ Agent",
 * each tab's menu and the dialogs they open. It holds only what is on
 * screen; the page sends the commands.
 */
export function TerminalTab({
  worker,
  sessions,
  tabs,
  selected,
  requests,
  frames,
  inFocus,
  rail,
  explorer,
  onSelect,
  onStart,
  onStartHome,
  onRestart,
  onEnd,
  onDismiss,
  onClose,
  onStatus,
}: TerminalTabProps) {
  const panelId = useId();
  const [dialog, setDialog] = useState<StartDialogMode | null>(null);
  const [homeDialog, setHomeDialog] = useState(false);
  const [change, setChange] = useState<AgentChange | null>(null);
  const [actionError, setActionError] = useState<{ key: string; text: string } | null>(null);
  // The files open beside the terminal, as tabs. Below 1024 px the active one
  // covers the terminal instead; the terminal stays mounted either way.
  const [files, dispatchFiles] = useReducer(fileTabsReducer, noFileTabs);
  const current = activeTab(files);
  const wide = useMediaQuery(`(min-width: ${EXPLORER_PANEL_MIN_WIDTH_PX}px)`) === true;
  const [share, setShare] = useState(() =>
    readPaneShare(typeof window === "undefined" ? null : window.localStorage),
  );
  const split = useRef<HTMLDivElement>(null);
  const { reload } = explorer.tree;
  const onGone = useCallback((path: string) => reload(dirname(path)), [reload]);

  const folder = selected ? selected.session?.workspace_dir || selected.directory || "" : "";
  const openPath = useCallback((path: string, anchor: string | null = null, listed?: FileEntry) => {
    dispatchFiles({
      type: "open",
      path,
      name: basename(path),
      anchor,
      size: listed?.size ?? null,
      modified_at: listed?.modified_at ?? null,
    });
  }, []);
  const openFile = (entry: FileEntry) => {
    if (!entry.path) return;
    openPath(entry.path, null, entry);
    if (explorer.mode === "drawer") explorer.onClose();
  };
  // A link in a Markdown file: the file it was in stays as a tab, to go back to.
  const followLink = (path: string, anchor: string | null) => {
    if (current) dispatchFiles({ type: "pin", path: current.path });
    openPath(path, anchor);
  };

  // The open file is in the page address (#file=/path), so the page can be
  // shared or reloaded. The fragment is never sent to the server.
  useEffect(() => {
    const fromHash = () => {
      const path = readFileHash(window.location.hash);
      if (path) openPath(path);
    };
    fromHash();
    window.addEventListener("hashchange", fromHash);
    return () => window.removeEventListener("hashchange", fromHash);
  }, [openPath]);
  const currentPath = current?.path ?? null;
  const hadFile = useRef(false);
  useEffect(() => {
    // Until a file has been open, a #file= in the address is still waiting to be read.
    if (currentPath === null && !hadFile.current) return;
    hadFile.current = true;
    if (readFileHash(window.location.hash) === currentPath) return;
    const { pathname, search } = window.location;
    window.history.replaceState(
      window.history.state,
      "",
      `${pathname}${search}${fileHash(currentPath)}`,
    );
  }, [currentPath]);

  const startHere = (path: string) => {
    if (explorer.mode === "drawer") explorer.onClose();
    setDialog({ kind: "new", directory: path });
  };
  const explorerPanel = (variant: "panel" | "drawer") => (
    <FileExplorer
      worker={worker}
      tree={explorer.tree}
      folder={folder}
      sessions={sessions}
      requests={requests}
      previewing={currentPath}
      lastOutputUnixMs={explorer.lastOutputUnixMs}
      variant={variant}
      onOpenFile={openFile}
      onStartHere={startHere}
      onClose={explorer.onClose}
    />
  );

  const blocked = commandsBlock(worker)?.text ?? null;
  const homeOffer = startHomeOffer(worker, tabs, sessions, requests);
  const session = selected?.session ?? null;
  const startAgainBlocked =
    selected && session && selected.state === "exited"
      ? startAgainBlock(session, worker, sessions, requests)
      : null;

  const startAgain = (s: TerminalSession, key: string) => {
    setActionError(null);
    onRestart(s, s.agent_type).catch((err: unknown) =>
      setActionError({ key, text: commandErrorText(err, worker.max_terminal_sessions) }),
    );
  };

  const submitDialog = async (agentType: string, directory: string) => {
    if (dialog?.kind === "folder") {
      // Moving a running agent ends its conversation: ask first.
      setChange({ kind: "folder", session: dialog.session, to: directory });
      setDialog(null);
      return;
    }
    if (dialog?.kind === "slot") {
      await onRestart(dialog.session, agentType, directory);
      return;
    }
    await onStart(agentType, directory);
  };

  const confirm = async (c: AgentChange) => {
    switch (c.kind) {
      case "agent":
        return onRestart(c.session, c.to);
      case "folder":
        return onRestart(c.session, c.session.agent_type, c.to);
      case "restart":
        return onRestart(c.session, c.session.agent_type);
      case "end":
        return onEnd(c.session);
    }
  };

  const menu =
    selected && session ? (
      <AgentTabMenu
        tab={selected}
        worker={worker}
        blocked={blocked}
        startAgainBlocked={startAgainBlocked}
        onChangeAgent={(to) => setChange({ kind: "agent", session, to })}
        onChangeFolder={() => setDialog({ kind: "folder", session })}
        onRestart={() => setChange({ kind: "restart", session })}
        onEnd={() => setChange({ kind: "end", session })}
        onStartAgain={() => startAgain(session, selected.key)}
        onChoose={() => setDialog({ kind: "slot", session })}
        onClose={() => onClose(selected)}
      />
    ) : null;

  return (
    <>
      <div className={cn("flex min-h-0 flex-1 gap-4", !inFocus && "min-h-[360px]")}>
        {/* The Explorer (spec §4.6): the selected agent's folder, on the left. */}
        {explorer.mode === "panel" && !inFocus && (
          <div
            data-testid="explorer-panel"
            className="hidden w-[clamp(220px,18vw,320px)] shrink-0 flex-col lg:flex"
          >
            {explorerPanel("panel")}
          </div>
        )}
        <div className={cn("flex min-h-0 min-w-0 flex-1 flex-col", !inFocus && "gap-2")}>
          {!inFocus && (
            <AgentTabStrip
              worker={worker}
              tabs={tabs}
              selectedKey={selected?.key ?? null}
              frames={frames}
              addBlock={addAgentBlock(worker, sessions, requests)}
              panelId={panelId}
              onSelect={(key) => {
                setActionError(null);
                onSelect(key);
              }}
              onAdd={() => setDialog({ kind: "new" })}
              onClose={onClose}
              menu={menu}
              startHome={
                homeOffer && {
                  block: homeOffer.block,
                  hint: HOME_HINT,
                  onStart: () => setHomeDialog(true),
                }
              }
            />
          )}
          <div ref={split} className="flex min-h-0 min-w-0 flex-1 gap-4">
            <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">
              <AgentPanel
                worker={worker}
                tab={selected}
                panelId={panelId}
                inFocus={inFocus}
                blocked={blocked}
                startAgainBlocked={startAgainBlocked}
                actionError={
                  actionError && actionError.key === selected?.key ? actionError.text : null
                }
                onStatus={onStatus}
                onAdd={() => setDialog({ kind: "new" })}
                onStartAgain={() => selected && session && startAgain(session, selected.key)}
                onChoose={() => session && setDialog({ kind: "slot", session })}
                onRetry={() => {
                  if (!selected) return;
                  onClose(selected);
                  setDialog({
                    kind: "new",
                    agentType: selected.agentType,
                    directory: selected.directory,
                  });
                }}
                onDismiss={onDismiss}
                onClose={() => selected && onClose(selected)}
                onDismissError={() => setActionError(null)}
              />
              {current && !inFocus && !wide && (
                <FilePreview
                  key={current.path}
                  workerId={worker.id}
                  entry={current}
                  root={folder || "/"}
                  anchor={current.anchor}
                  onOpenFile={followLink}
                  onClose={() => dispatchFiles({ type: "closeAll" })}
                  onGone={onGone}
                />
              )}
            </div>
            {current && !inFocus && wide && (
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
                    workerId={worker.id}
                    state={files}
                    root={folder || "/"}
                    onActivate={(path) => dispatchFiles({ type: "activate", path })}
                    onPin={(path) => dispatchFiles({ type: "pin", path })}
                    onClose={(path) => dispatchFiles({ type: "close", path })}
                    onCloseAll={() => dispatchFiles({ type: "closeAll" })}
                    onOpenFile={followLink}
                    onGone={onGone}
                  />
                </div>
              </>
            )}
          </div>
        </div>
        {rail}
      </div>

      <Dialog
        open={explorer.mode === "drawer" && !inFocus}
        onOpenChange={(open) => !open && explorer.onClose()}
      >
        <DrawerContent
          data-testid="explorer-drawer"
          aria-describedby={undefined}
          // Esc in a folder's menu closes the menu, not the drawer.
          onEscapeKeyDown={(e) => {
            if ((e.target as Element | null)?.closest?.("[role=menu]")) e.preventDefault();
          }}
        >
          <DialogTitle className="sr-only">Files</DialogTitle>
          {explorerPanel("drawer")}
        </DrawerContent>
      </Dialog>

      <StartAgentDialog
        mode={dialog}
        onClose={() => setDialog(null)}
        worker={worker}
        sessions={sessions}
        requests={requests}
        onSubmit={submitDialog}
      />
      <StartHomeDialog
        open={homeDialog}
        onClose={() => setHomeDialog(false)}
        worker={worker}
        onSubmit={onStartHome}
      />
      <ConfirmAgentDialog
        change={change}
        max={worker.max_terminal_sessions}
        onClose={() => setChange(null)}
        onConfirm={confirm}
      />
    </>
  );
}
