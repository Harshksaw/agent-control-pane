"use client";

import { useState } from "react";
import { ApiError, type ApprovalChoice, type ApprovalRequest, type Run } from "@ro/api-client";
import { Button, Check, Clock, X, cn } from "@ro/ui";

import { api } from "@/lib/api";
import { approvalAnswer, countdown } from "@/lib/run-review";

const ANSWER_TONE: Record<string, string> = {
  "Allowed once": "text-emerald-700 dark:text-emerald-400",
  Denied: "text-red-700 dark:text-red-400",
};

type Sent = { decision: ApprovalChoice; delivered: boolean } | { error: string };

function Waiting({
  approval,
  nowMs,
  onAnswered,
}: {
  approval: ApprovalRequest;
  nowMs: number;
  onAnswered: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState<Sent | null>(null);
  const left = countdown(approval.expires_at, nowMs);

  const decide = async (decision: ApprovalChoice) => {
    setBusy(true);
    try {
      const r = await api.decideApproval(approval.id, decision);
      setSent({ decision: r.decision, delivered: r.delivered });
    } catch (err) {
      const code = err instanceof ApiError ? err.problem?.code : undefined;
      setSent({
        error:
          code === "not_pending"
            ? "It was already answered, expired, or its run ended."
            : code === "already_decided"
              ? "A different answer was already sent."
              : "Your answer could not be sent. Try again.",
      });
    } finally {
      setBusy(false);
      onAnswered();
    }
  };

  if (sent && "decision" in sent) {
    return (
      <p data-testid="approval-sent" className="mt-2 text-sm text-zinc-700 dark:text-zinc-300">
        You answered {sent.decision === "deny" ? "Deny" : "Allow once"}.{" "}
        {sent.delivered
          ? "Waiting for the worker to apply it."
          : "The worker isn't connected; your answer is kept and sent when it is."}
      </p>
    );
  }
  return (
    <div className="mt-2 flex flex-wrap items-center gap-2">
      <Button
        size="sm"
        data-testid="approval-allow"
        disabled={busy || left === null}
        onClick={() => decide("allow_once")}
      >
        <Check aria-hidden />
        Allow once
      </Button>
      <Button
        size="sm"
        variant="secondary"
        data-testid="approval-deny"
        disabled={busy || left === null}
        onClick={() => decide("deny")}
      >
        <X aria-hidden />
        Deny
      </Button>
      <span
        data-testid="approval-countdown"
        className="inline-flex items-center gap-1 text-xs tabular-nums text-zinc-600 dark:text-zinc-400"
      >
        <Clock aria-hidden className="size-3.5" />
        {left ? `Expires in ${left}` : "Expired; waiting for the worker to close it"}
      </span>
      {sent && "error" in sent && (
        <p
          role="alert"
          data-testid="approval-error"
          className="w-full text-sm text-red-700 dark:text-red-400"
        >
          {sent.error}
        </p>
      )}
    </div>
  );
}

/** §4.5: what it asked permission for, the answer, and who gave it. */
export function ApprovalsSection({
  run,
  tooLate,
  nowMs,
  onAnswered,
}: {
  run: Run;
  tooLate: Set<string>;
  nowMs: number;
  onAnswered: () => void;
}) {
  const approvals = run.approvals ?? [];
  const waiting = approvals.filter((a) => a.outcome === null).length;
  return (
    <section aria-labelledby="run-asked-h" data-testid="run-asked">
      <h2 id="run-asked-h" className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
        What it asked permission for
        {waiting > 0 && (
          <span className="ml-2 rounded-full border border-amber-300 bg-amber-50 px-2 py-0.5 text-xs font-medium text-amber-900 dark:border-amber-800 dark:bg-amber-950/50 dark:text-amber-200">
            {waiting} waiting
          </span>
        )}
      </h2>
      {approvals.length === 0 ? (
        <p data-testid="approvals-none" className="mt-2 text-sm text-zinc-600 dark:text-zinc-400">
          Nothing: it asked for no permission.
        </p>
      ) : (
        <ul className="mt-2 divide-y divide-zinc-200 dark:divide-zinc-800">
          {approvals.map((a) => {
            const answer = approvalAnswer(a, tooLate);
            return (
              <li
                key={a.id}
                data-testid="approval"
                data-approval-id={a.id}
                data-state={answer.word ? "answered" : "waiting"}
                className="py-2.5"
              >
                <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
                  <p className="min-w-0 break-all font-mono text-sm text-zinc-900 dark:text-zinc-100">
                    {a.title || "A tool call"}
                  </p>
                  <p
                    data-testid="approval-answer"
                    className={cn(
                      "text-sm font-medium",
                      answer.word ? ANSWER_TONE[answer.word] : "text-amber-800 dark:text-amber-300",
                    )}
                  >
                    {answer.word ?? "Waiting for you"}
                    {answer.by && (
                      <span className="font-normal text-zinc-600 dark:text-zinc-400">
                        {" "}
                        · by {answer.by}
                      </span>
                    )}
                  </p>
                </div>
                <p className="mt-0.5 text-xs text-zinc-600 dark:text-zinc-400">
                  {a.kind}
                  {a.paths.length > 0 && (
                    <>
                      {" · "}
                      <span className="break-all font-mono">{a.paths.join(", ")}</span>
                    </>
                  )}
                </p>
                {answer.tooLate && (
                  <p className="mt-0.5 text-xs text-zinc-600 dark:text-zinc-400">
                    Your answer reached the worker after the request had expired; it changed
                    nothing.
                  </p>
                )}
                {answer.word === null && (
                  <Waiting approval={a} nowMs={nowMs} onAnswered={onAnswered} />
                )}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
