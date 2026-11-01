"use client";

import { type ReactNode, useCallback, useId, useState } from "react";
import type { FileEntry, TerminalRequest, TerminalSession, Worker } from "@ro/api-client";
import { Dialog, DialogTitle, DrawerContent, cn } from "@ro/ui";

import {
  type AgentTab,
  addAgentBlock,
  commandsBlock,
  startAgainBlock,
  startHomeOffer,
} from "@/lib/agent-tabs";
import type { FileTree } from "@/lib/hooks/use-file-tree";
import { commandErrorText } from "@/lib/terminal-commands";
import type { SessionStatus } from "@/lib/terminal-wire";
import { AgentTabMenu } from "./agent-menu";
import { AgentPanel } from "./agent-panel";
import { AgentTabStrip } from "./agent-tab-strip";
import { type AgentChange, ConfirmAgentDialog } from "./confirm-agent-dialog";
import { FileExplorer } from "./file-explorer";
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
  // The file previewed over the terminal; the terminal stays mounted under it.
  const [preview, setPreview] = useState<{
    entry: FileEntry & { path: string };
    folder: string;
  } | null>(null);
  const { reload } = explorer.tree;
  const previewFolder = preview?.folder ?? null;
  const closePreview = useCallback(() => setPreview(null), []);
  // A file found gone: its folder is listed again, so the tree drops it.
  const onGone = useCallback(() => {
    if (previewFolder !== null) reload(previewFolder);
  }, [reload, previewFolder]);

  const folder = selected ? selected.session?.workspace_dir || selected.directory || "" : "";
  const openFile = (entry: FileEntry, inFolder: string) => {
    if (!entry.path) return;
    setPreview({ entry: { ...entry, path: entry.path }, folder: inFolder });
    if (explorer.mode === "drawer") explorer.onClose();
  };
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
      previewing={preview?.entry.path ?? null}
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
            {preview && !inFocus && (
              <FilePreview
                key={preview.entry.path}
                workerId={worker.id}
                entry={preview.entry}
                onClose={closePreview}
                onGone={onGone}
              />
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
