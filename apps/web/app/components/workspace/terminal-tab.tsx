"use client";

import { type ReactNode, useId, useState } from "react";
import type { TerminalRequest, TerminalSession, Worker } from "@ro/api-client";
import { cn } from "@ro/ui";

import { type AgentTab, addAgentBlock, commandsBlock, startAgainBlock } from "@/lib/agent-tabs";
import { commandErrorText } from "@/lib/terminal-commands";
import type { SessionStatus } from "@/lib/terminal-wire";
import { AgentTabMenu } from "./agent-menu";
import { AgentPanel } from "./agent-panel";
import { AgentTabStrip } from "./agent-tab-strip";
import { type AgentChange, ConfirmAgentDialog } from "./confirm-agent-dialog";
import { type StartDialogMode, StartAgentDialog } from "./start-agent-dialog";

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
  onSelect: (key: string) => void;
  onStart: (agentType: string, directory: string) => Promise<void>;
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
  onSelect,
  onStart,
  onRestart,
  onEnd,
  onDismiss,
  onClose,
  onStatus,
}: TerminalTabProps) {
  const panelId = useId();
  const [dialog, setDialog] = useState<StartDialogMode | null>(null);
  const [change, setChange] = useState<AgentChange | null>(null);
  const [actionError, setActionError] = useState<{ key: string; text: string } | null>(null);

  const blocked = commandsBlock(worker)?.text ?? null;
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
        {/* A file tree for the selected agent's folder will sit here, on the left. */}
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
            />
          )}
          <AgentPanel
            worker={worker}
            tab={selected}
            panelId={panelId}
            inFocus={inFocus}
            blocked={blocked}
            startAgainBlocked={startAgainBlocked}
            actionError={actionError && actionError.key === selected?.key ? actionError.text : null}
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
        </div>
        {rail}
      </div>

      <StartAgentDialog
        mode={dialog}
        onClose={() => setDialog(null)}
        worker={worker}
        sessions={sessions}
        requests={requests}
        onSubmit={submitDialog}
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
