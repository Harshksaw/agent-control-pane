"use client";

import Link from "next/link";
import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, type ApprovalChoice, type PendingApproval } from "@ro/api-client";
import { Ban, Check, Clock } from "@ro/ui";

import { api } from "@/lib/api";
import {
  INBOX_POLL_MS,
  answeredText,
  badgeText,
  firstLine,
  pruneAnswered,
  timeLeft,
  waiting,
} from "@/lib/approvals-inbox";

/**
 * The approvals inbox (Run UI design §5, plan B4): a header button with the
 * count of approvals waiting across the owner's runs, opening a panel where
 * each is allowed once or denied. Reads the list every 5 s while the tab is
 * visible. Hidden while nothing waits and the panel is closed.
 */
export function ApprovalsInbox() {
  const [list, setList] = useState<PendingApproval[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [answered, setAnswered] = useState<Map<string, ApprovalChoice>>(new Map());
  const [notes, setNotes] = useState<Map<string, string>>(new Map());
  const [busy, setBusy] = useState<string | null>(null);
  const [open, setOpen] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  const rootRef = useRef<HTMLDivElement>(null);
  const stopped = useRef(false);

  const refresh = useCallback(async () => {
    if (stopped.current) return;
    try {
      const page = await api.listPendingApprovals();
      setList(page.approvals);
      setHasMore(page.has_more);
      setAnswered((prev) => pruneAnswered(page.approvals, prev));
      setNotes((prev) => {
        const listed = new Set(page.approvals.map((a) => a.id));
        return new Map([...prev].filter(([id]) => listed.has(id)));
      });
    } catch (e) {
      // Signed out: stop asking. Anything else: keep the last list and try
      // again at the next tick.
      if (e instanceof ApiError && e.status === 401) stopped.current = true;
    }
  }, []);

  useEffect(() => {
    const kick = setTimeout(() => void refresh(), 0);
    const tick = setInterval(() => {
      if (document.visibilityState === "visible") void refresh();
    }, INBOX_POLL_MS);
    const onVisible = () => {
      if (document.visibilityState === "visible") void refresh();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      clearTimeout(kick);
      clearInterval(tick);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [refresh]);

  // The countdowns tick once a second, only while the panel is open.
  useEffect(() => {
    if (!open) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setOpen(false);
    };
    const onDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) setOpen(false);
    };
    window.addEventListener("keydown", onKey);
    document.addEventListener("mousedown", onDown);
    return () => {
      window.removeEventListener("keydown", onKey);
      document.removeEventListener("mousedown", onDown);
    };
  }, [open]);

  const decide = async (a: PendingApproval, choice: ApprovalChoice) => {
    setBusy(a.id);
    try {
      const res = await api.decideApproval(a.id, choice);
      setAnswered((prev) => new Map(prev).set(a.id, choice));
      setNotes((prev) => new Map(prev).set(a.id, answeredText(choice, res.delivered)));
    } catch (e) {
      const detail =
        e instanceof ApiError
          ? (e.problem?.detail ?? e.message)
          : "The answer could not be sent. Try again.";
      setNotes((prev) => new Map(prev).set(a.id, detail));
      void refresh();
    } finally {
      setBusy(null);
    }
  };

  const rows = waiting(list, answered);
  const shown = list.filter((a) => !answered.has(a.id) || notes.has(a.id));
  const count = rows.length;
  if (count === 0 && !open) return null;

  const label = count === 1 ? "1 approval waiting" : `${count} approvals waiting`;

  return (
    <div className="relative shrink-0" ref={rootRef}>
      <button
        type="button"
        data-testid="approvals-inbox-button"
        aria-label={label}
        aria-expanded={open}
        aria-haspopup="dialog"
        onClick={() => {
          setNow(Date.now());
          setOpen((v) => !v);
        }}
        className="inline-flex items-center gap-1 rounded-lg bg-amber-100 px-2 py-1.5 text-xs font-semibold text-amber-900 transition-colors hover:bg-amber-200 dark:bg-amber-900/40 dark:text-amber-200 dark:hover:bg-amber-900/60"
      >
        <Clock className="h-3.5 w-3.5" aria-hidden />
        <span data-testid="approvals-inbox-count">{badgeText(count) || "0"}</span>
        <span className="hidden sm:inline">{count === 1 ? "approval" : "approvals"}</span>
      </button>

      {open && (
        <div
          role="dialog"
          aria-label="Approvals waiting"
          data-testid="approvals-inbox-panel"
          className="fixed inset-x-2 top-14 z-50 rounded-xl border border-zinc-200 bg-white p-2 shadow-lg sm:absolute sm:inset-x-auto sm:right-0 sm:top-auto sm:mt-1.5 sm:w-96 dark:border-zinc-800 dark:bg-zinc-900"
        >
          <p className="px-1.5 pb-1.5 text-xs font-medium text-zinc-500 dark:text-zinc-400">
            {label}
          </p>
          {shown.length === 0 ? (
            <p
              data-testid="approvals-inbox-empty"
              className="px-1.5 py-3 text-sm text-zinc-600 dark:text-zinc-300"
            >
              Nothing is waiting for you.
            </p>
          ) : (
            <ul className="max-h-[60vh] space-y-1.5 overflow-y-auto">
              {shown.map((a) => {
                const note = notes.get(a.id);
                const done = answered.has(a.id);
                const left = timeLeft(a.expires_at, now);
                return (
                  <li
                    key={a.id}
                    data-testid="approvals-inbox-item"
                    data-approval-id={a.id}
                    className="rounded-lg border border-zinc-100 p-2 dark:border-zinc-800"
                  >
                    <Link
                      href={`/runs/${encodeURIComponent(a.run_id)}`}
                      onClick={() => setOpen(false)}
                      className="block truncate text-xs text-zinc-500 hover:underline dark:text-zinc-400"
                      title={a.run_task}
                    >
                      {firstLine(a.run_task) || a.run_id}
                    </Link>
                    <p className="mt-0.5 break-words font-mono text-sm text-zinc-900 dark:text-zinc-100">
                      {a.title}
                    </p>
                    <p className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">
                      <span>{a.kind}</span>
                      {a.paths.length > 0 && (
                        <span className="break-all"> · {a.paths.join(", ")}</span>
                      )}
                    </p>
                    {done || note ? (
                      <p
                        data-testid="approvals-inbox-note"
                        role="status"
                        className="mt-1.5 text-xs text-zinc-700 dark:text-zinc-200"
                      >
                        {note}
                      </p>
                    ) : null}
                    {!done && (
                      <div className="mt-1.5 flex items-center gap-2">
                        <button
                          type="button"
                          data-testid="approvals-inbox-allow"
                          disabled={busy !== null || left === "Expired"}
                          onClick={() => void decide(a, "allow_once")}
                          className="inline-flex items-center gap-1 rounded-md bg-emerald-600 px-2 py-1 text-xs font-medium text-white hover:bg-emerald-700 disabled:opacity-50"
                        >
                          <Check className="h-3.5 w-3.5" aria-hidden /> Allow once
                        </button>
                        <button
                          type="button"
                          data-testid="approvals-inbox-deny"
                          disabled={busy !== null || left === "Expired"}
                          onClick={() => void decide(a, "deny")}
                          className="inline-flex items-center gap-1 rounded-md border border-zinc-300 px-2 py-1 text-xs font-medium text-zinc-800 hover:bg-zinc-100 disabled:opacity-50 dark:border-zinc-700 dark:text-zinc-100 dark:hover:bg-zinc-800"
                        >
                          <Ban className="h-3.5 w-3.5" aria-hidden /> Deny
                        </button>
                        <span
                          data-testid="approvals-inbox-left"
                          className="ml-auto text-xs tabular-nums text-zinc-500 dark:text-zinc-400"
                        >
                          {left}
                        </span>
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
          {hasMore && (
            <p className="px-1.5 pt-1.5 text-xs text-zinc-500 dark:text-zinc-400">
              More are waiting than shown here; the oldest are first.
            </p>
          )}
        </div>
      )}
    </div>
  );
}
