"use client";

import "@xterm/xterm/css/xterm.css";

import { useEffect, useRef, useState } from "react";

import type { TerminalSession } from "@ro/api-client";

import { api } from "@/lib/api";
import {
  type Notice,
  pickSession,
  type StreamAction,
  streamUrl,
  TerminalStream,
} from "@/lib/terminal-stream";
import { decodeServer, encodeInput, encodeResize, type SessionStatus } from "@/lib/terminal-wire";

const DISCOVERY_MS = 5000;
const FIT_DEBOUNCE_MS = 150;
const BACKOFF_MS = [500, 1000, 2000, 4000, 8000];
const RESYNC_NOTICE = "\r\n[output truncated — resyncing]\r\n";
// ESC c, the terminal's full reset. Written in-band so it runs after any
// output xterm.js has queued but not yet parsed; term.reset() would run first.
const FULL_RESET = "\x1bc";

const NOTICE_TEXT: Record<Exclude<Notice, null>, string> = {
  offline: "Worker offline. Reconnecting…",
  reconnecting: "Connection lost. Reconnecting…",
  exited: "The agent has exited.",
};

type Discovery =
  | { kind: "loading" }
  | { kind: "unreachable" }
  | { kind: "none" }
  | { kind: "found"; session: TerminalSession };

/** Finds the session to show, checking again every few seconds. */
function useSession(): Discovery {
  const [found, setFound] = useState<Discovery>({ kind: "loading" });
  const currentId = useRef<string | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    // One load at a time, so a slow poll cannot land after a newer one.
    let busy = false;
    const load = async () => {
      if (busy) return;
      busy = true;
      try {
        let partial = false;
        const workers = await api.listWorkers({ signal });
        const lists = await Promise.all(
          workers.map((w) =>
            api.listWorkerSessions(w.id, { signal }).catch(() => {
              partial = true;
              return [];
            }),
          ),
        );
        const sessions = lists.flat();
        const session = pickSession(currentId.current, sessions);
        // If the current session is in no answer, it may belong to a worker
        // whose list failed: that cannot show it ended, so keep it.
        const unseen = !sessions.some((s) => s.id === currentId.current);
        if (partial && unseen && currentId.current !== null && session?.id !== currentId.current)
          return;
        currentId.current = session?.id ?? null;
        setFound((prev) =>
          session === null
            ? { kind: "none" }
            : prev.kind === "found" &&
                prev.session.id === session.id &&
                prev.session.status === session.status
              ? prev
              : { kind: "found", session },
        );
      } catch {
        // Keep a session on screen through a blip; its socket reconnects.
        if (!signal.aborted)
          setFound((prev) => (prev.kind === "found" ? prev : { kind: "unreachable" }));
      } finally {
        busy = false;
      }
    };
    void load();
    const timer = setInterval(() => void load(), DISCOVERY_MS);
    return () => {
      controller.abort();
      clearInterval(timer);
    };
  }, []);

  return found;
}

export function SessionTerminal({ onAddWorker }: { onAddWorker?: () => void } = {}) {
  const found = useSession();
  const sessionId = found.kind === "found" ? found.session.id : null;

  return (
    <section className="mt-10">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 className="text-lg font-semibold tracking-tight">Terminal</h2>
        {found.kind === "found" && (
          <p className="font-mono text-xs text-zinc-500">
            {found.session.agent_type} · tmux {found.session.tmux_name} · {found.session.id}
          </p>
        )}
      </div>
      {found.kind === "found" ? (
        <TerminalView key={sessionId} sessionId={found.session.id} />
      ) : (
        <p className="mt-3 rounded-lg border border-dashed border-zinc-300 px-4 py-10 text-center text-sm text-zinc-500 dark:border-zinc-700">
          {found.kind === "loading" && "Looking for a terminal session…"}
          {found.kind === "unreachable" && "Can't reach the control plane. Retrying…"}
          {found.kind === "none" && (
            <span>
              No terminal session yet.{" "}
              {onAddWorker ? (
                <button
                  type="button"
                  data-testid="terminal-add-worker-button"
                  onClick={onAddWorker}
                  className="font-medium text-zinc-900 underline hover:text-zinc-700 dark:text-zinc-100 dark:hover:text-zinc-300"
                >
                  Add a worker
                </button>
              ) : (
                "Add a worker"
              )}{" "}
              or start ro-worker with RO_WORKSPACE_DIR set.
            </span>
          )}
        </p>
      )}
    </section>
  );
}

