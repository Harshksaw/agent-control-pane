"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { use, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ApiError, type Run, type RunEvent } from "@ro/api-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@ro/ui";

import { api } from "@/lib/api";
import { type Account, getMe } from "@/lib/auth";
import { isActiveRun } from "@/lib/run-outcome";
import {
  ACTIVE_POLL_MS,
  POLICY_WORD,
  reportedCost,
  timelineItems,
  tokenLimitText,
  tokensText,
  tooLateIds,
  wallClock,
} from "@/lib/run-review";
import { AppShell } from "../../components/app-shell";
import { ApprovalsSection } from "../../components/run-review/approvals-section";
import { DiffSection } from "../../components/run-review/diff-section";
import { TimelineSection } from "../../components/run-review/timeline-section";
import { IntegrityNotices, VerdictLine } from "../../components/run-review/verdict";

/** At most this many timeline pages are read in one go; the next poll continues. */
const MAX_PAGES_PER_READ = 20;

export default function RunReviewPage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  return <RunReview runId={id} />;
}

function Card({ children, className }: { children: React.ReactNode; className?: string }) {
  return (
    <div
      className={`rounded-xl border border-zinc-200 bg-white p-4 shadow-2xs sm:p-5 dark:border-zinc-800 dark:bg-zinc-900 ${className ?? ""}`}
    >
      {children}
    </div>
  );
}

function BackLink() {
  return (
    <Link
      href="/runs"
      data-testid="runs-back"
      className="inline-flex items-center gap-1 text-sm font-medium text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
    >
      <span aria-hidden>←</span> Runs
    </Link>
  );
}

