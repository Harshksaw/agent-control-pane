"use client";

import type { TerminalRequest, TerminalSession, Worker } from "@ro/api-client";

import { type AgentChange, ConfirmAgentDialog } from "./confirm-agent-dialog";
import { type StartDialogMode, StartAgentDialog } from "./start-agent-dialog";
import { StartHomeDialog } from "./start-home-dialog";

/**
 * The Terminal tab's agent dialogs (spec §4.9): start an agent or the Home
 * tab, and confirm a change that ends a running agent's conversation. The
 * tab holds which is open; this turns the answers into commands.
 */
export function AgentDialogs({
  worker,
  sessions,
  requests,
  start,
  onStartChange,
  homeOpen,
  onHomeClose,
  change,
  onChangeChange,
  onStart,
  onStartHome,
  onRestart,
  onEnd,
}: {
  worker: Worker;
  sessions: TerminalSession[];
  requests: TerminalRequest[];
  start: StartDialogMode | null;
  onStartChange: (mode: StartDialogMode | null) => void;
  homeOpen: boolean;
  onHomeClose: () => void;
  change: AgentChange | null;
  onChangeChange: (change: AgentChange | null) => void;
  onStart: (agentType: string, directory: string) => Promise<void>;
  onStartHome: (agentType: string) => Promise<void>;
  onRestart: (session: TerminalSession, agentType: string, directory?: string) => Promise<void>;
  onEnd: (session: TerminalSession) => Promise<void>;
}) {
  const submit = async (agentType: string, directory: string) => {
    if (start?.kind === "folder") {
      // Moving a running agent ends its conversation: ask first.
      onChangeChange({ kind: "folder", session: start.session, to: directory });
      onStartChange(null);
      return;
    }
    if (start?.kind === "slot") {
      await onRestart(start.session, agentType, directory);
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

  return (
    <>
      <StartAgentDialog
        mode={start}
        onClose={() => onStartChange(null)}
        worker={worker}
        sessions={sessions}
        requests={requests}
        onSubmit={submit}
      />
      <StartHomeDialog
        open={homeOpen}
        onClose={onHomeClose}
        worker={worker}
        onSubmit={onStartHome}
      />
      <ConfirmAgentDialog
        change={change}
        max={worker.max_terminal_sessions}
        onClose={() => onChangeChange(null)}
        onConfirm={confirm}
      />
    </>
  );
}
