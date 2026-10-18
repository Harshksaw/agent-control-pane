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
