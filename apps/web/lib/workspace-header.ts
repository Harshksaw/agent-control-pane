// What the workspace header says about the selected agent tab (spec §11.2):
// its session's state and the agent's name. Pure, so it is tested without a
// browser.

import type { TerminalSession, TerminalSessionStatus, Worker } from "@ro/api-client";

import type { AgentTab } from "./agent-tabs";
import { formatAgentLabel, homeLabel } from "./agents";
import type { SessionStatus } from "./terminal-wire";

export interface HeaderActivity {
  sessionStatus: TerminalSessionStatus | null;
  lastOutputUnixMs?: number | undefined;
  endedAt?: string | null | undefined;
  /** Shown instead of the activity dot for an agent not running yet: "starting…". */
  note?: string | undefined;
}

/**
 * The header's session: the selected tab's, live or last ended. A
 * STATE_EXITED frame wins over a poll that has not caught up yet.
 */
export function headerActivity({
  workerStatus,
  selected,
  liveSession,
  liveFrame,
}: {
  workerStatus: Worker["status"];
  selected: AgentTab | null;
  liveSession: TerminalSession | null;
  liveFrame: SessionStatus | undefined;
}): HeaderActivity {
  const selectedSession = selected?.session ?? null;
  return {
    sessionStatus:
      liveFrame?.state === "STATE_EXITED"
        ? "exited"
        : liveSession
          ? "running"
          : selectedSession
            ? "exited"
            : null,
    lastOutputUnixMs: liveFrame?.lastOutputUnixMs,
    endedAt: selectedSession?.ended_at,
    // An agent not running yet is neither idle nor exited.
    note:
      workerStatus !== "online" || !selected || liveSession
        ? undefined
        : selected.pending
          ? "starting…"
          : selected.state === "refused"
            ? "not started"
            : selected.state === "lost"
              ? "no answer"
              : undefined,
  };
}

/** The selected tab's agent, else the worker's first, else "No agent". */
export function headerAgentLabel(selected: AgentTab | null, agents: string[]): string {
  if (selected) {
    return selected.slot === "home"
      ? homeLabel(selected.agentType)
      : formatAgentLabel(selected.agentType);
  }
  return agents.length > 0 ? formatAgentLabel(agents[0]) : "No agent";
}
