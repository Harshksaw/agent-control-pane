"use client";

import {
  type ClipboardEvent,
  type DragEvent,
  type KeyboardEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useReducer,
  useRef,
  useState,
} from "react";
import type { FileEntry, TerminalRequest, TerminalSession, Worker } from "@ro/api-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DrawerContent,
  Paperclip,
  cn,
} from "@ro/ui";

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
import { folderName } from "@/lib/agent-folders";
import { SENSITIVE_TEXT, slotBlock, slotFolder } from "@/lib/context-slot";
import type { ContextSlot } from "@/lib/hooks/use-context-slot";
import type { FileTree } from "@/lib/hooks/use-file-tree";
import { useMediaQuery } from "@/lib/hooks/use-media-query";
import { commandErrorText } from "@/lib/terminal-commands";
import type { SessionStatus } from "@/lib/terminal-wire";
import { AgentTabMenu } from "./agent-menu";
import { AgentPanel } from "./agent-panel";
import { AgentTabStrip } from "./agent-tab-strip";
import { ContextSection, ContextStrip } from "./context-section";
import { type AgentChange, ConfirmAgentDialog } from "./confirm-agent-dialog";
import { FileExplorer } from "./file-explorer";
import { FilePane, PaneResizer } from "./file-pane";
import { FilePreview } from "./file-preview";
import { type StartDialogMode, StartAgentDialog } from "./start-agent-dialog";
import { HOME_HINT, StartHomeDialog } from "./start-home-dialog";
import type { TerminalInput } from "../terminal/terminal-view";

/** How long a question's buttons ignore clicks after it shows a new file. */
const SETTLE_MS = 400;

