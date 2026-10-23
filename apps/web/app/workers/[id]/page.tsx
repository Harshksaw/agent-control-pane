"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { use, useCallback, useEffect, useMemo, useState } from "react";
import type { TerminalSession, Worker, WorkerUpdate } from "@ro/api-client";
import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Pencil,
} from "@ro/ui";

import { api } from "@/lib/api";
import { formatAgentLabel } from "@/lib/agents";
import { type Account, getMe } from "@/lib/auth";
import { formatDuration, formatEndReason, formatMemoryBytes, formatTimeAgo } from "@/lib/status";
import { iconOf } from "@/lib/worker-appearance";
import type { SessionStatus } from "@/lib/terminal-wire";
import { ActivityDot } from "../../components/activity-dot";
import { AppShell } from "../../components/app-shell";
import { RenameWorkerDialog } from "../../components/rename-worker-dialog";
import { WorkerAvatar } from "../../components/worker-avatar";
import { TerminalView } from "../../session-terminal";

type WorkspaceTab = "terminal" | "activity" | "sessions" | "details";

export default function WorkerWorkspacePage({ params }: { params: Promise<{ id: string }> }) {
  const router = useRouter();
  const searchParams = useSearchParams();
  const { id: workerId } = use(params);

  const [account, setAccount] = useState<Account | null>(null);
  const [authChecked, setAuthChecked] = useState(false);
  const [worker, setWorker] = useState<Worker | null>(null);
  const [sessions, setSessions] = useState<TerminalSession[]>([]);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  // The last status frame, with the session it came from, so a frame from an
  // ended session never describes the next one.
  const [statusFrame, setStatusFrame] = useState<{
    sessionId: string;
    status: SessionStatus;
  } | null>(null);

  // Revoke dialog state
  const [showRevokeDialog, setShowRevokeDialog] = useState(false);
  const [revoking, setRevoking] = useState(false);
  const [copiedId, setCopiedId] = useState(false);
  const [showRenameDialog, setShowRenameDialog] = useState(false);

  // Active tab from query param (?tab=)
  const activeTab: WorkspaceTab = useMemo(() => {
    const t = searchParams.get("tab");
    if (t === "activity" || t === "sessions" || t === "details") {
      return t;
    }
    return "terminal";
  }, [searchParams]);

  const setTab = (tab: WorkspaceTab) => {
    const url =
      tab === "terminal"
        ? `/workers/${encodeURIComponent(workerId)}`
        : `/workers/${encodeURIComponent(workerId)}?tab=${tab}`;
    router.replace(url, { scroll: false });
  };

  // Auth check
  useEffect(() => {
    let active = true;
    getMe()
      .then((me) => {
        if (!active) return;
        setAccount(me);
        setAuthChecked(true);
        if (me === null) {
          router.push(`/login?next=${encodeURIComponent(`/workers/${workerId}`)}`);
        }
      })
      .catch(() => {
        if (active) {
          setAuthChecked(true);
          router.push("/login");
        }
      });
    return () => {
      active = false;
    };
  }, [router, workerId]);

  // Load worker & sessions
  const loadWorkerData = useCallback(async () => {
    if (document.visibilityState === "hidden") return;
    try {
      // A failed sessions poll keeps the previous list: dropping it would
      // unmount the live terminal and lose its scrollback.
      const [w, s] = await Promise.all([
        api.getWorker(workerId),
        api.listWorkerSessions(workerId).catch(() => null),
      ]);
      setWorker(w);
      if (s !== null) setSessions(s);
      setNotFound(false);
      setLoadFailed(false);
    } catch (err: unknown) {
      if (
        err &&
        typeof err === "object" &&
        "status" in err &&
        (err as { status: number }).status === 404
      ) {
        setNotFound(true);
      } else {
        setLoadFailed(true);
      }
    } finally {
      setLoading(false);
    }
  }, [workerId]);

  // 5 s visible polling (§5.1)
  useEffect(() => {
    const kick = setTimeout(loadWorkerData, 0);
    const interval = setInterval(loadWorkerData, 5000);
    const onVisibility = () => {
      if (document.visibilityState === "visible") loadWorkerData();
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      clearTimeout(kick);
      clearInterval(interval);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [loadWorkerData]);

  const handleRevoke = async () => {
    if (!worker) return;
    setRevoking(true);
    try {
      await api.revokeWorker(worker.id);
      router.push("/");
    } catch (err) {
      console.error("Failed to revoke worker", err);
      setRevoking(false);
      setShowRevokeDialog(false);
    }
  };

  // The dialog shows the server's error; the saved worker replaces ours.
  const handleRename = async (update: WorkerUpdate) => {
    const saved = await api.updateWorker(workerId, update);
    setWorker(saved);
    setShowRenameDialog(false);
  };

  const copyWorkerId = async () => {
    if (!worker) return;
    try {
      await navigator.clipboard.writeText(worker.id);
      setCopiedId(true);
      setTimeout(() => setCopiedId(false), 2000);
    } catch {
      // Fallback
    }
  };

  if (!authChecked || (loading && !worker && !notFound)) {
    return (
      <main className="mx-auto flex min-h-screen max-w-6xl items-center justify-center px-4">
        <div className="flex items-center gap-2 text-sm text-zinc-500">
          <span className="inline-block h-2 w-2 animate-pulse rounded-full bg-zinc-400" />
          Loading machine workspace…
        </div>
      </main>
    );
  }

  if (account === null) return null;

  // 404 Error page (§5.4)
  if (notFound) {
    return (
      <AppShell account={account}>
        <div className="mx-auto max-w-lg py-16 text-center">
          <div className="rounded-xl border border-zinc-200 bg-white p-8 shadow-sm dark:border-zinc-800 dark:bg-zinc-900">
            <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
              Worker Not Found
            </h2>
            <p className="mt-2 text-sm text-zinc-500 dark:text-zinc-400">
              This worker does not exist or is not yours.
            </p>
            <div className="mt-6">
              <Link
                href="/"
                className="inline-flex items-center gap-1 text-xs font-medium text-zinc-800 dark:text-zinc-200 underline hover:text-zinc-600 dark:hover:text-zinc-400"
              >
                ← Return to fleet dashboard
              </Link>
            </div>
          </div>
        </div>
      </AppShell>
    );
  }

  // Any other failure before the first load: the worker may well exist.
  if (!worker) {
    return (
      <AppShell account={account}>
        <div className="mx-auto max-w-lg py-16 text-center">
          <div
            data-testid="worker-load-error"
            className="rounded-xl border border-zinc-200 bg-white p-8 shadow-sm dark:border-zinc-800 dark:bg-zinc-900"
          >
            <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
              Could not load this worker
            </h2>
            <p className="mt-2 text-sm text-zinc-500 dark:text-zinc-400">
              {loadFailed
                ? "The control plane did not answer. This page keeps retrying."
                : "Waiting for the control plane."}
            </p>
            <div className="mt-6 flex items-center justify-center gap-4">
              <Button type="button" variant="secondary" size="sm" onClick={loadWorkerData}>
                Retry now
              </Button>
              <Link
                href="/"
                className="inline-flex items-center gap-1 text-xs font-medium text-zinc-800 dark:text-zinc-200 underline hover:text-zinc-600 dark:hover:text-zinc-400"
              >
                ← Return to fleet dashboard
              </Link>
            </div>
          </div>
        </div>
      </AppShell>
    );
  }

  const isOnline = worker.status === "online";
  const liveSession = sessions.find((s) => s.status === "running") ?? null;
  const lastEndedSession = sessions.find((s) => s.status === "exited") ?? null;
  const liveStatus =
    statusFrame && liveSession && statusFrame.sessionId === liveSession.id
      ? statusFrame.status
      : null;

  // The header's session: the live one, or else the last one that ended.
  // A STATE_EXITED frame wins over a poll that has not caught up yet.
  const headerSessionStatus =
    liveStatus?.state === "STATE_EXITED"
      ? "exited"
      : liveSession
        ? "running"
        : lastEndedSession
          ? "exited"
          : null;
  const headerEndedAt = liveSession?.ended_at ?? lastEndedSession?.ended_at;

  const agentLabel = liveSession
    ? formatAgentLabel(liveSession.agent_type)
    : worker.capabilities.agents.length > 0
      ? formatAgentLabel(worker.capabilities.agents[0])
      : "No agent";

  return (
    <AppShell account={account} currentWorkerId={worker.id} onWorkerAdded={loadWorkerData}>
      <div className="space-y-4 sm:space-y-6">
        {/* Workspace Header (§5.1) */}
        <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2.5 sm:gap-4 border-b border-zinc-200 pb-3 sm:pb-4 dark:border-zinc-800">
          <div className="flex flex-wrap items-center gap-2 sm:gap-3">
            <Link
              href="/"
              className="text-xs font-semibold text-zinc-600 hover:text-blue-600 dark:text-zinc-400 dark:hover:text-blue-400 transition-colors shrink-0"
            >
              ← Fleet
            </Link>

            <span className="text-zinc-300 dark:text-zinc-700">/</span>

            <div className="flex items-center gap-2 min-w-0">
              <WorkerAvatar icon={iconOf(worker)} size="md" />
              <h1
                data-testid="workspace-worker-name"
                className="text-lg sm:text-xl font-bold tracking-tight text-zinc-950 dark:text-zinc-50 truncate max-w-[130px] xs:max-w-[190px] sm:max-w-none"
                title={
                  worker.host_name !== worker.display_name
                    ? `Host name: ${worker.host_name}`
                    : undefined
                }
              >
                {worker.display_name}
              </h1>
              <button
                type="button"
                data-testid="workspace-rename-button"
                onClick={() => setShowRenameDialog(true)}
                aria-label="Rename worker"
                title="Rename"
                className="rounded p-1 text-zinc-400 transition-colors hover:bg-zinc-100 hover:text-zinc-700 dark:hover:bg-zinc-800 dark:hover:text-zinc-200 shrink-0"
              >
                <Pencil className="h-3.5 w-3.5" />
              </button>
            </div>

            <Badge
              variant={isOnline ? "success" : "outline"}
              className="font-mono text-xs gap-1.5 shrink-0"
            >
              <span
                className={`h-2 w-2 rounded-full ${
                  isOnline
                    ? "bg-emerald-500 shadow-xs shadow-emerald-500/50"
                    : "bg-zinc-400 dark:bg-zinc-600"
                }`}
              />
              <span>{isOnline ? "online" : "offline"}</span>
            </Badge>

            <span className="hidden xs:inline text-zinc-300 dark:text-zinc-700">·</span>

            {/* Agent label and activity state (§5.1, §6.2) */}
            <div className="flex items-center gap-2 shrink-0">
              <span className="text-xs sm:text-sm font-semibold text-zinc-900 dark:text-zinc-100">
                {agentLabel}
              </span>
              <ActivityDot
                workerStatus={worker.status}
                sessionStatus={headerSessionStatus}
                lastOutputUnixMs={liveStatus?.lastOutputUnixMs}
                endedAt={headerEndedAt}
                lastHeartbeatAt={worker.session?.last_heartbeat_at}
              />
            </div>
          </div>
        </div>

        {/* Tab Navigation (§5.2) */}
        <div className="flex items-center gap-1 border-b border-zinc-200 dark:border-zinc-800 text-xs sm:text-sm font-medium overflow-x-auto scrollbar-none -mx-3 px-3 sm:mx-0 sm:px-0">
          {(
            [
              { id: "terminal", label: "Terminal" },
              { id: "activity", label: "Activity" },
              { id: "sessions", label: `Sessions (${sessions.length})` },
              { id: "details", label: "Details" },
            ] as const
          ).map((tab) => (
            <button
              key={tab.id}
              type="button"
              data-testid={`tab-${tab.id}`}
              onClick={() => setTab(tab.id)}
              className={`border-b-2 px-3 py-2 sm:px-4 sm:py-2.5 transition-colors shrink-0 whitespace-nowrap ${
                activeTab === tab.id
                  ? "border-blue-600 font-bold text-blue-600 dark:border-blue-400 dark:text-blue-400"
                  : "border-transparent text-zinc-600 hover:border-zinc-300 hover:text-zinc-900 dark:text-zinc-400 dark:hover:border-zinc-700 dark:hover:text-zinc-200"
              }`}
            >
              {tab.label}
            </button>
          ))}
        </div>

        {/* Tab Content & Right Rail Layout (§5.3, U6) */}
        <div className="grid grid-cols-1 gap-4 sm:gap-6 lg:grid-cols-4">
          {/* Main workspace column */}
          <div className={`${activeTab === "terminal" ? "lg:col-span-3" : "lg:col-span-4"}`}>
            {/* 1. Terminal Tab */}
            {activeTab === "terminal" && (
              <div>
                {!isOnline ? (
                  /* Offline Panel (§5.2) */
                  <div
                    data-testid="offline-panel"
                    className="rounded-xl border border-zinc-200 bg-white p-8 text-center dark:border-zinc-800 dark:bg-zinc-900 shadow-sm"
                  >
                    <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-zinc-100 text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400">
                      <span className="h-3 w-3 rounded-full bg-zinc-400" />
                    </div>
                    <h3 className="mt-4 text-base font-semibold text-zinc-900 dark:text-zinc-100">
                      Worker is Offline
                    </h3>
                    <p className="mt-1 text-xs text-zinc-400 font-mono">
                      {worker.session?.last_heartbeat_at
                        ? `Last seen ${formatTimeAgo(new Date(worker.session.last_heartbeat_at).getTime())}`
                        : "Never connected"}
                      {worker.session?.end_reason &&
                        ` · ${formatEndReason(worker.session.end_reason)}`}
                    </p>
                    <p className="mt-4 text-sm text-zinc-600 dark:text-zinc-300 max-w-md mx-auto">
                      The agent keeps running in tmux on the machine; this reconnects by itself when
                      the worker comes back online.
                    </p>
                  </div>
                ) : liveSession ? (
                  /* Live Terminal View */
                  <TerminalView
                    key={liveSession.id}
                    sessionId={liveSession.id}
                    onStatusChange={(status: SessionStatus) =>
                      setStatusFrame({ sessionId: liveSession.id, status })
                    }
                  />
                ) : (
                  /* No Live Session Panel */
                  <div className="rounded-xl border border-dashed border-zinc-300 bg-white p-10 text-center dark:border-zinc-800 dark:bg-zinc-900">
                    <p className="text-sm font-medium text-zinc-800 dark:text-zinc-200">
                      No agent session is running on this machine.
                    </p>
                    {lastEndedSession && (
                      <p className="mt-1 text-xs text-zinc-400 font-mono">
                        Last session ({formatAgentLabel(lastEndedSession.agent_type)}) exited{" "}
                        {lastEndedSession.ended_at
                          ? formatTimeAgo(new Date(lastEndedSession.ended_at).getTime())
                          : "recently"}
                        .
                      </p>
                    )}
                  </div>
                )}
              </div>
            )}

            {/* 2. Activity Tab (§5.2) */}
            {activeTab === "activity" && (
              <div
                data-testid="activity-tab-content"
                className="rounded-xl border border-zinc-200 bg-white p-8 dark:border-zinc-800 dark:bg-zinc-900 shadow-sm"
              >
                <h3 className="text-base font-semibold text-zinc-900 dark:text-zinc-100">
                  Activity History
                </h3>
                <p className="mt-2 text-sm text-zinc-500 dark:text-zinc-400 font-mono">
                  Activity history arrives with B4.
                </p>
                <p className="mt-4 text-xs text-zinc-400">
                  Timeline of connects, disconnects with reasons, agent lifecycle, and byte counts
                  will populate here once backend Phase 2 lands.
                </p>
              </div>
            )}

            {/* 3. Sessions Tab (§5.2, U5) */}
            {activeTab === "sessions" && (
              <div
                data-testid="sessions-tab-content"
                className="overflow-hidden rounded-xl border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900 shadow-sm"
              >
                <div className="p-3.5 sm:p-4 border-b border-zinc-100 dark:border-zinc-800 flex items-center justify-between">
                  <h3 className="font-semibold text-sm text-zinc-900 dark:text-zinc-100">
                    Terminal Sessions
                  </h3>
                  <span className="text-xs text-zinc-400 font-mono">{sessions.length} total</span>
                </div>
                {sessions.length === 0 ? (
                  <div className="p-8 text-center text-sm text-zinc-400">
                    No terminal sessions recorded yet.
                  </div>
                ) : (
                  <>
                    {/* Mobile Card List for < sm */}
                    <div className="sm:hidden divide-y divide-zinc-100 dark:divide-zinc-800 font-mono">
                      {sessions.map((s) => {
                        const isLive = s.status === "running";
                        const startMs = new Date(s.started_at).getTime();
                        const endMs = s.ended_at ? new Date(s.ended_at).getTime() : undefined;
                        return (
                          <div key={s.id} className="p-3.5 space-y-2">
                            <div className="flex items-center justify-between text-xs">
                              <span className="font-sans font-semibold text-zinc-900 dark:text-zinc-100">
                                {formatAgentLabel(s.agent_type)}
                              </span>
                              {isLive ? (
                                <span className="inline-flex items-center gap-1.5 text-emerald-600 dark:text-emerald-400 font-medium">
                                  <span className="h-1.5 w-1.5 rounded-full bg-emerald-500 animate-pulse" />
                                  running
                                </span>
                              ) : (
                                <span className="text-zinc-400 text-[11px]">
                                  exited{" "}
                                  {s.ended_at ? formatTimeAgo(new Date(s.ended_at).getTime()) : ""}
                                </span>
                              )}
                            </div>
                            <div className="flex items-center justify-between text-[11px] text-zinc-500 dark:text-zinc-400">
                              <span className="text-zinc-700 dark:text-zinc-300 font-medium">
                                {s.tmux_name}
                              </span>
                              <span>{formatDuration(startMs, endMs)}</span>
                            </div>
                            <div className="flex items-center justify-between text-[11px] text-zinc-400 pt-0.5">
                              <span>
                                Started{" "}
                                {new Date(s.started_at).toLocaleTimeString([], {
                                  hour: "2-digit",
                                  minute: "2-digit",
                                })}
                              </span>
                              {isLive && (
                                <button
                                  type="button"
                                  onClick={() => setTab("terminal")}
                                  className="font-sans font-semibold text-xs text-blue-600 dark:text-blue-400 hover:underline"
                                >
                                  Open →
                                </button>
                              )}
                            </div>
                          </div>
                        );
                      })}
                    </div>

                    {/* Desktop Table for >= sm */}
                    <div className="hidden sm:block overflow-x-auto">
                      <table className="w-full text-left text-xs">
                        <thead className="border-b border-zinc-100 bg-zinc-50 dark:border-zinc-800 dark:bg-zinc-800/50 text-zinc-500 uppercase tracking-wider font-mono text-[10px]">
                          <tr>
                            <th className="px-4 py-3">Agent</th>
                            <th className="px-4 py-3">Tmux Name</th>
                            <th className="px-4 py-3">Started</th>
                            <th className="px-4 py-3">Status / Ended</th>
                            <th className="px-4 py-3">Duration</th>
                            <th className="px-4 py-3 text-right">Action</th>
                          </tr>
                        </thead>
                        <tbody className="divide-y divide-zinc-100 dark:divide-zinc-800 font-mono">
                          {sessions.map((s) => {
                            const isLive = s.status === "running";
                            const startMs = new Date(s.started_at).getTime();
                            const endMs = s.ended_at ? new Date(s.ended_at).getTime() : undefined;
                            return (
                              <tr
                                key={s.id}
                                className="hover:bg-zinc-50/50 dark:hover:bg-zinc-800/30"
                              >
                                <td className="px-4 py-3 font-sans font-medium text-zinc-900 dark:text-zinc-100">
                                  {formatAgentLabel(s.agent_type)}
                                </td>
                                <td className="px-4 py-3 text-zinc-500">{s.tmux_name}</td>
                                <td className="px-4 py-3 text-zinc-500">
                                  {new Date(s.started_at).toLocaleTimeString([], {
                                    hour: "2-digit",
                                    minute: "2-digit",
                                  })}
                                </td>
                                <td className="px-4 py-3">
                                  {isLive ? (
                                    <span className="inline-flex items-center gap-1.5 text-emerald-600 dark:text-emerald-400 font-medium">
                                      <span className="h-1.5 w-1.5 rounded-full bg-emerald-500 animate-pulse" />
                                      running
                                    </span>
                                  ) : (
                                    <span className="text-zinc-400">
                                      exited{" "}
                                      {s.ended_at
                                        ? formatTimeAgo(new Date(s.ended_at).getTime())
                                        : ""}
                                    </span>
                                  )}
                                </td>
                                <td className="px-4 py-3 text-zinc-500">
                                  {formatDuration(startMs, endMs)}
                                </td>
                                <td className="px-4 py-3 text-right font-sans">
                                  {isLive ? (
                                    <button
                                      type="button"
                                      onClick={() => setTab("terminal")}
                                      className="font-semibold text-blue-600 hover:text-blue-700 dark:text-blue-400 dark:hover:text-blue-300 transition-colors"
                                    >
                                      Open →
                                    </button>
                                  ) : (
                                    <span className="text-zinc-300 dark:text-zinc-700">—</span>
                                  )}
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                  </>
                )}
              </div>
            )}

            {/* 4. Details Tab (§5.2, U5) */}
            {activeTab === "details" && (
              <div data-testid="details-tab-content" className="space-y-4 sm:space-y-6">
                {/* Machine Facts */}
                <div className="rounded-xl border border-zinc-200 bg-white p-4 sm:p-6 dark:border-zinc-800 dark:bg-zinc-900 shadow-sm">
                  <h3 className="font-semibold text-sm text-zinc-900 dark:text-zinc-100 border-b border-zinc-100 dark:border-zinc-800 pb-3">
                    Machine Facts
                  </h3>
                  <dl className="mt-4 grid grid-cols-1 gap-x-6 gap-y-3 sm:gap-y-4 sm:grid-cols-2 text-xs">
                    <div>
                      <dt className="text-zinc-400 font-mono">Worker ID</dt>
                      <dd className="mt-1 flex items-center gap-2 font-mono text-zinc-900 dark:text-zinc-100">
                        <span className="truncate">{worker.id}</span>
                        <button
                          type="button"
                          onClick={copyWorkerId}
                          className="shrink-0 text-zinc-400 hover:text-zinc-600 dark:hover:text-zinc-200 transition-colors"
                          title="Copy ID"
                        >
                          {copiedId ? "✓" : "Copy"}
                        </button>
                      </dd>
                    </div>

                    <div>
                      <dt className="text-zinc-400 font-mono">Name</dt>
                      <dd className="mt-1 flex items-center gap-2 font-medium text-zinc-900 dark:text-zinc-100">
                        <WorkerAvatar icon={iconOf(worker)} size="sm" />
                        <span className="truncate" data-testid="details-worker-name">
                          {worker.display_name}
                        </span>
                        <button
                          type="button"
                          data-testid="details-rename-button"
                          onClick={() => setShowRenameDialog(true)}
                          className="shrink-0 text-xs font-normal text-zinc-400 underline hover:text-zinc-700 dark:hover:text-zinc-200"
                        >
                          Rename
                        </button>
                      </dd>
                    </div>

                    <div>
                      <dt className="text-zinc-400 font-mono">Host Name</dt>
                      <dd
                        data-testid="details-host-name"
                        className="mt-1 font-mono text-zinc-900 dark:text-zinc-100"
                      >
                        {worker.host_name}
                      </dd>
                    </div>

                    <div>
                      <dt className="text-zinc-400 font-mono">Operating System / Arch</dt>
                      <dd className="mt-1 text-zinc-900 dark:text-zinc-100 font-mono">
                        {worker.os} / {worker.architecture}
                      </dd>
                    </div>

                    <div>
                      <dt className="text-zinc-400 font-mono">Worker Version</dt>
                      <dd className="mt-1 text-zinc-900 dark:text-zinc-100 font-mono">
                        {worker.worker_version}
                      </dd>
                    </div>

                    <div>
                      <dt className="text-zinc-400 font-mono">CPUs</dt>
                      <dd className="mt-1 text-zinc-900 dark:text-zinc-100 font-mono">
                        {worker.capabilities.cpu_count} cores
                      </dd>
                    </div>

                    {worker.capabilities.memory_bytes > 0 && (
                      <div>
                        <dt className="text-zinc-400 font-mono">Memory</dt>
                        <dd className="mt-1 text-zinc-900 dark:text-zinc-100 font-mono">
                          {formatMemoryBytes(worker.capabilities.memory_bytes)}
                        </dd>
                      </div>
                    )}

                    <div>
                      <dt className="text-zinc-400 font-mono">Supported Agents</dt>
                      <dd className="mt-1 flex flex-wrap gap-1.5">
                        {worker.capabilities.agents.map((ag) => (
                          <Badge key={ag} variant="secondary" className="text-[10px] py-0 px-2">
                            {formatAgentLabel(ag)}
                          </Badge>
                        ))}
                      </dd>
                    </div>

                    <div>
                      <dt className="text-zinc-400 font-mono">First Seen</dt>
                      <dd className="mt-1 text-zinc-900 dark:text-zinc-100 font-mono">
                        {new Date(worker.first_seen_at).toLocaleString()}
                      </dd>
                    </div>
                  </dl>
                </div>

                {/* Connection History (§5.2 Phase 1) */}
                <div className="rounded-xl border border-zinc-200 bg-white p-4 sm:p-6 dark:border-zinc-800 dark:bg-zinc-900 shadow-sm">
                  <h3 className="font-semibold text-sm text-zinc-900 dark:text-zinc-100 border-b border-zinc-100 dark:border-zinc-800 pb-3">
                    Current Connection Session
                  </h3>
                  {worker.session ? (
                    <dl className="mt-4 grid grid-cols-1 gap-x-6 gap-y-3 sm:gap-y-4 sm:grid-cols-2 text-xs font-mono">
                      <div>
                        <dt className="text-zinc-400">Session ID</dt>
                        <dd className="mt-1 text-zinc-900 dark:text-zinc-100 truncate">
                          {worker.session.id}
                        </dd>
                      </div>
                      <div>
                        <dt className="text-zinc-400">Protocol Version</dt>
                        <dd className="mt-1 text-zinc-900 dark:text-zinc-100">
                          {worker.session.protocol_version}
                        </dd>
                      </div>
                      <div>
                        <dt className="text-zinc-400">Started</dt>
                        <dd className="mt-1 text-zinc-900 dark:text-zinc-100">
                          {new Date(worker.session.started_at).toLocaleString()}
                        </dd>
                      </div>
                      <div>
                        <dt className="text-zinc-400">Last Heartbeat</dt>
                        <dd className="mt-1 text-zinc-900 dark:text-zinc-100">
                          {formatTimeAgo(new Date(worker.session.last_heartbeat_at).getTime())}
                        </dd>
                      </div>
                      {worker.session.end_reason && (
                        <div>
                          <dt className="text-zinc-400">End Reason</dt>
                          <dd className="mt-1 text-rose-500 font-sans">
                            {formatEndReason(worker.session.end_reason)}
                          </dd>
                        </div>
                      )}
                    </dl>
                  ) : (
                    <p className="mt-4 text-xs text-zinc-400">
                      No active connection session recorded.
                    </p>
                  )}
                </div>

                {/* Danger Zone (§5.2 Revoke) */}
                <div className="rounded-xl border border-rose-200 bg-rose-50/50 p-4 sm:p-6 dark:border-rose-950 dark:bg-rose-950/20 shadow-sm">
                  <h3 className="font-semibold text-sm text-rose-900 dark:text-rose-200">
                    Danger Zone
                  </h3>
                  <p className="mt-1 text-xs text-rose-700/80 dark:text-rose-400">
                    Revoking this machine will invalidate its credential and terminate active
                    streams.
                  </p>
                  <div className="mt-4">
                    <Button
                      type="button"
                      variant="destructive"
                      size="sm"
                      data-testid="revoke-worker-button"
                      onClick={() => setShowRevokeDialog(true)}
                    >
                      Revoke this worker
                    </Button>
                  </div>
                </div>
              </div>
            )}
          </div>

          {/* Right Rail at ≥1024px (§5.3, U6) */}
          {activeTab === "terminal" && (
            <aside className="hidden lg:block lg:col-span-1 space-y-4">
              {/* Machine Card */}
              <div className="rounded-xl border border-zinc-200 bg-white p-4 shadow-sm dark:border-zinc-800 dark:bg-zinc-900 text-xs">
                <h4 className="font-semibold text-zinc-900 dark:text-zinc-100 text-xs uppercase tracking-wider text-zinc-400 font-mono">
                  Machine
                </h4>
                <div className="mt-3 space-y-2 font-mono">
                  <div className="flex justify-between">
                    <span className="text-zinc-500 dark:text-zinc-400">Platform</span>
                    <span className="text-zinc-900 dark:text-zinc-100 font-medium">
                      {worker.os}/{worker.architecture}
                    </span>
                  </div>
                  <div className="flex justify-between">
                    <span className="text-zinc-500 dark:text-zinc-400">CPU</span>
                    <span className="text-zinc-900 dark:text-zinc-100">
                      {worker.capabilities.cpu_count} CPU
                    </span>
                  </div>
                  <div className="flex justify-between">
                    <span className="text-zinc-500 dark:text-zinc-400">Worker</span>
                    <span className="text-zinc-900 dark:text-zinc-100">
                      {worker.worker_version}
                    </span>
                  </div>
                  <div className="flex justify-between">
                    <span className="text-zinc-500 dark:text-zinc-400">Uptime</span>
                    <span
                      className={
                        isOnline && worker.session?.started_at
                          ? "text-blue-600 dark:text-blue-400 font-semibold"
                          : "text-zinc-500 dark:text-zinc-400"
                      }
                    >
                      {isOnline && worker.session?.started_at
                        ? `connected ${formatDuration(new Date(worker.session.started_at).getTime())}`
                        : "offline"}
                    </span>
                  </div>
                </div>
              </div>

              {/* Recent Activity Card (§5.3) */}
              <div className="rounded-xl border border-zinc-200 bg-white p-4 shadow-sm dark:border-zinc-800 dark:bg-zinc-900 text-xs">
                <div className="flex items-center justify-between pb-2 border-b border-zinc-100 dark:border-zinc-800">
                  <h4 className="font-semibold uppercase tracking-wider text-zinc-500 dark:text-zinc-400 font-mono text-[11px]">
                    Recent Activity
                  </h4>
                  <button
                    type="button"
                    onClick={() => setTab("activity")}
                    className="text-xs text-blue-600 hover:text-blue-700 dark:text-blue-400 dark:hover:text-blue-300 font-semibold transition-colors"
                  >
                    All activity →
                  </button>
                </div>

                <div className="mt-3 space-y-2 text-xs">
                  {sessions.slice(0, 4).map((s) => (
                    <div
                      key={s.id}
                      className="flex items-center justify-between font-mono text-[11px]"
                    >
                      <span className="text-zinc-600 dark:text-zinc-400 truncate max-w-[130px]">
                        {formatAgentLabel(s.agent_type)}{" "}
                        {s.status === "running" ? "started" : "exited"}
                      </span>
                      <span className="text-zinc-400 shrink-0">
                        {new Date(s.started_at).toLocaleTimeString([], {
                          hour: "2-digit",
                          minute: "2-digit",
                        })}
                      </span>
                    </div>
                  ))}
                  {worker.session && (
                    <div className="flex items-center justify-between font-mono text-[11px]">
                      <span className="text-zinc-600 dark:text-zinc-400">worker connected</span>
                      <span className="text-zinc-400">
                        {new Date(worker.session.started_at).toLocaleTimeString([], {
                          hour: "2-digit",
                          minute: "2-digit",
                        })}
                      </span>
                    </div>
                  )}
                </div>
              </div>
            </aside>
          )}
        </div>
      </div>

      {/* Revoke Confirmation Dialog (§5.2, U5) */}
      <RenameWorkerDialog
        worker={worker}
        open={showRenameDialog}
        onOpenChange={setShowRenameDialog}
        onSave={handleRename}
      />

      <Dialog open={showRevokeDialog} onOpenChange={setShowRevokeDialog}>
        <DialogContent data-testid="revoke-confirm-dialog">
          <DialogHeader>
            <DialogTitle>Revoke this worker?</DialogTitle>
            <DialogDescription>
              The worker&apos;s credential will be revoked and its connection closed. The machine
              must be joined again with a new code to reconnect.
            </DialogDescription>
          </DialogHeader>

          <DialogFooter className="mt-4 gap-2">
            <Button
              type="button"
              variant="outline"
              onClick={() => setShowRevokeDialog(false)}
              disabled={revoking}
            >
              Cancel
            </Button>
            <Button
              type="button"
              variant="destructive"
              data-testid="confirm-revoke-button"
              onClick={handleRevoke}
              disabled={revoking}
            >
              {revoking ? "Revoking…" : "Revoke worker"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </AppShell>
  );
}
