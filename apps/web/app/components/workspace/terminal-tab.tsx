"use client";

import { type ReactNode, useCallback, useId, useRef, useState } from "react";
import type { FileEntry, TerminalRequest, TerminalSession, Worker } from "@ro/api-client";
import { cn } from "@ro/ui";

import {
  type AgentTab,
  addAgentBlock,
  commandsBlock,
  startAgainBlock,
  startHomeOffer,
} from "@/lib/agent-tabs";
import { EXPLORER_PANEL_MIN_WIDTH_PX } from "@/lib/file-browser";
import { dirname } from "@/lib/file-links";
import { slotBlock, slotFolder } from "@/lib/context-slot";
import type { ContextSlot } from "@/lib/hooks/use-context-slot";
import { useContextDrop } from "@/lib/hooks/use-context-drop";
import { useFileTabs } from "@/lib/hooks/use-file-tabs";
import { useAgentTabActions } from "@/lib/hooks/use-agent-tab-actions";
import { useKeepFocus } from "@/lib/hooks/use-keep-focus";
import { useMediaQuery } from "@/lib/hooks/use-media-query";
import type { ExplorerView } from "@/lib/workspace-layout";
import type { SessionStatus } from "@/lib/terminal-wire";
import { AgentTabMenu } from "./agent-menu";
import { AgentPanel } from "./agent-panel";
import { AgentTabStrip } from "./agent-tab-strip";
import { ContextSection, ContextStrip } from "./context-section";
import { AgentDialogs } from "./agent-dialogs";
import type { AgentChange } from "./confirm-agent-dialog";
import { type ContextFileTarget, DeleteContextDialog } from "./delete-context-dialog";
import { DropOverlay, PasteNotice } from "./drop-overlay";
import { ExplorerDrawer } from "./explorer-drawer";
import { FileExplorer } from "./file-explorer";
import { SensitiveFileDialog } from "./sensitive-file-dialog";
import type { StartDialogMode } from "./start-agent-dialog";
import { HOME_HINT } from "./start-home-dialog";
import { TerminalSplit } from "./terminal-split";
import type { TerminalInput } from "../terminal/terminal-view";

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
  /** The context slot of each project folder (D-069). */
  context: ContextSlot;
  onSelect: (key: string) => void;
  onStart: (agentType: string, directory: string) => Promise<void>;
  /** Starts the worker's Home tab (D-046) with this agent. */
  onStartHome: (agentType: string) => Promise<void>;
  onRestart: (session: TerminalSession, agentType: string, directory?: string) => Promise<void>;
  onEnd: (session: TerminalSession) => Promise<void>;
  onDismiss: (requestId: string) => void;
  onClose: (tab: AgentTab) => void;
  onStatus: (sessionId: string, status: SessionStatus) => void;
  /** Names a tab (D-078); null goes back to the folder's name. Rejects with a reason to show. */
  onRename: (session: TerminalSession, title: string | null) => Promise<void>;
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
  context,
  onSelect,
  onStart,
  onStartHome,
  onRestart,
  onEnd,
  onDismiss,
  onClose,
  onStatus,
  onRename,
}: TerminalTabProps) {
  const panelId = useId();
  const [dialog, setDialog] = useState<StartDialogMode | null>(null);
  const [homeDialog, setHomeDialog] = useState(false);
  const [change, setChange] = useState<AgentChange | null>(null);
  const actions = useAgentTabActions({ worker, onRestart, onRename });
  const fileTabs = useFileTabs();
  const { current, openPath } = fileTabs;
  const wide = useMediaQuery(`(min-width: ${EXPLORER_PANEL_MIN_WIDTH_PX}px)`) === true;
  const { reload } = explorer.tree;
  const onGone = useCallback((path: string) => reload(dirname(path)), [reload]);

  const folder = selected ? selected.session?.workspace_dir || selected.directory || "" : "";
  // The context slot (D-069): the selected tab's project, never the Home tab's root.
  const contextFolder = slotFolder(selected);
  const terminalInput = useRef<TerminalInput | null>(null);
  const live =
    worker.status === "online" && selected?.state === "live" && selected.session !== null;
  // Insert reaches the terminal on screen; from the drawer, it closes first.
  const onInsert = live
    ? (text: string) => {
        if (explorer.mode === "drawer") explorer.onClose();
        // The drawer gives the focus back as it closes; the paste takes it after.
        setTimeout(() => terminalInput.current?.paste(text), 0);
      }
    : null;
  const [deleting, setDeleting] = useState<ContextFileTarget | null>(null);
  const askSensitive = context.uploads.find((u) => u.state === "confirm") ?? null;
  const keepFocus = useKeepFocus(terminalInput);
  const dropBlock = contextFolder === null ? null : slotBlock(worker);
  const drop = useContextDrop({ folder: contextFolder, block: dropBlock, context });
  const { dropHandlers } = drop;
  const overlay = drop.dragging && contextFolder !== null && (
    <DropOverlay folder={contextFolder} block={dropBlock} />
  );
  const openFile = (entry: FileEntry) => {
    if (!entry.path) return;
    openPath(entry.path, null, entry);
    if (explorer.mode === "drawer") explorer.onClose();
  };
  const currentPath = current?.path ?? null;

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
      context={
        <ContextSection
          worker={worker}
          folder={contextFolder}
          slot={context}
          onInsert={onInsert}
          onDelete={(name) => {
            if (contextFolder !== null) setDeleting({ folder: contextFolder, name });
          }}
        />
      }
    />
  );

  const blocked = commandsBlock(worker)?.text ?? null;
  const homeOffer = startHomeOffer(worker, tabs, sessions, requests);
  const session = selected?.session ?? null;
  const startAgainBlocked =
    selected && session && selected.state === "exited"
      ? startAgainBlock(session, worker, sessions, requests)
      : null;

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
        onStartAgain={() => actions.startAgain(session, selected.key)}
        onChoose={() => setDialog({ kind: "slot", session })}
        onClose={() => onClose(selected)}
        onRename={() => actions.setRenamingKey(selected.key)}
      />
    ) : null;

  return (
    <>
      <div
        className={cn("relative flex min-h-0 flex-1 gap-4", !inFocus && "min-h-[360px]")}
        {...dropHandlers}
        onPasteCapture={drop.onTerminalPaste}
      >
        {drop.pasteNotice && (
          <PasteNotice text={drop.pasteNotice} onDismiss={drop.dismissPasteNotice} />
        )}
        {overlay}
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
                actions.clearError();
                onSelect(key);
              }}
              onAdd={() => setDialog({ kind: "new" })}
              onClose={onClose}
              menu={menu}
              renamingKey={actions.renamingKey}
              onRenameStart={(tab) => {
                actions.clearError();
                actions.setRenamingKey(tab.key);
              }}
              onRename={actions.rename}
              onRenameCancel={() => actions.setRenamingKey(null)}
              startHome={
                homeOffer && {
                  block: homeOffer.block,
                  hint: HOME_HINT,
                  onStart: () => setHomeDialog(true),
                }
              }
            />
          )}
          <TerminalSplit
            workerId={worker.id}
            root={folder || "/"}
            fileTabs={fileTabs}
            wide={wide}
            inFocus={inFocus}
            onGone={onGone}
          >
            <AgentPanel
              worker={worker}
              tab={selected}
              panelId={panelId}
              inFocus={inFocus}
              blocked={blocked}
              startAgainBlocked={startAgainBlocked}
              actionError={actions.errorFor(selected?.key)}
              onStatus={onStatus}
              onAdd={() => setDialog({ kind: "new" })}
              onStartAgain={() => selected && session && actions.startAgain(session, selected.key)}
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
              onDismissError={actions.clearError}
              terminalInput={terminalInput}
            />
            {(explorer.mode === null || inFocus) && (
              <ContextStrip folder={contextFolder} slot={context} onInsert={onInsert} />
            )}
          </TerminalSplit>
        </div>
        {rail}
      </div>

      <ExplorerDrawer
        open={explorer.mode === "drawer" && !inFocus}
        onClose={explorer.onClose}
        dropHandlers={dropHandlers}
        overlay={overlay}
      >
        {explorerPanel("drawer")}
      </ExplorerDrawer>

      <AgentDialogs
        worker={worker}
        sessions={sessions}
        requests={requests}
        start={dialog}
        onStartChange={setDialog}
        homeOpen={homeDialog}
        onHomeClose={() => setHomeDialog(false)}
        change={change}
        onChangeChange={setChange}
        onStart={onStart}
        onStartHome={onStartHome}
        onRestart={onRestart}
        onEnd={onEnd}
      />
      <SensitiveFileDialog ask={askSensitive} onAnswer={context.confirm} keepFocus={keepFocus} />
      <DeleteContextDialog
        target={deleting}
        onClose={() => setDeleting(null)}
        onDelete={context.remove}
        keepFocus={keepFocus}
      />
    </>
  );
}