function TerminalView({ sessionId }: { sessionId: string }) {
  const hostRef = useRef<HTMLDivElement>(null);
  const [notice, setNotice] = useState<Notice>(null);
  const [status, setStatus] = useState<SessionStatus | null>(null);

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    let disposed = false;
    let cleanup = () => {};

    // xterm.js touches the DOM when it loads, so it is imported here, in the
    // browser, rather than at the top of a file the server also renders.
    void Promise.all([import("@xterm/xterm"), import("@xterm/addon-fit")]).then(
      ([{ Terminal }, { FitAddon }]) => {
        if (disposed) return;
        const term = new Terminal({
          cursorBlink: true,
          fontFamily: 'ui-monospace, "SFMono-Regular", Menlo, Consolas, monospace',
          fontSize: 13,
          scrollback: 10_000,
          theme: { background: "#09090b" },
        });
        const fit = new FitAddon();
        term.loadAddon(fit);
        term.open(host);
        fit.fit();

        const stream = new TerminalStream();
        const encoder = new TextEncoder();
        let ws: WebSocket | null = null;
        let attempt = 0;
        let retry: ReturnType<typeof setTimeout> | undefined;
        let sentSize = "";
        let focused = false;

        const send = (frame: Uint8Array) => {
          if (ws?.readyState === WebSocket.OPEN) ws.send(frame);
        };
        const sendSize = () => {
          const size = `${term.cols}x${term.rows}`;
          if (size === sentSize || ws?.readyState !== WebSocket.OPEN) return;
          try {
            ws.send(encodeResize(term.cols, term.rows));
            sentSize = size;
          } catch {
            // A zero size while the page is hidden; the next fit sends it.
          }
        };

        const apply = (actions: StreamAction[]) => {
          for (const a of actions) {
            switch (a.type) {
              case "write":
                term.write(a.data);
                break;
              case "redraw":
                term.write(FULL_RESET);
                // Focus once the first snapshot is drawn, so there is a
                // screen to type into; keys typed before it would reach the
                // agent unseen.
                term.write(a.data, () => {
                  if (disposed || focused) return;
                  focused = true;
                  term.focus();
                });
                break;
              case "resync":
                term.write(RESYNC_NOTICE);
                reopen();
                break;
              case "notice":
                setNotice(a.notice);
                break;
              case "status":
                setStatus(a.status);
                break;
            }
          }
        };

        const connect = () => {
          stream.reset();
          sentSize = "";
          const sock = new WebSocket(streamUrl(window.location, sessionId));
          sock.binaryType = "arraybuffer";
          ws = sock;
          // The control plane wants the tab's size as its first frame.
          sock.onopen = () => {
            attempt = 0;
            sendSize();
          };
          sock.onmessage = (ev: MessageEvent) => {
            // A socket replaced by reopen() can still deliver frames while it
            // closes; they belong to the old stream, not the reset one.
            if (ws !== sock || !(ev.data instanceof ArrayBuffer)) return;
            try {
              apply(stream.receive(decodeServer(new Uint8Array(ev.data))));
            } catch (err) {
              console.warn("terminal: unreadable frame", err);
            }
          };
          sock.onclose = () => {
            if (ws !== sock || disposed) return;
            setNotice((n) => (n === "exited" ? n : "reconnecting"));
            retry = setTimeout(connect, BACKOFF_MS[Math.min(attempt++, BACKOFF_MS.length - 1)]);
          };
        };
        const reopen = () => {
          const old = ws;
          ws = null;
          old?.close();
          clearTimeout(retry);
          connect();
        };

        const onData = term.onData((d) => send(encodeInput(encoder.encode(d))));
        const onBinary = term.onBinary((d) =>
          send(encodeInput(Uint8Array.from(d, (c) => c.charCodeAt(0) & 0xff))),
        );

        let fitTimer: ReturnType<typeof setTimeout> | undefined;
        const observer = new ResizeObserver(() => {
          clearTimeout(fitTimer);
          fitTimer = setTimeout(() => {
            fit.fit();
            sendSize();
          }, FIT_DEBOUNCE_MS);
        });
        observer.observe(host);

        connect();

        cleanup = () => {
          clearTimeout(retry);
          clearTimeout(fitTimer);
          observer.disconnect();
          onData.dispose();
          onBinary.dispose();
          const sock = ws;
          ws = null;
          sock?.close();
          term.dispose();
        };
      },
    );

    return () => {
      disposed = true;
      cleanup();
    };
  }, [sessionId]);

  return (
    <div className="mt-3 overflow-hidden rounded-lg border border-zinc-200 bg-zinc-950 dark:border-zinc-800">
      {notice !== null && (
        <p
          role="status"
          className="border-b border-amber-300/30 bg-amber-100 px-3 py-1.5 text-sm text-amber-900 dark:bg-amber-950 dark:text-amber-200"
        >
          {NOTICE_TEXT[notice]}
        </p>
      )}
      <div ref={hostRef} className="h-[70vh] min-h-80 w-full p-2" />
      {status !== null && (
        <p className="border-t border-zinc-800 px-3 py-1 font-mono text-xs text-zinc-400">
          {status.state.replace(/^STATE_/, "").toLowerCase()}
          {status.lastOutputUnixMs === 0
            ? " · no output yet"
            : ` · last output ${new Date(status.lastOutputUnixMs).toLocaleTimeString()}`}
        </p>
      )}
    </div>
  );
}
