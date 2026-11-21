"use client";

import type { MutableRefObject, ReactNode } from "react";
import type { TerminalRequest, Worker } from "@ro/api-client";
import { Button, LoaderCircle, Play, TriangleAlert, X, cn } from "@ro/ui";

import { folderName } from "@/lib/agent-folders";
import type { AgentTab } from "@/lib/agent-tabs";
import { formatAgentLabel, homeLabel } from "@/lib/agents";
import { formatEndReason } from "@/lib/status";
import { formatTimeAgo } from "@/lib/time";
import { NO_ANSWER_TEXT, describeRequest, refusalText } from "@/lib/terminal-commands";
import type { SessionStatus } from "@/lib/terminal-wire";
import { type TerminalInput, TerminalView } from "../terminal/terminal-view";

/** An agent that ended this soon after starting may need signing in (§4.10). */
const QUICK_EXIT_MS = 15_000;

interface AgentPanelProps {
  worker: Worker;
  /** The selected tab; null when the worker has no session at all. */
  tab: AgentTab | null;
  panelId: string;
  inFocus: boolean;
  /** Why no command can be sent (offline, an old worker), or null. */
  blocked: string | null;
  /** For an ended tab: why it cannot start again, or null. */
  startAgainBlocked: string | null;
  /** A Start again the control plane refused, shown until dismissed. */
  actionError: string | null;
  onStatus: (sessionId: string, status: SessionStatus) => void;
  onAdd: () => void;
  onStartAgain: () => void;
  onChoose: () => void;
  onRetry: () => void;
  onDismiss: (requestId: string) => void;
  onClose: () => void;
  onDismissError: () => void;
  /** Set while the selected tab's terminal is open, for Insert (D-069). */
  terminalInput?: MutableRefObject<TerminalInput | null> | undefined;
}

const card =
  "rounded-xl border border-dashed border-zinc-300 bg-white p-8 text-center sm:p-10 dark:border-zinc-800 dark:bg-zinc-900";

function Banner({
  tone,
  testId,
  icon,
  title,
  detail,
  onDismiss,
}: {
  tone: "info" | "warning";
  testId: string;
  icon: ReactNode;
  title: string;
  detail?: string;
  onDismiss?: () => void;
}) {
  return (
    <div
      data-testid={testId}
      role={tone === "warning" ? "alert" : "status"}
      className={cn(
        "flex shrink-0 items-start gap-2 rounded-lg border px-3 py-2 text-xs",
        tone === "warning"
          ? "border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-200"
          : "border-blue-200 bg-blue-50 text-blue-900 dark:border-blue-900/60 dark:bg-blue-950/40 dark:text-blue-200",
      )}
    >
      <span className="mt-0.5 shrink-0 [&_svg]:h-3.5 [&_svg]:w-3.5">{icon}</span>
      <div className="min-w-0 flex-1">
        <p className="font-semibold">{title}</p>
        {detail && (
          <p data-testid={`${testId}-detail`} className="mt-0.5 break-words font-mono text-[11px]">
            {detail}
          </p>
        )}
      </div>
      {onDismiss && (
        <button
          type="button"
          data-testid={`${testId}-dismiss`}
          aria-label="Dismiss"
          onClick={onDismiss}
          className="shrink-0 rounded p-0.5 opacity-70 transition-opacity hover:opacity-100"
        >
          <X className="h-3.5 w-3.5" />
        </button>
      )}
    </div>
  );
}

function failedWords(tab: AgentTab, failed: { request: TerminalRequest; lost: boolean }) {
  return {
    title: failed.lost
      ? "No answer from the machine"
      : describeRequest(failed.request, tab.session).failed,
    detail: failed.lost ? NO_ANSWER_TEXT : refusalText(failed.request),
  };
}

/**
 * Under the tabs: the selected agent's terminal, or what its tab is waiting
 * for. Pending and refused requests show here, over the terminal, with the
 * worker's own words (§4.9).
 */
