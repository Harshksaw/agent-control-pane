"use client";

import { useRouter, useSearchParams } from "next/navigation";
import { useCallback, useEffect, useMemo, useState } from "react";
import type { TerminalSession, Worker, WorkerUpdate } from "@ro/api-client";
import { Button } from "@ro/ui";

import { api } from "@/lib/api";
import { fleetCost } from "@/lib/usage";
import { tagCounts, tagFromQuery } from "@/lib/worker-notes";
import { useAddWorker } from "./components/app-shell";
import { RenameWorkerDialog } from "./components/rename-worker-dialog";
import { TagChip } from "./components/tag-chip";
import { FleetCostLine } from "./components/usage";
import { WorkerCard } from "./components/worker-card";

interface FleetDashboardProps {
  onAddWorker?: () => void;
}

type FilterOption = "all" | "online" | "offline";

export function FleetDashboard({ onAddWorker }: FleetDashboardProps) {
  const openAddWorker = useAddWorker();
  const [workers, setWorkers] = useState<Worker[]>([]);
  const [sessionsByWorker, setSessionsByWorker] = useState<Record<string, TerminalSession[]>>({});
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [filter, setFilter] = useState<FilterOption>("all");
  const [copied, setCopied] = useState(false);
  const [renaming, setRenaming] = useState<Worker | null>(null);
  // One tag at a time, kept in the URL so a filtered view can be bookmarked (§13.3).
  const router = useRouter();
  const searchParams = useSearchParams();
  const tagFilter = tagFromQuery(searchParams.get("tag"));
  const setTagFilter = (tag: string | null) => {
    router.replace(tag ? `/?tag=${encodeURIComponent(tag)}` : "/", { scroll: false });
  };

  const loadData = useCallback(async () => {
    if (document.visibilityState === "hidden") return;
    try {
      const workerList = await api.listWorkers();
      setWorkers(workerList);
      setLoadFailed(false);

      // In Phase 1: poll sessions per online worker
      const onlineWorkers = workerList.filter((w) => w.status === "online");
      const sessionResults = await Promise.all(
        onlineWorkers.map(async (w) => {
          try {
            const list = await api.listWorkerSessions(w.id);
            return { id: w.id, list };
          } catch {
            return { id: w.id, list: [] };
          }
        }),
      );

      const mapping: Record<string, TerminalSession[]> = {};
      for (const res of sessionResults) {
        mapping[res.id] = res.list;
      }
      setSessionsByWorker(mapping);
    } catch (err) {
      console.warn("Failed to refresh fleet workers", err);
      setLoadFailed(true);
    } finally {
      setLoading(false);
    }
  }, []);

  // The dialog shows the server's error; the saved worker replaces ours.
  const handleRename = async (update: WorkerUpdate) => {
    if (!renaming) return;
    const saved = await api.updateWorker(renaming.id, update);
    setWorkers((ws) => ws.map((w) => (w.id === saved.id ? saved : w)));
    setRenaming(null);
  };

  // 5 s visible-only polling (§4)
  useEffect(() => {
    const kick = setTimeout(loadData, 0);
    const interval = setInterval(loadData, 5000);
    const onVisibility = () => {
      if (document.visibilityState === "visible") loadData();
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      clearTimeout(kick);
      clearInterval(interval);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [loadData]);

  // Sorted: online first, then by display_name
  const sortedWorkers = useMemo(() => {
    return [...workers].sort((a, b) => {
      if (a.status === "online" && b.status !== "online") return -1;
      if (a.status !== "online" && b.status === "online") return 1;
      return a.display_name.localeCompare(b.display_name);
    });
  }, [workers]);

  const filteredWorkers = useMemo(() => {
    return sortedWorkers.filter(
      (w) =>
        (filter === "all" || w.status === filter) &&
        (tagFilter === null || (w.tags ?? []).includes(tagFilter)),
    );
  }, [sortedWorkers, filter, tagFilter]);

  // The tags in use, from the loaded workers; a bookmarked tag no worker has still shows, to clear.
  const tagsInUse = useMemo(() => {
    const counts = tagCounts(workers);
    if (tagFilter !== null && !counts.some((c) => c.tag === tagFilter)) {
      counts.push({ tag: tagFilter, count: 0 });
    }
    return counts;
  }, [workers, tagFilter]);

  // Counts for summary line
  const totalCount = workers.length;
  const onlineCount = workers.filter((w) => w.status === "online").length;
  // In Phase 1: online workers that have a running session
  const workingCount = useMemo(() => {
    return workers.filter((w) => {
      if (w.status !== "online") return false;
      const sessions = sessionsByWorker[w.id];
      return sessions?.some((s) => s.status === "running");
    }).length;
  }, [workers, sessionsByWorker]);

  const installOrigin =
    typeof window !== "undefined" ? window.location.origin : "https://cockpit.harshsaw.ca";
  const installCommand = `curl -fsSL ${installOrigin}/downloads/install.sh | sh`;

  const copyInstallCommand = async () => {
    try {
      await navigator.clipboard.writeText(installCommand);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // Fallback
    }
  };

  if (loading && workers.length === 0) {
    return (
      <div className="flex h-64 items-center justify-center">
        <div className="flex items-center gap-2 text-sm text-zinc-500">
          <span className="inline-block h-2 w-2 animate-pulse rounded-full bg-zinc-400" />
          Loading fleet status…
        </div>
      </div>
    );
  }

  // A failed load is not an empty fleet: keep the onboarding text for a list
  // that came back empty.
  if (loadFailed && workers.length === 0) {
    return (
      <div className="mx-auto max-w-2xl py-8">
        <div
          data-testid="fleet-load-error"
          className="rounded-2xl border border-zinc-200 bg-white p-8 text-center shadow-sm dark:border-zinc-800 dark:bg-zinc-900"
        >
          <h2 className="text-base font-semibold text-zinc-900 dark:text-zinc-100">
            Could not load your machines
          </h2>
          <p className="mt-2 text-sm text-zinc-500 dark:text-zinc-400">
            The dashboard keeps retrying every few seconds.
          </p>
          <Button type="button" variant="secondary" size="sm" onClick={loadData} className="mt-4">
            Retry now
          </Button>
        </div>
      </div>
    );
  }

  // Empty state (§4)
  if (workers.length === 0) {
    return (
      <div className="mx-auto max-w-2xl py-4 sm:py-8">
        <div className="rounded-2xl border border-zinc-200 bg-white p-4 sm:p-8 shadow-sm dark:border-zinc-800 dark:bg-zinc-900">
          <div className="flex items-center justify-between">
            <h2 className="text-lg sm:text-xl font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
              Connect your first machine
            </h2>
            <span className="flex items-center gap-1.5 text-xs text-zinc-400 font-mono">
              <span className="h-2 w-2 animate-ping rounded-full bg-emerald-400" />
              <span className="hidden xs:inline">waiting for your machine…</span>
              <span className="xs:hidden">waiting…</span>
            </span>
          </div>

          <p className="mt-2 text-xs sm:text-sm text-zinc-500 dark:text-zinc-400">
            Run this command on any Linux or macOS machine to connect it to your fleet:
          </p>

          <div className="mt-4 flex flex-col sm:flex-row items-stretch sm:items-center justify-between gap-2 sm:gap-3 rounded-xl bg-zinc-950 p-3 sm:p-3.5 font-mono text-xs text-zinc-100 border border-blue-900/40 shadow-sm shadow-blue-500/5">
            <code className="truncate select-all text-blue-200 text-[11px] sm:text-xs mr-0 sm:mr-3">
              {installCommand}
            </code>
            <Button
              type="button"
              variant="secondary"
              size="sm"
              onClick={copyInstallCommand}
              className="shrink-0 text-xs py-1 h-7 bg-blue-600 hover:bg-blue-500 text-white border-transparent self-end sm:self-auto"
            >
              {copied ? "Copied!" : "Copy"}
            </Button>
          </div>

          <div className="mt-5 sm:mt-6 flex flex-col sm:flex-row items-start sm:items-center justify-between gap-1.5 sm:gap-0 border-t border-zinc-100 pt-3.5 sm:pt-4 dark:border-zinc-800 text-xs">
            <span className="text-zinc-500 dark:text-zinc-400">Prefer a single-use join code?</span>
            <button
              type="button"
              data-testid="terminal-add-worker-button"
              onClick={onAddWorker || openAddWorker}
              className="font-medium text-blue-600 dark:text-blue-400 underline hover:text-blue-700 dark:hover:text-blue-300 transition-colors"
            >
              Or use a one-time code →
            </button>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-4 sm:space-y-6">
      {/* Summary line & filter (§4) */}
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 sm:gap-4 border-b border-zinc-200 pb-3 sm:pb-4 dark:border-zinc-800">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 font-mono text-[11px] sm:text-xs text-zinc-600 dark:text-zinc-300">
          <span className="font-semibold text-zinc-950 dark:text-zinc-50">
            {totalCount} {totalCount === 1 ? "worker" : "workers"}
          </span>
          <span className="text-zinc-300 dark:text-zinc-700">·</span>
          <span className="inline-flex items-center gap-1.5 font-medium text-emerald-700 dark:text-emerald-400">
            <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
            {onlineCount} online
          </span>
          <span className="text-zinc-300 dark:text-zinc-700">·</span>
          <span
            className={`inline-flex items-center gap-1.5 ${
              workingCount > 0
                ? "font-semibold text-blue-600 dark:text-blue-400"
                : "text-zinc-500 dark:text-zinc-400"
            }`}
          >
            {workingCount > 0 && (
              <span className="h-1.5 w-1.5 rounded-full bg-blue-500 animate-pulse" />
            )}
            {workingCount} {workingCount === 1 ? "agent working" : "agents working"}
          </span>
          {fleetCost(workers) && (
            <>
              <span className="text-zinc-300 dark:text-zinc-700">·</span>
              <FleetCostLine workers={workers} />
            </>
          )}
        </div>

        {/* Filter controls and Add Worker action */}
        <div className="flex items-center justify-between sm:justify-end gap-2 sm:gap-3 w-full sm:w-auto">
          <div className="flex items-center gap-0.5 sm:gap-1 rounded-lg border border-zinc-200 bg-zinc-100/90 p-0.5 text-xs font-medium dark:border-zinc-800 dark:bg-zinc-900">
            {(["all", "online", "offline"] as const).map((opt) => (
              <button
                key={opt}
                type="button"
                onClick={() => setFilter(opt)}
                data-testid={`filter-${opt}`}
                className={`rounded-md px-2 sm:px-2.5 py-1 capitalize transition-all text-xs ${
                  filter === opt
                    ? "bg-blue-600 text-white shadow-xs font-semibold dark:bg-blue-600 dark:text-white"
                    : "text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
                }`}
              >
                {opt}
              </button>
            ))}
          </div>

          <Button
            type="button"
            variant="secondary"
            size="sm"
            data-testid="fleet-add-worker-button"
            onClick={onAddWorker || openAddWorker}
            className="h-7 gap-1 px-2.5 text-xs hover:border-blue-400 hover:text-blue-600 dark:hover:border-blue-500 dark:hover:text-blue-300 transition-all shrink-0"
          >
            <span>+</span>
            <span>Add worker</span>
          </Button>
        </div>
      </div>

      {/* Tag filter (§13.3): the tags in use with counts; hidden when no worker has tags. */}
      {tagsInUse.length > 0 && (
        <div
          data-testid="tag-filter"
          className="-mt-1 flex flex-wrap items-center gap-1.5 sm:-mt-2"
          aria-label="Filter by tag"
        >
          <span className="mr-0.5 font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
            Tags
          </span>
          {tagsInUse.map(({ tag, count }) => (
            <TagChip
              key={tag}
              tag={tag}
              active={tag === tagFilter}
              onClick={() => setTagFilter(tag === tagFilter ? null : tag)}
              data-testid="tag-filter-chip"
              title={tag === tagFilter ? "Show every tag" : `Show workers tagged ${tag}`}
            >
              <span className={tag === tagFilter ? "text-blue-100" : "text-zinc-400"}>{count}</span>
            </TagChip>
          ))}
          {tagFilter !== null && (
            <button
              type="button"
              data-testid="tag-filter-clear"
              onClick={() => setTagFilter(null)}
              className="px-1 text-xs font-medium text-zinc-500 underline-offset-2 hover:text-zinc-900 hover:underline dark:text-zinc-400 dark:hover:text-zinc-100"
            >
              Clear
            </button>
          )}
        </div>
      )}

      {/* Cards grid: as many 300 px columns as fit, no breakpoint list (§11.1) */}
      {filteredWorkers.length === 0 ? (
        <div
          data-testid="fleet-filter-empty"
          className="rounded-xl border border-dashed border-zinc-300 p-8 sm:p-12 text-center text-sm text-zinc-400 dark:border-zinc-700"
        >
          No {filter === "all" ? "" : `${filter} `}workers
          {tagFilter === null ? " found" : ` tagged ${tagFilter}`}
        </div>
      ) : (
        <div className="grid grid-cols-[repeat(auto-fill,minmax(min(300px,100%),1fr))] gap-3 sm:gap-4">
          {filteredWorkers.map((worker) => {
            const sessions = sessionsByWorker[worker.id] || [];
            const live = sessions.find((s) => s.status === "running") ?? sessions[0];
            return (
              <WorkerCard
                key={worker.id}
                worker={worker}
                liveSession={live}
                onRename={() => setRenaming(worker)}
                activeTag={tagFilter}
                onTagClick={(tag) => setTagFilter(tag === tagFilter ? null : tag)}
              />
            );
          })}
        </div>
      )}

      {renaming && (
        <RenameWorkerDialog
          worker={renaming}
          open
          onOpenChange={(open) => {
            if (!open) setRenaming(null);
          }}
          onSave={handleRename}
        />
      )}
    </div>
  );
}