function RunReview({ runId }: { runId: string }) {
  const router = useRouter();
  const [account, setAccount] = useState<Account | null>(null);
  const [authChecked, setAuthChecked] = useState(false);
  const [run, setRun] = useState<Run | null>(null);
  const [notFound, setNotFound] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const [events, setEvents] = useState<RunEvent[]>([]);
  const [eventsLoaded, setEventsLoaded] = useState(false);
  const [workerName, setWorkerName] = useState<string | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [confirmCancel, setConfirmCancel] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [cancelError, setCancelError] = useState<string | null>(null);

  const cursor = useRef<string | null>(null);
  const seen = useRef(new Set<string>());
  const active = useRef(true);
  const inflight = useRef<Promise<void> | null>(null);
  const again = useRef(false);
  const workerAsked = useRef(false);
  const loadedOnce = useRef(false);

  useEffect(() => {
    let live = true;
    getMe()
      .then((me) => {
        if (!live) return;
        setAccount(me);
        setAuthChecked(true);
        if (me === null) router.push(`/login?next=${encodeURIComponent(`/runs/${runId}`)}`);
      })
      .catch(() => {
        if (!live) return;
        setAuthChecked(true);
        router.push("/login");
      });
    return () => {
      live = false;
    };
  }, [router, runId]);

  // The timeline from the last cursor: it only grows after one (listRunEvents).
  const readEvents = useCallback(async () => {
    const fresh: RunEvent[] = [];
    let at = cursor.current;
    for (let i = 0; i < MAX_PAGES_PER_READ; i++) {
      const page = await api.listRunEvents(
        runId,
        at ? { cursor: at, limit: 1000 } : { limit: 1000 },
      );
      for (const ev of page.events) {
        if (!seen.current.has(ev.id)) {
          seen.current.add(ev.id);
          fresh.push(ev);
        }
      }
      if (page.next_cursor) at = page.next_cursor;
      if (!page.has_more) break;
    }
    cursor.current = at;
    if (fresh.length) setEvents((prev) => [...prev, ...fresh]);
    setEventsLoaded(true);
  }, [runId]);

  const readOnce = useCallback(async () => {
    try {
      const r = await api.getRun(runId);
      active.current = isActiveRun(r);
      loadedOnce.current = true;
      setRun(r);
      setNotFound(false);
      setLoadFailed(false);
      setNowMs(Date.now());
      if (!workerAsked.current) {
        workerAsked.current = true;
        api
          .getWorker(r.worker_id)
          .then((w) => setWorkerName(w.display_name))
          .catch(() => {});
      }
      // After the run: its end is stored with it, so this read sees the whole timeline.
      await readEvents();
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        active.current = false;
        setNotFound(true);
      } else {
        setLoadFailed(true);
      }
    }
  }, [readEvents, runId]);

  // One read at a time; asking during one reads again right after it.
  const refresh = useCallback((): Promise<void> => {
    if (inflight.current) {
      again.current = true;
      return inflight.current;
    }
    const p = (async () => {
      do {
        again.current = false;
        await readOnce();
      } while (again.current);
    })().finally(() => {
      inflight.current = null;
    });
    inflight.current = p;
    return p;
  }, [readOnce]);

  // §4: every 2 s while the run is active; polling stops at the end.
  useEffect(() => {
    if (!account) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const loop = async () => {
      // A hidden tab skips a read but keeps its place; showing it reads at once.
      if (document.visibilityState !== "hidden" || !loadedOnce.current) await refresh();
      if (stopped || !active.current) return;
      timer = setTimeout(loop, ACTIVE_POLL_MS);
    };
    void loop();
    const onVisible = () => {
      if (document.visibilityState === "visible" && active.current) void refresh();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      stopped = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [account, refresh]);

  const waiting = run?.approvals?.some((a) => a.outcome === null) ?? false;
  const ticking = run !== null && (isActiveRun(run) || waiting);
  useEffect(() => {
    if (!ticking) return;
    const t = setInterval(() => setNowMs(Date.now()), 1000);
    return () => clearInterval(t);
  }, [ticking]);

  const items = useMemo(() => (run ? timelineItems(events, run) : []), [events, run]);
  const late = useMemo(() => tooLateIds(events), [events]);
  const cost = useMemo(() => reportedCost(events), [events]);

  const cancel = async () => {
    setCancelling(true);
    setCancelError(null);
    try {
      const r = await api.cancelRun(runId);
      setRun(r);
      setConfirmCancel(false);
      void refresh();
    } catch {
      setCancelError("The cancel could not be sent. Try again.");
    } finally {
      setCancelling(false);
    }
  };

  if (!authChecked || (!run && !notFound && !loadFailed)) {
    return (
      <main className="mx-auto flex min-h-screen max-w-6xl items-center justify-center px-4">
        <div className="flex items-center gap-2 text-sm text-zinc-500">
          <span className="inline-block h-2 w-2 animate-pulse rounded-full bg-zinc-400" />
          Loading the run…
        </div>
      </main>
    );
  }
  if (account === null) return null;

  if (!run) {
    return (
      <AppShell account={account}>
        <div className="mx-auto max-w-lg py-12">
          <BackLink />
          <Card className="mt-4 text-center">
            <h1 className="text-lg font-semibold" data-testid="run-load-error">
              {notFound ? "Run not found" : "Could not load this run"}
            </h1>
            <p className="mt-2 text-sm text-zinc-600 dark:text-zinc-400">
              {notFound
                ? "This run does not exist or is not yours."
                : "The control plane did not answer. Check your connection and reload."}
            </p>
          </Card>
        </div>
      </AppShell>
    );
  }

  const e = run.execution;
  const wc = wallClock(run, nowMs);
  const cancellable = run.state === "queued" || run.state === "running";

  return (
    <AppShell account={account}>
      <div
        className="mx-auto max-w-3xl space-y-4 pb-16"
        data-testid="run-review"
        data-state={run.state}
      >
        <BackLink />

        <Card>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <VerdictLine run={run} workerName={workerName ?? run.worker_id} nowMs={nowMs} />
            </div>
            {cancellable && (
              <Button
                variant="secondary"
                size="sm"
                data-testid="run-cancel"
                onClick={() => setConfirmCancel(true)}
              >
                Cancel run
              </Button>
            )}
          </div>
          <IntegrityNotices run={run} nowMs={nowMs} />
        </Card>

        <Card>
          <section aria-labelledby="run-task-h">
            <h2 id="run-task-h" className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
              What it was asked
            </h2>
            <p
              data-testid="run-task"
              className="mt-2 whitespace-pre-wrap break-words text-sm text-zinc-800 dark:text-zinc-200"
            >
              {run.task}
            </p>
            <p className="mt-2 text-xs text-zinc-500 dark:text-zinc-400" data-testid="run-policy">
              Permission: {POLICY_WORD[run.policy] ?? run.policy}
              {run.isolation && <> · {run.isolation.label}</>}
            </p>
          </section>
        </Card>

        <Card>
          <DiffSection run={run} />
        </Card>

        <Card>
          <section aria-labelledby="run-cost-h" data-testid="run-cost">
            <h2 id="run-cost-h" className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
              What it cost
            </h2>
            <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
              <dt className="text-zinc-600 dark:text-zinc-400">Wall clock</dt>
              <dd>
                <span data-testid="cost-wall-clock" className="tabular-nums">
                  {wc.text}
                </span>
                <div
                  role="progressbar"
                  aria-label="Wall clock used of the limit"
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={wc.pct}
                  className="mt-1 h-1.5 max-w-xs overflow-hidden rounded-full bg-zinc-200 dark:bg-zinc-800"
                >
                  <div
                    className={`h-full rounded-full ${wc.pct >= 100 ? "bg-amber-500" : "bg-zinc-500 dark:bg-zinc-400"}`}
                    style={{ width: `${wc.pct}%` }}
                  />
                </div>
              </dd>
              <dt className="text-zinc-600 dark:text-zinc-400">Tokens</dt>
              <dd data-testid="cost-tokens">
                {tokensText(e?.usage ?? null)}
                <span className="text-zinc-500 dark:text-zinc-400">
                  {" "}
                  · {tokenLimitText(run.token_limit)}
                </span>
              </dd>
              {cost && (
                <>
                  <dt className="text-zinc-600 dark:text-zinc-400">Reported cost</dt>
                  <dd data-testid="cost-money">{cost}</dd>
                </>
              )}
            </dl>
          </section>
        </Card>

        <Card>
          <ApprovalsSection
            run={run}
            tooLate={late}
            nowMs={nowMs}
            onAnswered={() => void refresh()}
          />
        </Card>

        <Card>
          <TimelineSection items={items} loaded={eventsLoaded} />
        </Card>
      </div>

      <Dialog
        open={confirmCancel}
        onOpenChange={(open) => {
          if (!cancelling) setConfirmCancel(open);
        }}
      >
        <DialogContent data-testid="cancel-confirm-dialog">
          <DialogHeader>
            <DialogTitle>Cancel this run?</DialogTitle>
            <DialogDescription>
              The agent is stopped. What it already committed stays on the run&apos;s branch; the
              run ends as cancelled.
            </DialogDescription>
          </DialogHeader>
          {cancelError && (
            <p role="alert" className="text-sm text-red-700 dark:text-red-400">
              {cancelError}
            </p>
          )}
          <DialogFooter className="mt-4 gap-2">
            <Button
              variant="outline"
              data-testid="cancel-keep"
              disabled={cancelling}
              onClick={() => setConfirmCancel(false)}
            >
              Keep running
            </Button>
            <Button
              variant="destructive"
              data-testid="cancel-confirm"
              disabled={cancelling}
              onClick={cancel}
            >
              {cancelling ? "Cancelling…" : "Cancel run"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </AppShell>
  );
}
