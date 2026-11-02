"use client";

import { useState } from "react";
import type { TerminalRequest, TerminalSession } from "@ro/api-client";
import { Button, House } from "@ro/ui";

import { commandErrorText } from "@/lib/terminal-commands";
import { tabLabel } from "./agent-tab-strip";

interface HomeEndBannerProps {
  /** The Home agent's end requests waiting for the owner (state awaiting_owner). */
  requests: TerminalRequest[];
  sessions: TerminalSession[];
  /** Allows (End it) or denies (Keep); throws what the control plane answered. */
  onAnswer: (request: TerminalRequest, allow: boolean) => Promise<void>;
}

/**
 * Over the workspace, while the Home agent waits for an answer (D-046):
 * "Home wants to end Codex · website: '<reason>'", with End it and Keep.
 * The control plane gives up after 5 minutes, and nothing ends then.
 */
export function HomeEndBanner({ requests, sessions, onAnswer }: HomeEndBannerProps) {
  if (requests.length === 0) return null;
  return (
    <div className="flex shrink-0 flex-col gap-2">
      {requests.map((r) => (
        <EndRequest
          key={r.id}
          request={r}
          session={sessions.find((s) => s.id === r.session_id) ?? null}
          onAnswer={onAnswer}
        />
      ))}
    </div>
  );
}

function EndRequest({
  request,
  session,
  onAnswer,
}: {
  request: TerminalRequest;
  session: TerminalSession | null;
  onAnswer: HomeEndBannerProps["onAnswer"];
}) {
  const [sending, setSending] = useState<"allow" | "deny" | null>(null);
  const [error, setError] = useState<string | null>(null);
  const target = session
    ? tabLabel({
        agentType: session.agent_type,
        directory: session.workspace_dir,
        slot: session.slot,
      })
    : "an agent";

  const answer = async (allow: boolean) => {
    setSending(allow ? "allow" : "deny");
    setError(null);
    try {
      await onAnswer(request, allow);
    } catch (err) {
      setError(commandErrorText(err));
      setSending(null);
    }
  };

  return (
    <div
      role="alert"
      data-testid="home-end-request"
      data-request-id={request.id}
      className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-violet-200 bg-violet-50 px-3 py-2 text-xs text-violet-950 dark:border-violet-900/60 dark:bg-violet-950/40 dark:text-violet-100"
    >
      <House aria-hidden="true" className="h-4 w-4 shrink-0 text-violet-600 dark:text-violet-300" />
      <div className="min-w-0 flex-1 basis-60">
        <p className="font-semibold">
          Home wants to end <span data-testid="home-end-target">{target}</span>
        </p>
        {request.end_reason && (
          <p data-testid="home-end-reason" className="mt-0.5 break-words">
            &ldquo;{request.end_reason}&rdquo;
          </p>
        )}
        {error && (
          <p data-testid="home-end-error" className="mt-1 text-rose-700 dark:text-rose-300">
            {error}
          </p>
        )}
      </div>
      <div className="flex shrink-0 gap-2">
        <Button
          type="button"
          size="sm"
          variant="destructive"
          data-testid="home-end-allow"
          disabled={sending !== null}
          onClick={() => answer(true)}
        >
          {sending === "allow" ? "Ending…" : "End it"}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="outline"
          data-testid="home-end-deny"
          disabled={sending !== null}
          onClick={() => answer(false)}
        >
          {sending === "deny" ? "Keeping…" : "Keep"}
        </Button>
      </div>
    </div>
  );
}
