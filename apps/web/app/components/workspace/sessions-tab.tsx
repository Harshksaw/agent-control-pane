"use client";

import { useState } from "react";
import type { TerminalRequest, TerminalSession, Worker } from "@ro/api-client";

import { folderName } from "@/lib/agent-folders";
import { latestInSlot, startAgainBlock } from "@/lib/agent-tabs";
import { formatAgentLabel, homeLabel } from "@/lib/agents";
import { formatDuration } from "@/lib/status";
import { formatTimeAgo, formatWhen, parseTime } from "@/lib/time";
import { commandErrorText } from "@/lib/terminal-commands";

interface SessionsTabProps {
  worker: Worker;
  sessions: TerminalSession[];
  /** Requests in view: pending or refused, the page's own included. */
  requests: TerminalRequest[];
  /** Shows a live session's tab. */
  onOpen: (session: TerminalSession) => void;
  /** Starts an ended session again in its tab; throws what went wrong. */
  onStartAgain: (session: TerminalSession) => Promise<void>;
}

const startedAt = (s: TerminalSession) => formatWhen(parseTime(s.started_at));

function Running() {
  return (
    <span className="inline-flex items-center gap-1.5 font-medium text-emerald-600 dark:text-emerald-400">
      <span className="h-1.5 w-1.5 motion-safe:animate-pulse rounded-full bg-emerald-500" />
      running
    </span>
  );
}

const linkButton =
  "font-sans text-xs font-semibold text-blue-600 transition-colors hover:text-blue-700 disabled:cursor-not-allowed disabled:text-zinc-400 dark:text-blue-400 dark:hover:text-blue-300 dark:disabled:text-zinc-600";

/**
 * Every terminal session, live and ended, newest first (§5.2). A live one
 * opens its tab; a tab's last ended one can start again there (§4.9).
 */
