import type { TerminalSession } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import type { AgentTab } from "./agent-tabs";
import type { SessionStatus } from "./terminal-wire";
import { headerActivity, headerAgentLabel } from "./workspace-header";

const session = { id: "s1", ended_at: null } as unknown as TerminalSession;
const ended = { id: "s0", ended_at: "2026-12-18T10:00:00Z" } as unknown as TerminalSession;

function tab(over: Partial<AgentTab>): AgentTab {
  return {
    key: "k",
    tmuxName: "ro-1",
    slot: "main",
    session: null,
    agentType: "claude-code",
    directory: "/w",
    state: "live",
    pending: null,
    failed: null,
    byHome: false,
    ...over,
  } as AgentTab;
}

describe("headerActivity", () => {
  it("is running for a live session, with the frame's last output", () => {
    const frame = { state: "STATE_RUNNING", lastOutputUnixMs: 42 } as unknown as SessionStatus;
    const a = headerActivity({
      workerStatus: "online",
      selected: tab({ session }),
      liveSession: session,
      liveFrame: frame,
    });
    expect(a).toEqual({
      sessionStatus: "running",
      lastOutputUnixMs: 42,
      endedAt: null,
      note: undefined,
    });
  });

  it("takes an exited frame over a poll that still says live", () => {
    const frame = { state: "STATE_EXITED" } as unknown as SessionStatus;
    const a = headerActivity({
      workerStatus: "online",
      selected: tab({ session }),
      liveSession: session,
      liveFrame: frame,
    });
    expect(a.sessionStatus).toBe("exited");
  });

  it("is exited for a tab whose session ended, and null with no tab", () => {
    const a = headerActivity({
      workerStatus: "online",
      selected: tab({ session: ended, state: "exited" }),
      liveSession: null,
      liveFrame: undefined,
    });
    expect(a.sessionStatus).toBe("exited");
    expect(a.endedAt).toBe(ended.ended_at);
    expect(
      headerActivity({
        workerStatus: "online",
        selected: null,
        liveSession: null,
        liveFrame: undefined,
      }).sessionStatus,
    ).toBeNull();
  });

  it("notes an agent not running yet, only while the worker is online", () => {
    const pending = tab({ state: "pending", pending: {} as AgentTab["pending"] });
    const note = (selected: AgentTab, workerStatus: "online" | "offline" = "online") =>
      headerActivity({ workerStatus, selected, liveSession: null, liveFrame: undefined }).note;
    expect(note(pending)).toBe("starting…");
    expect(note(tab({ state: "refused" }))).toBe("not started");
    expect(note(tab({ state: "lost" }))).toBe("no answer");
    expect(note(tab({ state: "exited" }))).toBeUndefined();
    expect(note(pending, "offline")).toBeUndefined();
  });
});

describe("headerAgentLabel", () => {
  it("names the selected tab's agent, the Home slot as Home", () => {
    expect(headerAgentLabel(tab({ agentType: "codex" }), [])).toBe("Codex");
    expect(headerAgentLabel(tab({ slot: "home" }), [])).toBe("Home · Claude Code");
  });

  it("falls back to the worker's first agent, then to No agent", () => {
    expect(headerAgentLabel(null, ["claude-code", "codex"])).toBe("Claude Code");
    expect(headerAgentLabel(null, [])).toBe("No agent");
  });
});
