import { useState } from "react";
import type { TerminalSession, Worker } from "@ro/api-client";

import type { AgentTab } from "../agent-tabs";
import { commandErrorText } from "../terminal-commands";

/**
 * What the Terminal tab does to one agent tab itself (spec §4.9): start an
 * ended agent again and name the tab in place (D-078). A refusal is shown
 * on the tab it came from, until another action or tab clears it.
 */
export function useAgentTabActions({
  worker,
  onRestart,
  onRename,
}: {
  worker: Pick<Worker, "max_terminal_sessions">;
  onRestart: (session: TerminalSession, agentType: string) => Promise<void>;
  onRename: (session: TerminalSession, title: string | null) => Promise<void>;
}) {
  const [error, setError] = useState<{ key: string; text: string } | null>(null);
  // The tab whose name is being edited in place (D-078).
  const [renamingKey, setRenamingKey] = useState<string | null>(null);

  const rename = (tab: AgentTab, title: string | null) => {
    setRenamingKey(null);
    if (!tab.session) return;
    onRename(tab.session, title).catch((err: unknown) =>
      setError({
        key: tab.key,
        text: err instanceof Error ? err.message : "The tab could not be renamed.",
      }),
    );
  };

  const startAgain = (s: TerminalSession, key: string) => {
    setError(null);
    onRestart(s, s.agent_type).catch((err: unknown) =>
      setError({ key, text: commandErrorText(err, worker.max_terminal_sessions) }),
    );
  };

  return {
    /** The refusal to show on the tab with this key, or null. */
    errorFor: (key: string | undefined) => (error && error.key === key ? error.text : null),
    clearError: () => setError(null),
    renamingKey,
    setRenamingKey,
    rename,
    startAgain,
  };
}