export function AgentPanel({
  worker,
  tab,
  panelId,
  inFocus,
  blocked,
  startAgainBlocked,
  actionError,
  onStatus,
  onAdd,
  onStartAgain,
  onChoose,
  onRetry,
  onDismiss,
  onClose,
  onDismissError,
  terminalInput,
}: AgentPanelProps) {
  const session = tab?.session ?? null;
  const live = tab?.state === "live" && session !== null;
  const isNew = tab !== null && tab.session === null;

  let body: ReactNode;
  if (worker.status !== "online") {
    body = (
      <div
        data-testid="offline-panel"
        className="min-w-0 rounded-xl border border-zinc-200 bg-white p-8 text-center shadow-sm dark:border-zinc-800 dark:bg-zinc-900"
      >
        <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-zinc-100 text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400">
          <span className="h-3 w-3 rounded-full bg-zinc-400" />
        </div>
        <h3 className="mt-4 text-base font-semibold text-zinc-900 dark:text-zinc-100">
          Worker is Offline
        </h3>
        <p className="mt-1 font-mono text-xs text-zinc-400">
          {worker.session?.last_heartbeat_at
            ? `Last seen ${formatTimeAgo(new Date(worker.session.last_heartbeat_at).getTime())}`
            : "Never connected"}
          {worker.session?.end_reason && ` · ${formatEndReason(worker.session.end_reason)}`}
        </p>
        <p className="mx-auto mt-4 max-w-md text-sm text-zinc-600 dark:text-zinc-300">
          The agent keeps running in tmux on the machine; this reconnects by itself when the worker
          comes back online.
        </p>
      </div>
    );
  } else if (live) {
    body = (
      <TerminalView
        key={session.id}
        sessionId={session.id}
        onStatusChange={(status) => onStatus(session.id, status)}
        inputRef={terminalInput}
        className={
          inFocus ? "flex-1" : "flex-1 rounded-xl border border-zinc-200 dark:border-zinc-800"
        }
      />
    );
  } else if (tab === null) {
    body = (
      <div className={card} data-testid="no-session-state">
        <p className="text-sm font-medium text-zinc-800 dark:text-zinc-200">
          No agent session is running on this machine.
        </p>
        {blocked === null && (
          <Button type="button" size="sm" className="mt-4" onClick={onAdd}>
            Start an agent
          </Button>
        )}
      </div>
    );
  } else if (tab.state === "pending" && tab.pending) {
    body = (
      <div className={card} data-testid="agent-starting">
        <LoaderCircle aria-hidden="true" className="mx-auto h-5 w-5 animate-spin text-blue-500" />
        <p role="status" className="mt-3 text-sm font-medium text-zinc-800 dark:text-zinc-200">
          {describeRequest(tab.pending, session).pending}
        </p>
        <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
          Its terminal opens here once the machine reports it running.
        </p>
      </div>
    );
  } else if (isNew && tab.failed) {
    const { title, detail } = failedWords(tab, tab.failed);
    body = (
      <div
        data-testid="agent-refusal"
        role="alert"
        className="rounded-xl border border-amber-200 bg-amber-50 p-6 dark:border-amber-900/60 dark:bg-amber-950/30"
      >
        <p className="flex items-center gap-2 text-sm font-semibold text-amber-900 dark:text-amber-200">
          <TriangleAlert aria-hidden="true" className="h-4 w-4 shrink-0" />
          {title}
        </p>
        <p
          data-testid="agent-refusal-detail"
          className="mt-2 break-words font-mono text-xs text-amber-900/90 dark:text-amber-200/90"
        >
          {detail}
        </p>
        {tab.directory && (
          <p className="mt-2 text-xs text-amber-900/70 dark:text-amber-200/70">
            Asked for {formatAgentLabel(tab.agentType)} in{" "}
            <span className="break-all font-mono">{tab.directory}</span>.
          </p>
        )}
        <div className="mt-4 flex flex-wrap gap-2">
          <Button
            type="button"
            size="sm"
            data-testid="agent-retry"
            onClick={onRetry}
            disabled={blocked !== null}
          >
            Try again
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            data-testid="agent-refusal-close"
            onClick={onClose}
          >
            Dismiss
          </Button>
        </div>
      </div>
    );
  } else if (session !== null) {
    // An ended agent: the main tab offers to start it again (§4.9), an
    // extra tab whose agent exited by itself offers Start again (§4.10), and
    // so does the Home tab, always in the projects root (D-046).
    const home = tab.slot === "home";
    const agent = home ? homeLabel(session.agent_type) : formatAgentLabel(session.agent_type);
    const folder = home ? "" : folderName(session.workspace_dir);
    const endedMs = session.ended_at ? Date.parse(session.ended_at) : NaN;
    const quick = endedMs - Date.parse(session.started_at) < QUICK_EXIT_MS;
    const isMain = tab.slot === "main";
    body = (
      <div className={card} data-testid={isMain ? "main-empty-state" : "exited-state"}>
        <p className="text-sm font-medium text-zinc-800 dark:text-zinc-200">
          {blocked !== null && isMain
            ? "No agent session is running on this machine."
            : isMain
              ? "No agent is running in the main tab."
              : `${agent} has ended.`}
        </p>
        <p className="mt-1 font-mono text-xs text-zinc-400">
          {agent}
          {folder && ` in ${folder}`} ended{" "}
          {Number.isFinite(endedMs) ? formatTimeAgo(endedMs) : "recently"}.
        </p>
        {quick && (
          <p className="mx-auto mt-2 max-w-md text-xs text-zinc-500 dark:text-zinc-400">
            It ended within seconds of starting. If it needs signing in, run it once in a terminal
            on the machine.
          </p>
        )}
        {blocked === null ? (
          <>
            <div className="mt-4 flex flex-wrap justify-center gap-2">
              <Button
                type="button"
                size="sm"
                data-testid="start-again-button"
                disabled={startAgainBlocked !== null}
                onClick={onStartAgain}
              >
                <Play aria-hidden="true" />
                {isMain ? `Start ${agent}${folder ? ` in ${folder}` : ""}` : "Start again"}
              </Button>
              {!home && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  data-testid="choose-agent-button"
                  onClick={onChoose}
                >
                  Choose agent and folder…
                </Button>
              )}
              {!isMain && (
                <Button type="button" size="sm" variant="ghost" onClick={onClose}>
                  Close tab
                </Button>
              )}
            </div>
            {startAgainBlocked && (
              <p
                data-testid="start-again-reason"
                className="mt-2 text-xs text-zinc-500 dark:text-zinc-400"
              >
                {startAgainBlocked}
              </p>
            )}
          </>
        ) : (
          <p className="mt-3 text-xs text-zinc-500 dark:text-zinc-400">{blocked}.</p>
        )}
      </div>
    );
  }

  return (
    <div
      id={panelId}
      role="tabpanel"
      aria-label={
        tab
          ? `${tab.slot === "home" ? homeLabel(tab.agentType) : formatAgentLabel(tab.agentType)} terminal`
          : "Terminal"
      }
      data-testid="agent-panel"
      data-state={worker.status !== "online" ? "offline" : (tab?.state ?? "none")}
      data-session-id={live ? session.id : undefined}
      className={cn("flex min-h-0 min-w-0 flex-1 flex-col", inFocus ? "" : "gap-2")}
    >
      {worker.status === "online" && tab && !isNew && (
        <>
          {tab.pending && tab.state === "live" && (
            <Banner
              tone="info"
              testId="agent-pending"
              icon={<LoaderCircle className="animate-spin" />}
              title={describeRequest(tab.pending, session).pending}
            />
          )}
          {tab.failed && (
            <Banner
              tone="warning"
              testId="agent-refusal"
              icon={<TriangleAlert />}
              {...failedWords(tab, tab.failed)}
              onDismiss={() => tab.failed && onDismiss(tab.failed.request.id)}
            />
          )}
        </>
      )}
      {actionError && worker.status === "online" && (
        <Banner
          tone="warning"
          testId="agent-action-error"
          icon={<TriangleAlert />}
          title="Not sent"
          detail={actionError}
          onDismiss={onDismissError}
        />
      )}
      {body}
    </div>
  );
}
