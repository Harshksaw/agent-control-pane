import { describe, expect, it } from "vitest";

import { agentChoices, formatAgentLabel } from "./agents";

describe("formatAgentLabel", () => {
  it("formats claude-code", () => {
    expect(formatAgentLabel("claude-code")).toBe("Claude Code");
  });

  it("formats codex", () => {
    expect(formatAgentLabel("codex")).toBe("Codex");
  });

  it("formats opencode", () => {
    expect(formatAgentLabel("opencode")).toBe("OpenCode");
  });

  it("formats shell", () => {
    expect(formatAgentLabel("shell")).toBe("Shell");
  });

  it("falls back to raw agent_type for unknown vendors", () => {
    expect(formatAgentLabel("custom-bot")).toBe("custom-bot");
  });

  it("handles empty or null agent_type", () => {
    expect(formatAgentLabel(null)).toBe("Unknown");
    expect(formatAgentLabel("")).toBe("Unknown");
  });
});

describe("agentChoices", () => {
  it("offers the known agents in order, marking the ones the worker has", () => {
    expect(agentChoices(["codex"])).toEqual([
      { type: "claude-code", label: "Claude Code", installed: false },
      { type: "codex", label: "Codex", installed: true },
      { type: "opencode", label: "OpenCode", installed: false },
    ]);
  });

  it("adds any other agent the worker reports", () => {
    expect(agentChoices(["claude-code", "aider"]).map((a) => a.type)).toEqual([
      "claude-code",
      "codex",
      "opencode",
      "aider",
    ]);
  });

  // D-075: the shell is offered when the worker reports it in
  // capabilities.agents (every current worker, unless RO_SHELL=off).
  it("offers the shell only when the worker reports it", () => {
    expect(agentChoices(["claude-code"]).map((a) => a.type)).not.toContain("shell");
    expect(agentChoices(["claude-code", "shell"]).at(-1)).toEqual({
      type: "shell",
      label: "Shell",
      installed: true,
    });
  });
});