export function SessionsTab({
  worker,
  sessions,
  requests,
  onOpen,
  onStartAgain,
}: SessionsTabProps) {
  const [sending, setSending] = useState<string | null>(null);
  const [errors, setErrors] = useState<Record<string, string>>({});

  const startAgain = async (s: TerminalSession) => {
    setSending(s.id);
    setErrors((e) => ({ ...e, [s.id]: "" }));
    try {
      await onStartAgain(s);
    } catch (err) {
      setErrors((e) => ({ ...e, [s.id]: commandErrorText(err, worker.max_terminal_sessions) }));
    } finally {
      setSending(null);
    }
  };

  // Only a tab's latest session can start again, and only while nothing runs there.
  const action = (s: TerminalSession) => {
    if (s.status === "running") {
      return (
        <button type="button" onClick={() => onOpen(s)} className={linkButton}>
          Open →
        </button>
      );
    }
    if (latestInSlot(sessions, s.tmux_name)?.id !== s.id) {
      return <span className="text-zinc-300 dark:text-zinc-700">—</span>;
    }
    const blocked = startAgainBlock(s, worker, sessions, requests);
    return (
      <button
        type="button"
        data-testid="session-start-again"
        disabled={blocked !== null || sending === s.id}
        title={blocked ?? `Start ${formatAgentLabel(s.agent_type)} again in its folder`}
        onClick={() => startAgain(s)}
        className={linkButton}
      >
        {sending === s.id ? "Starting…" : "Start again"}
      </button>
    );
  };

  const folder = (s: TerminalSession) => (
    <span title={s.workspace_dir || undefined}>{folderName(s.workspace_dir) || "—"}</span>
  );

  const error = (s: TerminalSession) =>
    errors[s.id] ? (
      <p role="alert" className="mt-1 font-sans text-[11px] text-rose-600 dark:text-rose-400">
        {errors[s.id]}
      </p>
    ) : null;

  return (
    <div
      data-testid="sessions-tab-content"
      className="overflow-hidden rounded-xl border border-zinc-200 bg-white shadow-sm dark:border-zinc-800 dark:bg-zinc-900"
    >
      <div className="flex items-center justify-between border-b border-zinc-100 p-3.5 sm:p-4 dark:border-zinc-800">
        <h3 className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
          Terminal Sessions
        </h3>
        <span className="font-mono text-xs text-zinc-400">{sessions.length} total</span>
      </div>
      {sessions.length === 0 ? (
        <div className="p-8 text-center text-sm text-zinc-400">
          No terminal sessions recorded yet.
        </div>
      ) : (
        <>
          {/* Cards below sm */}
          <div className="divide-y divide-zinc-100 font-mono sm:hidden dark:divide-zinc-800">
            {sessions.map((s) => (
              <div
                key={s.id}
                data-testid="session-row"
                data-session-id={s.id}
                className="space-y-2 p-3.5"
              >
                <div className="flex items-center justify-between gap-3 text-xs">
                  <span className="min-w-0 truncate font-sans font-semibold text-zinc-900 dark:text-zinc-100">
                    {s.slot === "home" ? homeLabel(s.agent_type) : formatAgentLabel(s.agent_type)}
                    <span className="font-normal text-zinc-500 dark:text-zinc-400">
                      {" "}
                      · {folder(s)}
                    </span>
                  </span>
                  {s.status === "running" ? (
                    <Running />
                  ) : (
                    <span className="shrink-0 text-[11px] text-zinc-400">
                      exited {s.ended_at ? formatTimeAgo(new Date(s.ended_at).getTime()) : ""}
                    </span>
                  )}
                </div>
                <div className="flex items-center justify-between text-[11px] text-zinc-500 dark:text-zinc-400">
                  <span className="font-medium text-zinc-700 dark:text-zinc-300">
                    {s.tmux_name}
                  </span>
                  <span>
                    {formatDuration(
                      new Date(s.started_at).getTime(),
                      s.ended_at ? new Date(s.ended_at).getTime() : undefined,
                    )}
                  </span>
                </div>
                <div className="flex items-center justify-between pt-0.5 text-[11px] text-zinc-400">
                  <span>Started {startedAt(s)}</span>
                  {action(s)}
                </div>
                {error(s)}
              </div>
            ))}
          </div>

          {/* Table from sm */}
          <div className="hidden overflow-x-auto sm:block">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-zinc-100 bg-zinc-50 text-xs font-medium text-zinc-600 dark:border-zinc-800 dark:bg-zinc-800/50 dark:text-zinc-300">
                <tr>
                  <th className="px-4 py-3">Agent</th>
                  <th className="px-4 py-3">Folder</th>
                  <th className="px-4 py-3">Tmux Name</th>
                  <th className="px-4 py-3">Started</th>
                  <th className="px-4 py-3">Status / Ended</th>
                  <th className="px-4 py-3">Duration</th>
                  <th className="px-4 py-3 text-right">Action</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-100 font-mono dark:divide-zinc-800">
                {sessions.map((s) => (
                  <tr
                    key={s.id}
                    data-testid="session-row"
                    data-session-id={s.id}
                    className="hover:bg-zinc-50/50 dark:hover:bg-zinc-800/30"
                  >
                    <td className="px-4 py-3 font-sans font-medium text-zinc-900 dark:text-zinc-100">
                      {s.slot === "home" ? homeLabel(s.agent_type) : formatAgentLabel(s.agent_type)}
                    </td>
                    <td className="px-4 py-3 text-zinc-600 dark:text-zinc-300">{folder(s)}</td>
                    <td className="px-4 py-3 text-zinc-500">{s.tmux_name}</td>
                    <td className="px-4 py-3 text-zinc-500">{startedAt(s)}</td>
                    <td className="px-4 py-3">
                      {s.status === "running" ? (
                        <Running />
                      ) : (
                        <span className="text-zinc-400">
                          exited {s.ended_at ? formatTimeAgo(new Date(s.ended_at).getTime()) : ""}
                        </span>
                      )}
                    </td>
                    <td className="px-4 py-3 text-zinc-500">
                      {formatDuration(
                        new Date(s.started_at).getTime(),
                        s.ended_at ? new Date(s.ended_at).getTime() : undefined,
                      )}
                    </td>
                    <td className="px-4 py-3 text-right font-sans">
                      {action(s)}
                      {error(s)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </div>
  );
}