/** Give unnamed clipboard screenshots distinct, recognizable names. */
function namePastedFiles(files: File[]): File[] {
  const now = Date.now();
  return files.map((file, index) =>
    file.type === "image/png" && (!file.name || file.name === "image.png")
      ? new File([file], `pasted-${now}${index ? `-${index + 1}` : ""}.png`, {
          type: file.type,
          lastModified: file.lastModified,
        })
      : file,
  );
}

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
  const [actionError, setActionError] = useState<{ key: string; text: string } | null>(null);
  // The tab whose name is being edited in place (D-078).
  const [renamingKey, setRenamingKey] = useState<string | null>(null);
  const rename = (tab: AgentTab, title: string | null) => {
    setRenamingKey(null);
    if (!tab.session) return;
    onRename(tab.session, title).catch((err: unknown) =>
      setActionError({
        key: tab.key,
        text: err instanceof Error ? err.message : "The tab could not be renamed.",
      }),
    );
  };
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
  const [deleting, setDeleting] = useState<{ folder: string; name: string } | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [removing, setRemoving] = useState(false);
  const askSensitive = context.uploads.find((u) => u.state === "confirm") ?? null;
  // The dialog shows one file after another in place: a double click, or a
  // held key, must not answer for a file the owner has not seen yet.
  // Its buttons look disabled and ignore clicks for SETTLE_MS after each file
  // shows; aria-disabled, not disabled, so the focus stays on them.
  const askedId = askSensitive?.id ?? null;
  const [settledId, setSettledId] = useState<number | null>(null);
  // A key pressed before it settles starts the settle again (below).
  const [settleRound, setSettleRound] = useState(0);
  useEffect(() => {
    if (askedId === null) return;
    const t = setTimeout(() => setSettledId(askedId), SETTLE_MS);
    return () => clearTimeout(t);
  }, [askedId, settleRound]);
  const settled = askedId !== null && settledId === askedId;
  // Each new file is asked with the focus on Don't add, the safe answer, so a
  // key pressed for the last file cannot add this one.
  const declineRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (askedId === null) return;
    const t = setTimeout(() => declineRef.current?.focus(), 0);
    return () => clearTimeout(t);
  }, [askedId]);
  // The worker can ask while the owner types in the terminal. Keys that
  // arrive before the dialog settles were meant for the prompt: each starts
  // the settle again, so it counts from the last key, and Tab cannot carry
  // the focus to Add anyway, where a later Space would answer yes. Heard on
  // the document, for as long as the dialog is open: a click outside, or on
  // the dialog's text, takes the focus off its answers, and the next key,
  // settled or not, is held, puts the focus back on Don't add and starts
  // the settle again.
  const confirmRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (askedId === null) return;
    const onKey = (e: globalThis.KeyboardEvent) => {
      const a = document.activeElement;
      const onAnswer = a !== null && (a === declineRef.current || a === confirmRef.current);
      if (onAnswer && settled) return;
      setSettleRound((r) => r + 1);
      if (!onAnswer || e.key === "Tab") {
        e.preventDefault();
        e.stopPropagation();
      }
      if (!onAnswer) {
        setSettledId(null);
        declineRef.current?.focus();
      }
    };
    document.addEventListener("keydown", onKey, true);
    return () => document.removeEventListener("keydown", onKey, true);
  }, [askedId, settled]);
  const answerSensitive = (yes: boolean) => {
    if (!askSensitive || !settled) return;
    context.confirm(askSensitive.id, yes);
  };
  // These dialogs open with no trigger, so on closing the focus would land on
  // the page, which Insert takes for free: a file dropped from the terminal
  // mid-prompt would then insert on the owner's next key. They give the
  // focus back to whatever held it when they opened, the terminal included.
  const returnFocus = useRef<Element | null>(null);
  const keepFocus = {
    onOpenAutoFocus: () => {
      returnFocus.current ??= document.activeElement;
    },
    onCloseAutoFocus: (e: Event) => {
      const el = returnFocus.current;
      returnFocus.current = null;
      if (el instanceof HTMLElement && el.isConnected && el !== document.body) {
        e.preventDefault();
        // Back to the terminal, a key held to close the dialog (Enter,
        // Escape) must not repeat into the agent.
        if (el.closest(".xterm") && terminalInput.current) terminalInput.current.focus();
        else el.focus();
      }
    },
  };
  const noRepeat = (e: KeyboardEvent) => {
    if (e.repeat) e.preventDefault();
  };
  const dropBlock = contextFolder === null ? null : slotBlock(worker);
  // Drag and drop onto the terminal or the Explorer (spec §4.6). A counter,
  // since entering a child leaves its parent.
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
  const hasFiles = (e: DragEvent) => Array.from(e.dataTransfer.types).includes("Files");
  const dropHandlers =
    contextFolder === null
      ? {}
      : {
          onDragEnter: (e: DragEvent) => {
            if (!hasFiles(e)) return;
            e.preventDefault();
            dragDepth.current += 1;
            setDragging(true);
          },
          onDragOver: (e: DragEvent) => {
            if (!hasFiles(e)) return;
            // Without this the browser opens the file in place of the page.
            e.preventDefault();
            e.dataTransfer.dropEffect = dropBlock ? "none" : "copy";
          },
          onDragLeave: (e: DragEvent) => {
            if (!hasFiles(e)) return;
            dragDepth.current = Math.max(0, dragDepth.current - 1);
            if (dragDepth.current === 0) setDragging(false);
          },
          onDrop: (e: DragEvent) => {
            if (!hasFiles(e)) return;
            e.preventDefault();
            dragDepth.current = 0;
            setDragging(false);
            if (dropBlock) return;
            context.add(contextFolder, Array.from(e.dataTransfer.files));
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
    if (contextFolder === null || dropBlock) {
      setPasteNotice(dropBlock?.text ?? "Home does not have a context folder.");
      return;
    }
    if (pastePreparing.current) {
      setPasteNotice("A pasted file is being prepared. Paste again in a moment.");
      return;
    }
    const hasPending = (uploads: typeof context.uploads) =>
      uploads.some((u) => u.state === "queued" || u.state === "uploading" || u.state === "confirm");
    if (hasPending(context.uploads)) {
      setPasteNotice("Wait for the current upload to finish, then paste again.");
      return;
    }
    setPasteNotice(null);
    pastePreparing.current = true;
    const folder = contextFolder;
    const named = namePastedFiles(files);
    void context
      .refresh(folder)
      .then((known) => {
        if (known === null) {
          setPasteNotice("Could not check the context folder. Try pasting again.");
          pastePreparing.current = false;
        } else if (hasPending(activeUploads.current)) {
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
      context={
        <ContextSection
          worker={worker}
          folder={contextFolder}
          slot={context}
          onInsert={onInsert}
          onDelete={(name) => {
            if (contextFolder === null) return;
            setDeleteError(null);
            setDeleting({ folder: contextFolder, name });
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
        onRename={() => setRenamingKey(selected.key)}
      />
    ) : null;

  return (
    <>
      <div
        className={cn("relative flex min-h-0 flex-1 gap-4", !inFocus && "min-h-[360px]")}
        {...dropHandlers}
        onPasteCapture={onTerminalPaste}
      >
        {pasteNotice && (
          <div
            data-testid="context-paste-unavailable"
            role="alert"
            className="absolute right-3 top-3 z-30 rounded-lg bg-amber-100 px-3 py-2 text-xs text-amber-900"
          >
            {pasteNotice}{" "}
            <button type="button" aria-label="Dismiss" onClick={() => setPasteNotice(null)}>
              ×
            </button>
          </div>
        )}
        {dragging && contextFolder !== null && (
          <DropOverlay folder={contextFolder} block={dropBlock} />
        )}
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
              renamingKey={renamingKey}
              onRenameStart={(tab) => {
                setActionError(null);
                setRenamingKey(tab.key);
              }}
              onRename={rename}
              onRenameCancel={() => setRenamingKey(null)}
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
                terminalInput={terminalInput}
              />
              {(explorer.mode === null || inFocus) && (
                <ContextStrip folder={contextFolder} slot={context} onInsert={onInsert} />
              )}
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
          {/* The drawer takes drops as the panel does (spec §4.6). */}
          <div className="relative h-full" {...dropHandlers}>
            {dragging && contextFolder !== null && (
              <DropOverlay folder={contextFolder} block={dropBlock} />
            )}
            {explorerPanel("drawer")}
          </div>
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
      <Dialog
        open={askSensitive !== null}
        onOpenChange={(open) => !open && askSensitive && context.confirm(askSensitive.id, false)}
      >
        <DialogContent
          data-testid="context-sensitive-dialog"
          hideCloseButton
          {...keepFocus}
          // Escape and a click outside wait out the settle too.
          onEscapeKeyDown={(e) => {
            if (!settled) e.preventDefault();
          }}
          onPointerDownOutside={(e) => {
            if (!settled) e.preventDefault();
          }}
        >
          {/* A new file shown in place is said, not only seen. */}
          <p data-testid="context-sensitive-live" aria-live="assertive" className="sr-only">
            {askSensitive ? `Add ${askSensitive.file.name}?` : ""}
          </p>
          <DialogHeader>
            <DialogTitle>
              Add <bdi>{askSensitive?.file.name}</bdi>?
            </DialogTitle>
            <DialogDescription>{SENSITIVE_TEXT}</DialogDescription>
          </DialogHeader>
          <DialogFooter className="mt-4 gap-2">
            <Button
              ref={declineRef}
              type="button"
              variant="outline"
              data-testid="context-sensitive-cancel"
              onKeyDown={noRepeat}
              aria-disabled={!settled}
              className={settled ? undefined : "opacity-50"}
              onClick={() => answerSensitive(false)}
            >
              Don&apos;t add
            </Button>
            <Button
              ref={confirmRef}
              type="button"
              data-testid="context-sensitive-confirm"
              onKeyDown={noRepeat}
              aria-disabled={!settled}
              className={settled ? undefined : "opacity-50"}
              onClick={() => answerSensitive(true)}
            >
              Add anyway
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && !removing && setDeleting(null)}
      >
        <DialogContent data-testid="context-delete-dialog" {...keepFocus}>
          <DialogHeader>
            <DialogTitle>
              Delete <bdi>{deleting?.name}</bdi>?
            </DialogTitle>
            <DialogDescription>
              It is removed from this folder&apos;s context on the machine, and agents here can no
              longer read it. This cannot be undone.
            </DialogDescription>
          </DialogHeader>
          {deleteError && (
            <p
              data-testid="context-delete-error"
              role="alert"
              className="text-sm text-rose-600 dark:text-rose-400"
            >
              {deleteError}
            </p>
          )}
          <DialogFooter className="mt-4 gap-2">
            <Button
              type="button"
              variant="outline"
              disabled={removing}
              onClick={() => setDeleting(null)}
            >
              Cancel
            </Button>
            <Button
              type="button"
              variant="destructive"
              data-testid="context-delete-confirm"
              disabled={removing}
              onClick={() => {
                if (!deleting) return;
                setRemoving(true);
                setDeleteError(null);
                context
                  .remove(deleting.folder, deleting.name)
                  .then(() => setDeleting(null))
                  .catch((err: unknown) =>
                    setDeleteError(err instanceof Error ? err.message : String(err)),
                  )
                  .finally(() => setRemoving(false));
              }}
            >
              {removing ? "Deleting…" : "Delete"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmAgentDialog
        change={change}
        max={worker.max_terminal_sessions}
        onClose={() => setChange(null)}
        onConfirm={confirm}
      />
    </>
  );
}

/** Over a drop target while a file is dragged: where it goes, or why it cannot. */
function DropOverlay({ folder, block }: { folder: string; block: { text: string } | null }) {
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
