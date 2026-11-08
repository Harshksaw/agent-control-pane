"use client";

import "@xterm/xterm/css/xterm.css";

import { type MutableRefObject, useEffect, useRef, useState } from "react";

import type { TerminalSession } from "@ro/api-client";

import { api } from "@/lib/api";
import { writeClipboard } from "@/lib/clipboard";
import { activity } from "@/lib/status";
import { clipboardKey, copyPreview, opensLink, osc52Text, safeLink } from "@/lib/terminal-keys";
import {
  type Notice,
  pickSession,
  type StreamAction,
  streamUrl,
  TerminalStream,
} from "@/lib/terminal-stream";
import { decodeServer, encodeInput, encodeResize, type SessionStatus } from "@/lib/terminal-wire";

const DISCOVERY_MS = 5000;
// Full jitter: each backoff step picks random(0, step) so a fleet of tabs
// doesn't burst-reconnect in lockstep after a control-plane restart.
const BACKOFF_MS = [500, 1000, 2000, 4000, 8000];
const RESYNC_NOTICE = "\r\n[output truncated — resyncing]\r\n";
// ESC c, the terminal's full reset. Written in-band so it runs after any
// output xterm.js has queued but not yet parsed; term.reset() would run first.
const FULL_RESET = "\x1bc";
// WebSocket close code 1008 means "policy violation" — the control plane uses
// it to signal that the session cookie expired. Redirect to /login.
const WS_POLICY_VIOLATION = 1008;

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
            api.listWorkerSessions(w.id, { signal }).catch((err: unknown) => {
              // Let a 401 reach the outer handler so we bounce to /login.
              if (
                err &&
                typeof err === "object" &&
                "status" in err &&
                (err as { status: number }).status === 401
              ) {
                throw err;
              }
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
      } catch (err: unknown) {
        // A 401 means we've been signed out — bounce to login
        if (
          err &&
          typeof err === "object" &&
          "status" in err &&
          (err as { status: number }).status === 401
        ) {
          // Sign-out: a full reload clears in-memory state.
          // eslint-disable-next-line @next/next/no-location-assign-relative-destination
          window.location.assign("/login");
          return;
        }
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

import { ACTIVITY_TIMEOUT_MS } from "@/lib/status";

/** Pulsing activity dot shown when the agent is running and producing output (§6.2) */
function ActivityDot({ status }: { status: SessionStatus | null }) {
  const isRunning = status?.state === "STATE_RUNNING";
  const recentMs = status?.lastOutputUnixMs ?? 0;
  // Tick a clock so the "active" window closes on its own, without calling
  // Date.now() during render.
  const [now, setNow] = useState(0);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  // Active (pulsing) when output was seen in the last 10 seconds (§6.2)
  const isActive = isRunning && recentMs > 0 && now > 0 && now - recentMs < ACTIVITY_TIMEOUT_MS;

  if (!isRunning) return null;

  return (
    <span
      className="relative flex h-2 w-2 shrink-0"
      aria-label={isActive ? "Agent active" : "Agent running"}
    >
      {isActive && (
        <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-emerald-400 opacity-75" />
      )}
      <span
        className={`relative inline-flex h-2 w-2 rounded-full ${isActive ? "bg-emerald-500" : "bg-emerald-400"}`}
      />
    </span>
  );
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

/** Keys a phone keyboard lacks, shown under the terminal below `sm`. */
interface HelperKey {
  label: string;
  title: string;
  input: string;
  /** The final byte of an arrow key, which changes with the cursor-key mode. */
  arrow?: "A" | "B";
}

const HELPER_KEYS: { left: HelperKey[]; right: HelperKey[] } = {
  left: [
    { label: "ESC", title: "Escape", input: "\x1b" },
    { label: "TAB", title: "Tab", input: "\t" },
    { label: "^C", title: "Send Ctrl+C (SIGINT)", input: "\x03" },
  ],
  right: [
    { label: "↑", title: "Up arrow", input: "\x1b[A", arrow: "A" },
    { label: "↓", title: "Down arrow", input: "\x1b[B", arrow: "B" },
    { label: "↵", title: "Return / Enter", input: "\r" },
  ],
};

function helperKeyClass(key: HelperKey): string {
  if (key.input === "\r") {
    return "rounded bg-blue-600/90 px-2.5 py-1.5 text-[11px] font-semibold text-white active:bg-blue-500";
  }
  if (key.input === "\x03") {
    return "rounded bg-zinc-800 px-2 py-1.5 text-[11px] font-semibold text-rose-300 active:bg-rose-600 active:text-white";
  }
  return `rounded bg-zinc-800 ${key.arrow ? "px-2.5 font-bold" : "px-2 font-semibold"} py-1.5 text-[11px] text-zinc-200 active:bg-blue-600 active:text-white`;
}

/** What the page may do with an open terminal. */
export interface TerminalInput {
  /**
   * Puts text in the terminal as a paste does: through xterm.js's paste, so
   * bracketed paste applies and only its byte count is recorded. Nothing
   * presses Enter (D-069).
   */
  paste: (text: string) => void;
  /**
   * Gives the terminal the focus from a dialog that closed on a key, dropping
   * that key's auto-repeat, as after a paste.
   */
  focus: () => void;
}

export function TerminalView({
  sessionId,
  onStatusChange,
  inputRef,
  className = "",
}: {
  sessionId: string;
  onStatusChange?: (status: SessionStatus) => void;
  /** Set while the terminal is open, for Insert (D-069). */
  inputRef?: MutableRefObject<TerminalInput | null> | undefined;
  /** Sizes the frame; the terminal fills whatever height it is given. */
  className?: string;
}) {
  const hostRef = useRef<HTMLDivElement>(null);
  const inputRefRef = useRef(inputRef);
  useEffect(() => {
    inputRefRef.current = inputRef;
  });
  const statusCallbackRef = useRef(onStatusChange);
  const sendInputRef = useRef<((key: HelperKey) => void) | null>(null);
  const selectionRef = useRef<(() => string) | null>(null);

  useEffect(() => {
    statusCallbackRef.current = onStatusChange;
  });
  // notice is kept in the DOM via aria-live even when null, so screen readers
  // hear the update without a hard page change.
  const [notice, setNotice] = useState<Notice>(null);
  const [status, setStatus] = useState<SessionStatus | null>(null);
  const [isFullscreen, setIsFullscreen] = useState(false);
  const [hasSelection, setHasSelection] = useState(false);
  // Text the agent copied that the browser would not take without a click.
  const [agentCopy, setAgentCopy] = useState<string | null>(null);
  const [copyNote, setCopyNote] = useState<string | null>(null);
  useEffect(() => {
    if (copyNote === null) return;
    const t = setTimeout(() => setCopyNote(null), 2500);
    return () => clearTimeout(t);
  }, [copyNote]);

  // Re-evaluate on a 1-second interval so idle appears without a new frame arriving
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, []);

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    let disposed = false;
    let cleanup = () => {};

    // xterm.js touches the DOM when it loads, so it is imported here, in the
    // browser, rather than at the top of a file the server also renders.
    void Promise.all([
      import("@xterm/xterm"),
      import("@xterm/addon-fit"),
      import("@xterm/addon-web-links"),
    ]).then(([{ Terminal }, { FitAddon }, { WebLinksAddon }]) => {
      if (disposed) return;
      const isMac = /Mac|iPhone|iPad/.test(navigator.userAgent);
      const isCoarse =
        typeof window !== "undefined" && window.matchMedia("(pointer: coarse)").matches;
      const linkHint = isCoarse ? "Tap" : isMac ? "Cmd+click" : "Ctrl+click";
      // OSC 8 links can show one URL and point at another, so those ask
      // first, naming the real target. Plain URLs are what they show.
      // On touch screens (coarse pointer), always confirm before opening.
      const openLink = (ev: MouseEvent, uri: string, ask = false) => {
        const url = safeLink(uri);
        if (!url || !opensLink(ev, isMac, isCoarse)) return;
        if ((ask || isCoarse) && !window.confirm(`Open this link?\n\n${url}`)) return;
        window.open(url, "_blank", "noopener,noreferrer");
      };
      const showLink = (_ev: MouseEvent, uri: string) => {
        host.title = `${linkHint} to open ${uri}`;
      };
      const hideLink = () => {
        host.title = "";
      };
      const term = new Terminal({
        cursorBlink: true,
        fontFamily: 'ui-monospace, "SFMono-Regular", Menlo, Consolas, monospace',
        fontSize: 13,
        scrollback: 10_000,
        theme: { background: "#09090b" },
        // An agent that turns on mouse reporting gets every drag, so there
        // is nothing to copy. Shift+drag (Option+drag on a Mac) selects
        // anyway. On a Mac this gives up Option+drag column selection.
        macOptionClickForcesSelection: true,
        // OSC 8 hyperlinks, which some agents print.
        linkHandler: {
          activate: (ev, uri) => openLink(ev, uri, true),
          hover: showLink,
          leave: hideLink,
          allowNonHttpProtocols: false,
        },
      });
      const fit = new FitAddon();
      term.loadAddon(fit);
      // Plain URLs in the output.
      term.loadAddon(new WebLinksAddon(openLink, { hover: showLink, leave: hideLink }));
      term.open(host);
      fit.fit();

      // Without this, Ctrl+C and Ctrl+V reach the agent as ^C and ^V.
      // Returning false hands paste back to the browser, whose paste event
      // xterm.js already handles.
      // After a paste from the page (Insert), the key that pressed the button
      // may still be held: its auto-repeat must not reach the agent as more
      // Enters. Repeats are dropped until the key goes up or another is pressed.
      let afterPaste = false;
      term.attachCustomKeyEventHandler((ev) => {
        if (afterPaste) {
          if (ev.repeat) return false;
          afterPaste = false;
        }
        const action = clipboardKey(ev, term.hasSelection(), isMac);
        if (action === null) return true;
        if (action === "copy") {
          // Ctrl+Shift+C is no browser copy key (it opens the inspector), so
          // every copy is done here.
          ev.preventDefault();
          if (!term.hasSelection()) return false;
          // Clearing the selection makes the next Ctrl+C interrupt again.
          if (navigator.clipboard && window.isSecureContext) {
            navigator.clipboard.writeText(term.getSelection()).then(
              () => term.clearSelection(),
              () => {},
            );
          } else {
            // Plain http has no clipboard API. The copy event this fires is
            // filled from the selection by xterm.js.
            if (document.execCommand("copy")) term.clearSelection();
          }
        }
        return false;
      });

      // The agent's own copy (Claude Code's, tmux copy mode) arrives as
      // OSC 52. It is written straight away only just after a key or click
      // in this page, as when the user runs the agent's copy command. Any
      // other OSC 52 waits on the Copy button: with set-clipboard or
      // allow-passthrough on in a tmux.conf, or tmux before 3.3, a program
      // that prints one gets it this far (D-043). So does a write the
      // browser refuses. Only the latest copy counts.
      let copySeq = 0;
      const onClipboard = term.parser.registerOscHandler(52, (data) => {
        const text = osc52Text(data);
        if (text === null) return true;
        const seq = ++copySeq;
        if (!navigator.userActivation?.isActive) {
          setAgentCopy(text);
          return true;
        }
        writeClipboard(text).then(
          () => {
            if (seq !== copySeq) return;
            setAgentCopy(null);
            setCopyNote("Copied from the terminal");
          },
          () => {
            if (seq === copySeq) setAgentCopy(text);
          },
        );
        return true;
      });
      const onSelection = term.onSelectionChange(() => setHasSelection(term.hasSelection()));
      selectionRef.current = () => term.getSelection();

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
              statusCallbackRef.current?.(a.status);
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
        sock.onclose = (ev: CloseEvent) => {
          if (ws !== sock || disposed) return;
          // 1008 Policy Violation = signed out; send the user to /login.
          if (ev.code === WS_POLICY_VIOLATION) {
            // Sign-out: a full reload clears in-memory state.
            // eslint-disable-next-line @next/next/no-location-assign-relative-destination
            window.location.assign("/login");
            return;
          }
          setNotice((n) => (n === "exited" ? n : "reconnecting"));
          // Full jitter within the backoff step
          const base = BACKOFF_MS[Math.min(attempt++, BACKOFF_MS.length - 1)] ?? 8000;
          const delay = Math.floor(Math.random() * base) + 1;
          retry = setTimeout(connect, delay);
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

      // Arrows follow the cursor-key mode the agent set, as a real keyboard would.
      sendInputRef.current = (key: HelperKey) => {
        const input =
          key.arrow && term.modes.applicationCursorKeysMode ? `\x1bO${key.arrow}` : key.input;
        send(encodeInput(encoder.encode(input)));
      };

      const input: TerminalInput = {
        paste: (text) => {
          afterPaste = true;
          term.paste(text);
          term.focus();
        },
        focus: () => {
          afterPaste = true;
          term.focus();
        },
      };
      if (inputRefRef.current) inputRefRef.current.current = input;

      let fitRaf: number | undefined;
      const observer = new ResizeObserver(() => {
        if (fitRaf !== undefined) cancelAnimationFrame(fitRaf);
        fitRaf = requestAnimationFrame(() => {
          fitRaf = undefined;
          if (disposed || host.clientWidth === 0 || host.clientHeight === 0) return;
          fit.fit();
          sendSize();
        });
      });
      observer.observe(host);

      connect();

      cleanup = () => {
        if (inputRefRef.current?.current === input) inputRefRef.current.current = null;
        sendInputRef.current = null;
        selectionRef.current = null;
        onClipboard.dispose();
        onSelection.dispose();
        clearTimeout(retry);
        if (fitRaf !== undefined) cancelAnimationFrame(fitRaf);
        observer.disconnect();
        onData.dispose();
        onBinary.dispose();
        const sock = ws;
        ws = null;
        sock?.close();
        term.dispose();
      };
    });

    return () => {
      disposed = true;
      cleanup();
    };
  }, [sessionId]);

  // The selection if there is one, else what the agent last copied.
  const copyFromButton = () => {
    const text = selectionRef.current?.() || agentCopy;
    if (!text) return;
    writeClipboard(text).then(
      () => {
        if (text === agentCopy) setAgentCopy(null);
        setCopyNote("Copied");
      },
      () => setCopyNote("Copy failed"),
    );
  };

  const toggleFullscreen = () => {
    if (!document.fullscreenElement) {
      hostRef.current?.parentElement?.requestFullscreen().catch(() => {});
    } else {
      document.exitFullscreen().catch(() => {});
    }
  };

  useEffect(() => {
    const handler = () => setIsFullscreen(!!document.fullscreenElement);
    document.addEventListener("fullscreenchange", handler);
    return () => document.removeEventListener("fullscreenchange", handler);
  }, []);

  return (
    <div
      className={`flex min-w-0 flex-col overflow-hidden bg-zinc-950 ${
        isFullscreen ? "h-screen" : className
      }`}
    >
      {/* aria-live region: always in the DOM, so assistive tech hears updates */}
      <p
        role="status"
        aria-live="polite"
        className={`border-b border-amber-300/30 bg-amber-100 px-3 py-1.5 text-xs sm:text-sm text-amber-900 dark:bg-amber-950 dark:text-amber-200 transition-all ${
          notice !== null ? "block" : "sr-only"
        }`}
      >
        {notice !== null ? NOTICE_TEXT[notice] : ""}
      </p>

      {status !== null &&
        (() => {
          const act = activity(status.state, status.lastOutputUnixMs, now);
          return (
            <div
              data-testid="terminal-activity-line"
              className="flex items-center gap-2 border-b border-zinc-800 bg-zinc-900/60 px-2.5 py-1 sm:px-3 sm:py-1 font-mono text-[11px] sm:text-xs text-zinc-300"
            >
              {act === "working" && (
                <>
                  <span className="inline-block h-2 w-2 rounded-full bg-emerald-500" />
                  <span>working</span>
                </>
              )}
              {act === "idle" && (
                <>
                  <span className="inline-block h-2 w-2 rounded-full border border-zinc-400 bg-transparent" />
                  <span>idle</span>
                </>
              )}
              {act === "stopped" && (
                <>
                  <span className="inline-block text-xs font-bold text-zinc-500">×</span>
                  <span>stopped</span>
                </>
              )}
            </div>
          );
        })()}

      <div ref={hostRef} className="min-h-0 w-full flex-1 p-1.5 sm:p-2" />

      {/* Keys a phone keyboard lacks (below sm). A tap keeps focus in the terminal. */}
      <div className="flex sm:hidden items-center justify-between border-t border-zinc-800/80 bg-zinc-900/90 px-2 py-1 font-mono text-[11px] text-zinc-300">
        {[HELPER_KEYS.left, HELPER_KEYS.right].map((group) => (
          <div key={group[0]?.label} className="flex items-center gap-1.5">
            {group.map((key) => (
              <button
                key={key.label}
                type="button"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => sendInputRef.current?.(key)}
                className={helperKeyClass(key)}
                title={key.title}
              >
                {key.label}
              </button>
            ))}
          </div>
        ))}
      </div>

      {status !== null && (
        <div className="flex items-center justify-between border-t border-zinc-800 px-2.5 py-1 sm:px-3 sm:py-1">
          <div className="flex items-center gap-2 min-w-0">
            <ActivityDot status={status} />
            <p className="font-mono text-[10px] xs:text-[11px] sm:text-xs text-zinc-400 truncate max-w-[200px] xs:max-w-[300px] sm:max-w-none">
              {status.state.replace(/^STATE_/, "").toLowerCase()}
              {status.lastOutputUnixMs === 0
                ? " · no output yet"
                : ` · last output ${new Date(status.lastOutputUnixMs).toLocaleTimeString()}`}
            </p>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <span
              role="status"
              aria-live="polite"
              className="font-mono text-[11px] text-emerald-400"
            >
              {copyNote ?? ""}
            </span>
            <button
              type="button"
              data-testid="terminal-copy-button"
              onMouseDown={(e) => e.preventDefault()}
              onClick={copyFromButton}
              disabled={!hasSelection && agentCopy === null}
              title={
                hasSelection
                  ? "Copy the selection"
                  : agentCopy !== null
                    ? `Copy what the terminal sent: ${copyPreview(agentCopy)}`
                    : "Select text to copy it"
              }
              className={`rounded px-2 py-0.5 font-mono text-[11px] font-semibold transition-colors disabled:cursor-default disabled:text-zinc-600 ${
                agentCopy !== null && !hasSelection
                  ? "bg-blue-600/90 text-white hover:bg-blue-500"
                  : "text-zinc-400 hover:text-zinc-200"
              }`}
            >
              {agentCopy !== null && !hasSelection ? "Copy agent's text" : "Copy"}
            </button>
            <button
              type="button"
              onClick={toggleFullscreen}
              title={isFullscreen ? "Exit fullscreen" : "Fullscreen"}
              className="text-zinc-500 hover:text-zinc-300 transition-colors p-1 shrink-0"
            >
              {isFullscreen ? (
                <svg
                  width="14"
                  height="14"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2"
                >
                  <polyline points="8 3 3 3 3 8" />
                  <line x1="3" y1="3" x2="10" y2="10" />
                  <polyline points="16 3 21 3 21 8" />
                  <line x1="21" y1="3" x2="14" y2="10" />
                  <polyline points="8 21 3 21 3 16" />
                  <line x1="3" y1="21" x2="10" y2="14" />
                  <polyline points="16 21 21 21 21 16" />
                  <line x1="21" y1="21" x2="14" y2="14" />
                </svg>
              ) : (
                <svg
                  width="14"
                  height="14"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2"
                >
                  <polyline points="15 3 21 3 21 9" />
                  <line x1="21" y1="3" x2="14" y2="10" />
                  <polyline points="9 21 3 21 3 15" />
                  <line x1="3" y1="21" x2="10" y2="14" />
                </svg>
              )}
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
