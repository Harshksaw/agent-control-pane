"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { Run, Worker } from "@ro/api-client";
import { Button } from "@ro/ui";

import { api } from "@/lib/api";
import { RUNS_ON_COMMAND, runsOffer } from "@/lib/run-form";
import { isActiveRun } from "@/lib/run-outcome";
import {
  RUNS_PAGE,
  RUNS_REFRESH_MS,
  type RunFilters,
  type StateFilter,
  askedText,
  mergeRuns,
  parseRunFilters,
  refreshLimit,
  runChanged,
  runQueries,
  runTook,
  runWhere,
  runsHref,
  taskFirstLine,
} from "@/lib/runs-list";
import { RunOutcome } from "../components/runs/run-outcome";
import { CopyCommand } from "../components/workspace/supervised-runs-section";

const STATES: { value: StateFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "active", label: "Active" },
  { value: "ended", label: "Ended" },
];

interface ListState {
  runs: Run[];
  /** next_cursor of each query in runQueries(filters), in that order. */
  cursors: (string | null)[];
}

/**
 * The account's supervised runs, newest first (Run UI design §2), with the
 * state and worker filters in the URL. While any run on the page is active
 * it reads the page again every 3 s; otherwise it does not.
 */
export function RunsList() {
  const router = useRouter();
  const searchParams = useSearchParams();
  // By value: a navigation that keeps the query keeps the list.
  const query = searchParams.toString();
  const filters = useMemo(() => parseRunFilters(new URLSearchParams(query)), [query]);
  const filterKey = runsHref(filters);

  const [workers, setWorkers] = useState<Worker[] | null>(null);
  // Each answer is kept with the filters it is for, so a new filter shows
  // nothing old while its own list loads.
  const [loaded, setLoaded] = useState<(ListState & { key: string }) | null>(null);
  const [failedKey, setFailedKey] = useState<string | null>(null);
  const [loadingMore, setLoadingMore] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  const list = loaded && loaded.key === filterKey ? loaded : null;
  const failed = failedKey === filterKey;

  // Answers for filters no longer shown are dropped.
  const generation = useRef(0);
  const listRef = useRef<(ListState & { key: string }) | null>(null);
  useEffect(() => {
    listRef.current = list;
  });

  const loadFirst = useCallback(async (f: RunFilters) => {
    const gen = ++generation.current;
    const key = runsHref(f);
    try {
      const pages = await Promise.all(
        runQueries(f).map((q) => api.listRuns({ ...q, limit: RUNS_PAGE })),
      );
      if (gen !== generation.current) return;
      const runs = mergeRuns(...pages.map((p) => p.runs));
      listRef.current = { key, runs, cursors: pages.map((p) => p.next_cursor) };
      setLoaded(listRef.current);
      setNow(Date.now());
      setFailedKey(null);
    } catch {
      if (gen === generation.current) setFailedKey(key);
    }
  }, []);

  // Reads what is on screen again, newest first. Runs further down than one
  // refresh reads stay as they were, and so does where Show more goes on.
  const refresh = useCallback(async () => {
    const current = listRef.current;
    if (!current || document.visibilityState === "hidden") return;
    const gen = generation.current;
    const limit = refreshLimit(current.runs.length);
    try {
      const pages = await Promise.all(
        runQueries(parseRunFilters(new URLSearchParams(current.key.split("?")[1] ?? ""))).map((q) =>
          api.listRuns({ ...q, limit }),
        ),
      );
      const shown = listRef.current;
      if (gen !== generation.current || !shown || shown.key !== current.key) return;
      const fresh = mergeRuns(...pages.map((p) => p.runs));
      let runs = fresh;
      let cursors = pages.map((p) => p.next_cursor);
      const oldest = fresh[fresh.length - 1];
      if (shown.runs.length > limit && oldest) {
        const older = shown.runs.filter(
          (r) =>
            r.created_at < oldest.created_at ||
            (r.created_at === oldest.created_at && r.id < oldest.id),
        );
        runs = mergeRuns(older, fresh);
        cursors = shown.cursors;
      }
      listRef.current = { key: shown.key, runs, cursors };
      setLoaded(listRef.current);
      setNow(Date.now());
    } catch {
      // The next refresh tries again; what is shown stays.
    }
  }, []);

  const showMore = async () => {
    const current = listRef.current;
    if (!current || loadingMore) return;
    const gen = generation.current;
    const queries = runQueries(filters);
    setLoadingMore(true);
    try {
      const pages = await Promise.all(
        queries.map((q, i) => {
          const cursor = current.cursors[i];
          return cursor ? api.listRuns({ ...q, cursor, limit: RUNS_PAGE }) : Promise.resolve(null);
        }),
      );
      const shown = listRef.current;
      if (gen !== generation.current || !shown || shown.key !== current.key) return;
      listRef.current = {
        key: shown.key,
        runs: mergeRuns(shown.runs, ...pages.map((p) => p?.runs ?? [])),
        cursors: pages.map((p, i) => (p ? p.next_cursor : (shown.cursors[i] ?? null))),
      };
      setLoaded(listRef.current);
      setFailedKey(null);
    } catch {
      setFailedKey(current.key);
    } finally {
      setLoadingMore(false);
    }
  };

  // The workers, for names, the filter and the empty state.
  useEffect(() => {
    let active = true;
    api
      .listWorkers()
      .then((w) => active && setWorkers(w))
      .catch(() => active && setWorkers([]));
    return () => {
      active = false;
    };
  }, []);

  // A new filter starts the list again.
  useEffect(() => {
    const kick = setTimeout(() => loadFirst(filters), 0);
    return () => clearTimeout(kick);
  }, [filters, loadFirst]);

  // Refresh every 3 s while a run on the page is active, and on coming back to the tab.
  const anyActive = list?.runs.some(isActiveRun) ?? false;
  useEffect(() => {
    if (!anyActive) return;
    const interval = setInterval(refresh, RUNS_REFRESH_MS);
    const onVisibility = () => {
      if (document.visibilityState === "visible") void refresh();
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      clearInterval(interval);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [anyActive, refresh]);

  const setFilters = (next: RunFilters) => router.replace(runsHref(next), { scroll: false });
  const filtered = filters.state !== "all" || filters.worker !== null;
  const newRunHref = filters.worker
    ? `/runs/new?worker=${encodeURIComponent(filters.worker)}`
    : "/runs/new";
  const hasMore = list?.cursors.some((c) => c !== null) ?? false;

  return (
    <div className="mx-auto max-w-6xl space-y-4 sm:space-y-6" data-testid="runs-page">
      <div className="flex flex-col gap-3 rounded-xl border border-[var(--ro-border)] bg-white p-3.5 shadow-2xs sm:flex-row sm:items-center sm:justify-between sm:px-4 sm:py-3 dark:bg-[var(--ro-surface)]">
        <h1 className="text-lg font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
          Runs
        </h1>
        <div className="flex flex-wrap items-center gap-2.5">
          <div
            role="group"
            aria-label="State"
            className="flex items-center gap-1 rounded-lg border border-zinc-200 bg-zinc-100 p-1 text-xs font-medium dark:border-[var(--ro-border-strong)] dark:bg-[var(--ro-inset)]"
          >
            {STATES.map((s) => (
              <button
                key={s.value}
                type="button"
                data-testid={`runs-filter-${s.value}`}
                aria-pressed={filters.state === s.value}
                onClick={() => setFilters({ ...filters, state: s.value })}
                className={`min-h-9 sm:min-h-7 rounded-md px-3 py-1 text-xs transition-colors cursor-pointer ${
                  filters.state === s.value
                    ? "bg-blue-600 font-semibold text-white shadow-xs"
                    : "text-zinc-700 hover:text-zinc-950 hover:bg-white/60 dark:text-zinc-300 dark:hover:text-zinc-50 dark:hover:bg-[var(--ro-inset-hover)]"
                }`}
              >
                {s.label}
              </button>
            ))}
          </div>
          <label className="flex items-center gap-1.5 text-xs text-zinc-700 dark:text-zinc-300">
            <span>Worker</span>
            <select
              data-testid="runs-filter-worker"
              value={filters.worker ?? ""}
              onChange={(e) => setFilters({ ...filters, worker: e.target.value || null })}
              className="min-h-10 sm:min-h-8 max-w-[11rem] rounded-lg border border-zinc-300 bg-white px-2.5 text-xs text-zinc-900 dark:border-[var(--ro-border-strong)] dark:bg-[var(--ro-inset)] dark:text-zinc-100"
            >
              <option value="">All workers</option>
              {(workers ?? []).map((w) => (
                <option key={w.id} value={w.id}>
                  {w.display_name}
                </option>
              ))}
              {filters.worker && workers && !workers.some((w) => w.id === filters.worker) && (
                <option value={filters.worker}>{filters.worker}</option>
              )}
            </select>
          </label>
          <Button asChild size="sm" className="ml-auto min-h-10 sm:min-h-8 sm:ml-0">
            <Link href={newRunHref} data-testid="runs-new-run">
              New run
            </Link>
          </Button>
        </div>
      </div>

      {list === null && !failed && (
        <div className="flex h-40 items-center justify-center text-sm text-zinc-500">
          <span className="mr-2 inline-block h-2 w-2 motion-safe:animate-pulse rounded-full bg-zinc-400" />
          Loading runs…
        </div>
      )}

      {list === null && failed && (
        <div
          data-testid="runs-load-error"
          className="rounded-xl border border-zinc-200 bg-white p-8 text-center shadow-sm dark:border-zinc-800 dark:bg-zinc-900"
        >
          <p className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
            Could not load your runs
          </p>
          <Button
            type="button"
            variant="secondary"
            size="sm"
            onClick={() => loadFirst(filters)}
            className="mt-4"
          >
            Try again
          </Button>
        </div>
      )}

      {list !== null && list.runs.length === 0 && !filtered && <RunsEmpty workers={workers} />}

      {list !== null && list.runs.length === 0 && filtered && (
        <div
          data-testid="runs-empty-filtered"
          className="rounded-xl border border-dashed border-zinc-300 p-8 text-center text-sm text-zinc-500 dark:border-zinc-700"
        >
          No runs match these filters.{" "}
          <Link href="/runs" className="font-medium text-blue-600 underline dark:text-blue-400">
            Show all runs
          </Link>
        </div>
      )}

      {list !== null && list.runs.length > 0 && (
        <div className="rounded-xl border border-zinc-200 bg-white shadow-sm dark:border-[var(--ro-border)] dark:bg-[var(--ro-surface)]">
          <div
            aria-hidden="true"
            className="hidden border-b border-zinc-100 px-4 py-2.5 text-xs font-medium text-zinc-500 md:grid md:grid-cols-[8.5rem_minmax(0,1fr)_minmax(0,12rem)_6.5rem_9rem_6rem] md:gap-4 dark:border-[var(--ro-border)] dark:text-zinc-300"
          >
            <span>Outcome</span>
            <span>Task</span>
            <span>Where</span>
            <span>Took</span>
            <span>Changed</span>
            <span>Asked</span>
          </div>
          <ul
            data-testid="runs-list"
            className="divide-y divide-zinc-100 dark:divide-[var(--ro-border)]"
          >
            {list.runs.map((run) => (
              <RunRow key={run.id} run={run} workers={workers ?? []} now={now} />
            ))}
          </ul>
        </div>
      )}

      {list !== null && hasMore && (
        <div className="flex justify-center">
          <Button
            type="button"
            variant="secondary"
            size="sm"
            data-testid="runs-show-more"
            disabled={loadingMore}
            onClick={showMore}
          >
            {loadingMore ? "Loading…" : "Show more"}
          </Button>
        </div>
      )}
      {list !== null && failed && (
        <p data-testid="runs-refresh-error" className="text-center text-xs text-rose-600">
          Could not load more runs. Try again.
        </p>
      )}
    </div>
  );
}

function RunRow({ run, workers, now }: { run: Run; workers: Worker[]; now: number }) {
  const href = `/runs/${encodeURIComponent(run.id)}`;
  const where = runWhere(run, workers);
  const took = runTook(run, now);
  const changed = runChanged(run);
  const asked = askedText(run.approval_counts);
  const label = "font-sans text-zinc-400 md:sr-only";
  return (
    <li
      data-testid="run-row"
      data-run-id={run.id}
      className="grid grid-cols-2 gap-x-3 gap-y-1 px-4 py-3 text-xs md:grid-cols-[8.5rem_minmax(0,1fr)_minmax(0,12rem)_6.5rem_9rem_6rem] md:items-center md:gap-4"
    >
      <div className="order-1 md:order-none">
        <RunOutcome run={run} />
      </div>
      <div className="order-3 col-span-2 min-w-0 md:order-none md:col-span-1">
        <Link
          href={href}
          title={run.task}
          data-testid="run-task"
          className="block truncate text-sm font-medium text-zinc-900 hover:underline dark:text-zinc-100"
        >
          {taskFirstLine(run.task) || run.id}
        </Link>
      </div>
      <div
        data-testid="run-where"
        title={run.repo_path}
        className="order-4 col-span-2 min-w-0 truncate text-zinc-600 md:order-none md:col-span-1 dark:text-zinc-400"
      >
        <span className={label}>Where </span>
        <span className="font-mono">{where.repo}</span>
        <span className="text-zinc-400"> · </span>
        <span>{where.worker}</span>
      </div>
      <div
        data-testid="run-took"
        className="order-2 text-right font-mono text-zinc-600 md:order-none md:text-left dark:text-zinc-400"
      >
        <span className={label}>Took </span>
        {took ?? "—"}
      </div>
      <div
        data-testid="run-changed"
        className="order-5 font-mono text-zinc-600 md:order-none dark:text-zinc-400"
      >
        <span className={label}>Changed </span>
        {changed ?? "—"}
      </div>
      <div
        data-testid="run-asked"
        className="order-6 text-right text-zinc-600 md:order-none md:text-left dark:text-zinc-400"
      >
        <span className={label}>Asked </span>
        {asked.waiting > 0 ? (
          <Link
            href={href}
            data-testid="run-asked-waiting"
            className="font-semibold text-amber-700 underline dark:text-amber-400"
          >
            {asked.text}
          </Link>
        ) : (
          asked.text
        )}
      </div>
    </li>
  );
}

/**
 * No runs yet: what a supervised run is, and New run. If no worker takes
 * supervised runs, it says so and how to turn them on (design §6).
 */
function RunsEmpty({ workers }: { workers: Worker[] | null }) {
  const capable = (workers ?? []).some((w) => {
    const o = runsOffer(w);
    return o === "on" || o === "no_run_user";
  });
  return (
    <div
      data-testid="runs-empty"
      className="mx-auto max-w-2xl rounded-2xl border border-zinc-200 bg-white p-4 shadow-sm sm:p-8 dark:border-zinc-800 dark:bg-zinc-900"
    >
      <h2 className="text-base font-semibold text-zinc-900 dark:text-zinc-100">No runs yet</h2>
      <p className="mt-2 text-sm text-zinc-600 dark:text-zinc-400">
        A supervised run gives an agent one task in its own copy of a repository, within limits you
        set, asks you before risky steps, and brings back a branch for you to review.
      </p>
      {workers !== null && !capable && (
        <div data-testid="runs-empty-no-worker" className="mt-4 text-sm">
          <p className="text-zinc-600 dark:text-zinc-400">
            None of your workers takes supervised runs yet. Turn them on by running this on a
            worker:
          </p>
          <CopyCommand command={RUNS_ON_COMMAND} testId="runs-empty-command" />
          {workers.length > 0 && (
            <p className="mt-2 text-xs text-zinc-500 dark:text-zinc-400">
              Each worker&apos;s Details panel shows its state:{" "}
              {workers.slice(0, 5).map((w, i) => (
                <span key={w.id}>
                  {i > 0 && ", "}
                  <Link
                    href={`/workers/${encodeURIComponent(w.id)}?tab=details`}
                    className="underline"
                  >
                    {w.display_name}
                  </Link>
                </span>
              ))}
              .
            </p>
          )}
        </div>
      )}
      <div className="mt-5">
        <Button asChild size="sm">
          <Link href="/runs/new" data-testid="runs-empty-new-run">
            New run
          </Link>
        </Button>
      </div>
    </div>
  );
}
