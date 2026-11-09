import { ApiError, type TerminalRequest, type TerminalSession } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import { commandErrorText, describeRequest, homeErrorText, refusalText } from "./terminal-commands";

const session = (over: Partial<TerminalSession> = {}): TerminalSession => ({
  id: "tsess_1",
  tmux_name: "ro-k3f9",
  slot: "extra",
  agent_type: "claude-code",
  workspace_dir: "/home/me/projects/website",
  status: "running",
  start_request_id: "",
  title: null,
  started_at: "2026-10-24T10:00:00Z",
  ended_at: null,
  ...over,
});

const req = (over: Partial<TerminalRequest> = {}): TerminalRequest => ({
  id: "treq_1",
  kind: "restart",
  agent_type: "claude-code",
  directory: "",
  session_id: "tsess_1",
  tmux_name: "ro-k3f9",
  state: "pending",
  reason: "",
  detail: "",
  at: "2026-10-24T10:01:00Z",
  requested_by: "owner",
  end_reason: "",
  ...over,
});

const problem = (status: number, code: string, detail = "") =>
  new ApiError(status, { type: "about:blank", title: "x", status, code, detail }, "x");

describe("describeRequest", () => {
  it("tells a switch, a move, a restart and starting again apart", () => {
    expect(describeRequest(req({ agent_type: "codex" }), session()).pending).toBe(
      "Switching to Codex…",
    );
    expect(describeRequest(req({ directory: "/home/me/blog" }), session()).pending).toBe(
      "Moving Claude Code to blog…",
    );
    expect(describeRequest(req(), session()).pending).toBe("Restarting Claude Code…");
    const ended = session({ status: "exited" });
    expect(describeRequest(req({ directory: ended.workspace_dir }), ended).pending).toBe(
      "Starting Claude Code again in website…",
    );
    expect(
      describeRequest(req({ agent_type: "codex", directory: "/srv/app" }), ended).pending,
    ).toBe("Starting Codex in app…");
  });

  it("words starts and ends, pending and failed", () => {
    const start = req({
      kind: "start",
      agent_type: "codex",
      directory: "~/projects/nope",
      session_id: "",
      tmux_name: "",
    });
    expect(describeRequest(start, null)).toEqual({
      pending: "Starting Codex in nope…",
      failed: "Codex could not start in nope",
    });
    expect(describeRequest(req({ kind: "end", agent_type: "" }), session())).toEqual({
      pending: "Ending Claude Code…",
      failed: "Claude Code could not be ended",
    });
  });
});

describe("the Home tab's start", () => {
  it("names Home, not a folder", () => {
    const start = req({ kind: "start", tmux_name: "ro-home", session_id: "", directory: "" });
    expect(describeRequest(start, null)).toEqual({
      pending: "Starting Home · Claude Code…",
      failed: "Home · Claude Code could not start",
    });
  });
});

describe("refusalText", () => {
  it("prefers the worker's own words, else explains the reason", () => {
    expect(refusalText(req({ reason: "stale", detail: "refresh and try again" }))).toBe(
      "refresh and try again",
    );
    expect(refusalText(req({ reason: "folder_in_use" }))).toBe(
      "Another agent runs in that folder.",
    );
    expect(refusalText(req({ reason: "something_new" }))).toBe("The worker refused.");
  });
});

describe("commandErrorText", () => {
  it("explains each documented code", () => {
    expect(commandErrorText(problem(409, "worker_offline"))).toBe(
      "This machine is offline. Try again once it reconnects.",
    );
    expect(commandErrorText(problem(409, "not_supported"))).toBe(
      "Update this worker to run agents in parallel.",
    );
    expect(commandErrorText(problem(409, "limit_reached"), 4)).toBe(
      "This machine already runs 4 agents, the most it allows. End one first.",
    );
    expect(commandErrorText(problem(422, "invalid_directory"))).toBe(
      "Use an absolute path, or one starting with ~/",
    );
    expect(commandErrorText(problem(409, "folder_in_use"))).toMatch(
      /already running in that folder/,
    );
  });

  it("explains the Home agent's codes (D-046)", () => {
    expect(commandErrorText(problem(409, "home_exists"))).toBe(
      "This machine already runs a Home tab.",
    );
    expect(commandErrorText(problem(422, "home_folder"))).toBe(
      "The Home tab always runs in the projects root.",
    );
    expect(commandErrorText(problem(409, "not_awaiting"))).toMatch(/no longer waiting/);
    expect(homeErrorText(problem(409, "not_supported"))).toBe(
      "Update this worker to run a Home tab.",
    );
    expect(homeErrorText(problem(409, "home_exists"))).toBe(
      "This machine already runs a Home tab.",
    );
  });

  it("falls back to the problem's detail, then to the status, then to the network", () => {
    expect(commandErrorText(problem(500, "", "database down"))).toBe("database down");
    expect(commandErrorText(new ApiError(502, undefined, "x"))).toBe(
      "The control plane answered 502. Try again.",
    );
    expect(commandErrorText(new TypeError("fetch failed"))).toBe(
      "Could not reach the control plane. Try again.",
    );
  });
});
