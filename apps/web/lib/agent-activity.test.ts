import type { TerminalRequest, TerminalSession, Worker } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import { agentActivity } from "./agent-activity";

const T0 = Date.parse("2026-10-24T10:00:00Z");
const iso = (s: number) => new Date(T0 + s * 1000).toISOString();

const s = (over: Partial<TerminalSession>): TerminalSession => ({
  id: "tsess_1",
  tmux_name: "ro-k3f9",
  slot: "extra",
  agent_type: "codex",
  workspace_dir: "/home/me/projects/website",
  status: "running",
  start_request_id: "",
  title: null,
  started_at: iso(0),
  ended_at: null,
  ...over,
});

const texts = (sessions: TerminalSession[], requests: TerminalRequest[] = [], worker?: Worker) =>
  agentActivity(sessions, requests, worker).map((l) => l.text);

describe("agentActivity", () => {
  it("says who started an extra tab, but not the main one, which starts with the worker", () => {
    expect(
      texts([
        s({}),
        s({
          id: "tsess_m",
          tmux_name: "ro-main",
          slot: "main",
          agent_type: "claude-code",
          started_at: iso(-10),
          workspace_dir: "/home/me/ro-workspace",
        }),
      ]),
    ).toEqual(["Codex started in website by you", "Claude Code started in ro-workspace"]);
  });

  it("reads a replaced session as a change of agent, of folder, or a restart", () => {
    const first = s({ status: "exited", ended_at: iso(100) });
    expect(
      texts([first, s({ id: "tsess_2", agent_type: "opencode", started_at: iso(100) })]),
    ).toEqual(["Agent changed to OpenCode in website", "Codex started in website by you"]);
    expect(
      texts([first, s({ id: "tsess_2", workspace_dir: "/home/me/blog", started_at: iso(101) })])[0],
    ).toBe("Codex moved from website to blog");
    expect(texts([first, s({ id: "tsess_2", started_at: iso(102) })])[0]).toBe(
      "Codex restarted in website",
    );
  });

  it("says Ended when nothing replaced the agent, and started again after a gap", () => {
    const first = s({ status: "exited", ended_at: iso(100) });
    expect(texts([first])).toEqual(["Codex ended in website", "Codex started in website by you"]);
    expect(texts([first, s({ id: "tsess_2", started_at: iso(400) })])).toEqual([
      "Codex started again in website by you",
      "Codex ended in website",
      "Codex started in website by you",
    ]);
  });

  it("lists the worker's refusals with its words", () => {
    const refused: TerminalRequest = {
      id: "treq_1",
      kind: "start",
      agent_type: "codex",
      directory: "~/projects/nope",
      session_id: "",
      tmux_name: "",
      state: "refused",
      reason: "bad_directory",
      detail: "no such folder",
      at: iso(50),
      requested_by: "owner",
      end_reason: "",
    };
    const pending = { ...refused, id: "treq_2", state: "pending" as const, at: iso(60) };
    const lines = agentActivity([s({})], [refused, pending]);
    expect(lines[0]).toMatchObject({
      text: "Codex could not start in nope",
      detail: "no such folder",
      tone: "warning",
    });
    expect(lines).toHaveLength(2);
  });

  it("adds the worker's connect, newest first", () => {
    const worker = {
      session: {
        id: "wsess_1",
        protocol_version: "1",
        started_at: iso(30),
        last_heartbeat_at: iso(30),
        ended_at: null,
      },
    } as Worker;
    expect(texts([s({})], [], worker)).toEqual([
      "Worker connected",
      "Codex started in website by you",
    ]);
  });

  it("says which agents Home opened, and what it asks to end (D-046)", () => {
    const home = s({
      id: "tsess_h",
      tmux_name: "ro-home",
      slot: "home",
      agent_type: "claude-code",
      workspace_dir: "/home/me/projects",
      start_request_id: "treq_h",
      started_at: iso(0),
    });
    const opened = s({ id: "tsess_2", start_request_id: "treq_o", started_at: iso(20) });
    const asked: TerminalRequest = {
      id: "treq_ask",
      kind: "end",
      agent_type: "",
      directory: "",
      session_id: "tsess_2",
      tmux_name: "ro-k3f9",
      state: "awaiting_owner",
      reason: "",
      detail: "",
      at: iso(40),
      requested_by: "home",
      end_reason: "it has finished",
    };
    const refused: TerminalRequest = {
      ...asked,
      id: "treq_r",
      kind: "start",
      agent_type: "codex",
      directory: "/home/me/projects/blog",
      session_id: "",
      tmux_name: "",
      state: "refused",
      reason: "folder_in_use",
      end_reason: "",
      at: iso(30),
    };
    const lines = agentActivity([home, opened], [asked, refused], null, new Set(["treq_o"]));
    expect(lines.map((l) => l.text)).toEqual([
      "Home asks to end Codex in website",
      "Codex could not start in blog, asked by Home",
      "Codex started in website by Home",
      "Home · Claude Code started by you",
    ]);
    expect(lines[0]).toMatchObject({ detail: "it has finished", tone: "warning" });
    // Without the request on record, the start is the owner's.
    expect(texts([opened])).toEqual(["Codex started in website by you"]);
  });
});
