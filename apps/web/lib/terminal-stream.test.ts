import { describe, expect, it } from "vitest";

import type { TerminalSession } from "@ro/api-client";

import { pickSession, type StreamAction, streamUrl, TerminalStream } from "./terminal-stream";

const bytes = (s: string) => new TextEncoder().encode(s);
const text = (b: Uint8Array) => new TextDecoder().decode(b);
const out = (seq: bigint, s: string) => ({ kind: "output" as const, seq, data: bytes(s) });
const snap = (s: string, final: boolean) => ({ kind: "snapshot" as const, data: bytes(s), final });

function redrawn(actions: StreamAction[]): string {
  const a = actions[0];
  if (a?.type !== "redraw") throw new Error(`first action is ${a?.type}, want redraw`);
  return text(a.data);
}

describe("TerminalStream", () => {
  it("drops output until the first snapshot is drawn", () => {
    const st = new TerminalStream();
    expect(st.receive(out(4n, "early"))).toEqual([]);
    expect(st.receive(snap("scroll", false))).toEqual([]);
    const drawn = st.receive(snap("back", true));
    expect(redrawn(drawn)).toBe("scrollback");
    expect(drawn).toContainEqual({ type: "notice", notice: null });
  });

  it("takes any sequence number after a snapshot, then expects each next one", () => {
    const st = new TerminalStream();
    st.receive(snap("", true));
    expect(st.receive(out(41n, "a"))).toEqual([{ type: "write", data: bytes("a") }]);
    expect(st.receive(out(42n, "b"))).toEqual([{ type: "write", data: bytes("b") }]);
  });

  it("asks for a resync on a gap and ignores output until the next snapshot", () => {
    const st = new TerminalStream();
    st.receive(snap("", true));
    st.receive(out(1n, "a"));
    expect(st.receive(out(3n, "c"))).toEqual([{ type: "resync" }]);
    expect(st.receive(out(4n, "d"))).toEqual([]);
    st.receive(snap("fresh", true));
    expect(st.receive(out(9n, "e"))).toEqual([{ type: "write", data: bytes("e") }]);
  });

  it("shows the offline notice and waits for the re-attach snapshot", () => {
    const st = new TerminalStream();
    st.receive(snap("", true));
    expect(st.receive({ kind: "offline" })).toEqual([{ type: "notice", notice: "offline" }]);
    expect(st.receive(out(2n, "lost"))).toEqual([]);
    const back = st.receive(snap("again", true));
    expect(back).toContainEqual({ type: "notice", notice: null });
  });

  it("forgets a half-received snapshot when the worker goes offline", () => {
    const st = new TerminalStream();
    st.receive(snap("stale", false));
    st.receive({ kind: "offline" });
    expect(redrawn(st.receive(snap("new", true)))).toBe("new");
  });

  it("reports status and shows the exited notice", () => {
    const st = new TerminalStream();
    const running = { state: "STATE_RUNNING", lastOutputUnixMs: 0 };
    expect(st.receive({ kind: "status", status: running })).toEqual([
      { type: "status", status: running },
    ]);
    const exited = { state: "STATE_EXITED", lastOutputUnixMs: 5 };
    expect(st.receive({ kind: "status", status: exited })).toEqual([
      { type: "status", status: exited },
      { type: "notice", notice: "exited" },
    ]);
  });

  it("starts over on reset", () => {
    const st = new TerminalStream();
    st.receive(snap("", true));
    st.reset();
    expect(st.receive(out(1n, "x"))).toEqual([]);
  });
});

function session(id: string, status: "running" | "exited", startedAt: string): TerminalSession {
  return {
    id,
    tmux_name: "ro-main",
    slot: "main",
    agent_type: "claude-code",
    workspace_dir: "/home/u/project",
    status,
    start_request_id: "",
    title: null,
    started_at: startedAt,
    ended_at: status === "exited" ? startedAt : null,
  };
}

describe("pickSession", () => {
  const old = session("tsess_old", "running", "2026-10-12T08:00:00Z");
  const newer = session("tsess_new", "running", "2026-10-12T09:00:00Z");
  const gone = session("tsess_gone", "exited", "2026-10-12T10:00:00Z");

  it("picks the newest live session", () => {
    expect(pickSession(null, [old, gone, newer])?.id).toBe("tsess_new");
  });

  it("keeps the current session while it is live", () => {
    expect(pickSession("tsess_old", [old, newer])?.id).toBe("tsess_old");
  });

  it("moves off an exited session to a live one", () => {
    expect(pickSession("tsess_gone", [gone, old])?.id).toBe("tsess_old");
  });

  it("keeps showing an exited session when nothing else is live", () => {
    expect(pickSession("tsess_gone", [gone])?.id).toBe("tsess_gone");
  });

  it("finds nothing when no session is live", () => {
    expect(pickSession(null, [gone])).toBeNull();
  });
});

describe("streamUrl", () => {
  it("uses ws for http and wss for https, on the page's own host", () => {
    expect(streamUrl({ protocol: "http:", host: "vps:3000" }, "tsess_1")).toBe(
      "ws://vps:3000/api/v1/sessions/tsess_1/stream",
    );
    expect(streamUrl({ protocol: "https:", host: "ro.example" }, "tsess_1")).toBe(
      "wss://ro.example/api/v1/sessions/tsess_1/stream",
    );
  });
});
