import { describe, expect, it } from "vitest";

import { formatAgentLabel } from "./agents";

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
