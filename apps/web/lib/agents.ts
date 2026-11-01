/**
 * Agent vendor and display labels (§6.4).
 * Single map in the web app: claude-code → "Claude Code", codex → "Codex",
 * opencode → "OpenCode", shell → "Shell", anything else → raw agent_type.
 * No icons or colours per vendor.
 */
export function formatAgentLabel(agentType: string | undefined | null): string {
  if (!agentType) return "Unknown";
  switch (agentType) {
    case "claude-code":
      return "Claude Code";
    case "codex":
      return "Codex";
    case "opencode":
      return "OpenCode";
    case "shell":
      return "Shell";
    default:
      return agentType;
  }
}

/** The agents a worker can run, in the order the dashboard offers them (D-030, D-035). */
export const KNOWN_AGENTS: readonly string[] = ["claude-code", "codex", "opencode"];

export interface AgentChoice {
  type: string;
  label: string;
  /** In the worker's capabilities.agents: found on its PATH when it connected. */
  installed: boolean;
}

/** The known agents, then any other the worker reports, each marked installed or not. */
export function agentChoices(installed: string[]): AgentChoice[] {
  return [...KNOWN_AGENTS, ...installed.filter((a) => !KNOWN_AGENTS.includes(a))].map((type) => ({
    type,
    label: formatAgentLabel(type),
    installed: installed.includes(type),
  }));
}

/** The tab the Home agent runs in (D-046): one per worker, in its projects root. */
export const HOME_TMUX = "ro-home";

/** "Home · Claude Code": the Home tab's name, wherever it is shown. */
export function homeLabel(agentType: string | undefined | null): string {
  return `Home · ${formatAgentLabel(agentType)}`;
}
