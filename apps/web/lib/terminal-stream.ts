// What the browser terminal does with each frame, kept apart from xterm.js
// and the socket so it can be tested on its own.

import type { TerminalSession } from "@ro/api-client";

import type { ServerMsg, SessionStatus } from "./terminal-wire";

const STATE_EXITED = "STATE_EXITED";

/** A line shown above the terminal; null clears it. */
export type Notice = "offline" | "reconnecting" | "exited" | null;

export type StreamAction =
  /** Write live output as it is. */
  | { type: "write"; data: Uint8Array }
  /** Clear the terminal and draw a whole snapshot. */
  | { type: "redraw"; data: Uint8Array }
  /** Output was lost: say so and reopen the socket for a fresh snapshot. */
  | { type: "resync" }
  | { type: "notice"; notice: Notice }
  | { type: "status"; status: SessionStatus };

/**
 * Tracks one socket's stream. Output is dropped until a whole snapshot has
 * been drawn: a tab joins before its snapshot arrives, and the snapshot
 * already holds anything written in between. After a snapshot any sequence
 * number is accepted; from then on each must be the last plus one.
 */
export class TerminalStream {
  private chunks: Uint8Array[] = [];
  private drawn = false;
  private lastSeq: bigint | null = null;

  /** Starts over, as for a new socket. */
  reset(): void {
    this.chunks = [];
    this.drawn = false;
    this.lastSeq = null;
  }

  receive(msg: ServerMsg): StreamAction[] {
    switch (msg.kind) {
      case "snapshot": {
        this.drawn = false;
        this.chunks.push(msg.data);
        if (!msg.final) return [];
        const data = concat(this.chunks);
        this.chunks = [];
        this.drawn = true;
        this.lastSeq = null;
        return [
          { type: "redraw", data },
          { type: "notice", notice: null },
        ];
      }
      case "output": {
        if (!this.drawn) return [];
        if (this.lastSeq !== null && msg.seq !== this.lastSeq + 1n) {
          this.drawn = false;
          return [{ type: "resync" }];
        }
        this.lastSeq = msg.seq;
        return [{ type: "write", data: msg.data }];
      }
      case "offline":
        this.reset();
        return [{ type: "notice", notice: "offline" }];
      case "status": {
        const actions: StreamAction[] = [{ type: "status", status: msg.status }];
        if (msg.status.state === STATE_EXITED) actions.push({ type: "notice", notice: "exited" });
        return actions;
      }
    }
  }
}

function concat(parts: Uint8Array[]): Uint8Array {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}

/**
 * Chooses the session to show: the current one while it is live, otherwise
 * the newest live one. An exited current session stays on screen until
 * another goes live, so its last output is not wiped.
 */
export function pickSession(
  currentId: string | null,
  sessions: TerminalSession[],
): TerminalSession | null {
  const current = sessions.find((s) => s.id === currentId);
  if (current?.status === "running") return current;
  const newest = sessions
    .filter((s) => s.status === "running")
    .sort((a, b) => startedAt(b) - startedAt(a))[0];
  return newest ?? current ?? null;
}

/** Sorts missing or invalid start times below every real timestamp. */
function startedAt(session: TerminalSession): number {
  const parsed = Date.parse(session.started_at ?? "");
  return Number.isNaN(parsed) ? Number.NEGATIVE_INFINITY : parsed;
}

/** The stream endpoint on the page's own host; next.config.ts proxies it. */
export function streamUrl(loc: { protocol: string; host: string }, sessionId: string): string {
  const scheme = loc.protocol === "https:" ? "wss" : "ws";
  return `${scheme}://${loc.host}/api/v1/sessions/${encodeURIComponent(sessionId)}/stream`;
}
