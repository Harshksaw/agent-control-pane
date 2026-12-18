import { ApiError } from "@ro/api-client";
import type { TerminalRequest, TerminalSession } from "@ro/api-client";
import { type Dispatch, type SetStateAction, useState } from "react";

import type { AgentTabsAction } from "../agent-tabs";
import { api } from "../api";

export interface AgentCommands {
  start: (agentType: string, directory: string) => Promise<void>;
  restart: (session: TerminalSession, agentType: string, directory?: string) => Promise<void>;
  startHome: (agentType: string) => Promise<void>;
  /** End it or Keep, for the Home agent's end request (D-046). */
  answerEnd: (request: TerminalRequest, allow: boolean) => Promise<void>;
  end: (session: TerminalSession) => Promise<void>;
  /** Names a tab (D-078); throws an Error whose message the editor shows. */
  rename: (session: TerminalSession, title: string | null) => Promise<void>;
  /** The Home agent's end requests answered here, hidden before the next poll drops them. */
  answered: string[];
}

/**
 * The workspace's agent commands (D-035). Each answers 202, sent but not
 * done; the polls show the result. Errors reach the dialog or button that
 * sent them.
 */
export function useAgentCommands({
  workerId,
  sessions,
  setSessions,
  dispatch,
  reload,
  refreshSoon,
}: {
  workerId: string;
  sessions: TerminalSession[];
  setSessions: Dispatch<SetStateAction<TerminalSession[]>>;
  dispatch: (action: AgentTabsAction) => void;
  reload: () => Promise<void>;
  refreshSoon: () => void;
}): AgentCommands {
  const [answered, setAnswered] = useState<string[]>([]);

  const sent = (request: TerminalRequest, select: boolean) => {
    dispatch({ type: "sent", request, sessions, nowMs: Date.now(), select });
    refreshSoon();
  };

  const start = async (agentType: string, directory: string) => {
    sent(await api.startTerminal(workerId, { agent_type: agentType, directory }), true);
  };
  const restart = async (session: TerminalSession, agentType: string, directory?: string) => {
    const request = await api.restartTerminal(
      session.id,
      directory ? { agent_type: agentType, directory } : { agent_type: agentType },
    );
    sent(request, true);
  };
  const startHome = async (agentType: string) => {
    sent(await api.startTerminal(workerId, { agent_type: agentType, role: "home" }), true);
  };
  // An allowed end is followed like the page's own, so its tab closes rather than stays.
  const answerEnd = async (r: TerminalRequest, allow: boolean) => {
    if (allow) {
      const request = await api.allowTerminalRequest(r.id);
      dispatch({ type: "sent", request, sessions, nowMs: Date.now(), select: false });
    } else {
      await api.denyTerminalRequest(r.id);
    }
    setAnswered((prev) => [...prev, r.id].slice(-50));
    refreshSoon();
  };
  const end = async (session: TerminalSession) => {
    sent(await api.endTerminal(session.id), false);
  };
  // Shown at once, put back if the control plane refuses.
  const rename = async (session: TerminalSession, title: string | null) => {
    const before = session.title ?? null;
    const show = (t: string | null) =>
      setSessions((prev) => prev.map((x) => (x.id === session.id ? { ...x, title: t } : x)));
    show(title);
    try {
      const saved = await api.renameTerminal(session.id, title);
      show(saved.title ?? null);
      void reload();
    } catch (err) {
      show(before);
      const detail = err instanceof ApiError ? err.problem?.detail : undefined;
      throw new Error(
        detail
          ? `The tab could not be renamed: ${detail}`
          : "The tab could not be renamed. Try again.",
      );
    }
  };

  return { start, restart, startHome, answerEnd, end, rename, answered };
}
