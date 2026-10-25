"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { use, useCallback, useEffect, useMemo, useState } from "react";
import type { TerminalSession, Worker, WorkerUpdate } from "@ro/api-client";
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
import { formatAgentLabel } from "@/lib/agents";
import { type Account, getMe } from "@/lib/auth";
import { usePersistedToggle } from "@/lib/hooks/use-persisted-toggle";
import { formatDuration, formatEndReason, formatTimeAgo } from "@/lib/status";
import type { SessionStatus } from "@/lib/terminal-wire";
import {
  RAIL_KEY,
  RAIL_MIN_WIDTH_PX,
  railOpenByDefault,
  workspaceShortcut,
} from "@/lib/workspace-layout";
import { AppShell } from "../../components/app-shell";
import { RenameWorkerDialog } from "../../components/rename-worker-dialog";
import { DetailsTab } from "../../components/workspace/details-tab";
import { FocusBar } from "../../components/workspace/focus-bar";
import {
  type HeaderActivity,
  WorkspaceHeader,
  type WorkspaceTab,
} from "../../components/workspace/workspace-header";
import { WorkspaceRail } from "../../components/workspace/workspace-rail";
import { TerminalView } from "../../session-terminal";

const railDefault = () => railOpenByDefault(window.innerWidth);

// The page has one terminal; give it the keyboard after the layout changes.
function focusTerminal() {
  requestAnimationFrame(() => {
    document.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea")?.focus();
  });
}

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
  const [showRenameDialog, setShowRenameDialog] = useState(false);

  // Layout (§11.2): the rail is kept per browser; focus mode lasts the visit.
  const [railOpen, setRailOpen] = usePersistedToggle(RAIL_KEY, railDefault);
  const [focusMode, setFocusMode] = useState(false);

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

  // Focus mode needs a live terminal on screen; it ends when that goes.
  const liveSession = sessions.find((s) => s.status === "running") ?? null;
  const canFocus = activeTab === "terminal" && worker?.status === "online" && liveSession !== null;
  // Ended for good, not paused: a reconnect must not bring it back unasked.
  if (focusMode && !canFocus) setFocusMode(false);
  const inFocus = focusMode && canFocus;

  const toggleFocus = useCallback(() => {
    setFocusMode(!inFocus);
    focusTerminal();
  }, [inFocus]);

  // Shortcuts (§11.2); workspaceShortcut ignores keys typed into the terminal.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const shortcut = workspaceShortcut(e);
      if (
        shortcut === "rail" &&
        activeTab === "terminal" &&
        !inFocus &&
        railOpen !== null &&
        window.innerWidth >= RAIL_MIN_WIDTH_PX
      ) {
        e.preventDefault();
        setRailOpen(!railOpen);
      } else if (shortcut === "focus" && canFocus) {
        e.preventDefault();
        toggleFocus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [activeTab, canFocus, inFocus, railOpen, setRailOpen, toggleFocus]);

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
  const headerActivity: HeaderActivity = {
    sessionStatus: headerSessionStatus,
    lastOutputUnixMs: liveStatus?.lastOutputUnixMs,
    endedAt: liveSession?.ended_at ?? lastEndedSession?.ended_at,
  };

  const agentLabel = liveSession
    ? formatAgentLabel(liveSession.agent_type)
    : worker.capabilities.agents.length > 0
      ? formatAgentLabel(worker.capabilities.agents[0])
      : "No agent";

  const showLiveTerminal = isOnline && liveSession !== null;
  const showRail = activeTab === "terminal" && !inFocus && railOpen === true;

  // The tree keeps its shape in and out of focus mode, so the terminal is
  // never remounted and keeps its connection and scrollback.
  return (
    <AppShell
      account={account}
      currentWorkerId={worker.id}
      onWorkerAdded={loadWorkerData}
      layout={inFocus ? "focus" : "workspace"}
    >
      <div className={`flex min-h-0 flex-1 flex-col ${inFocus ? "" : "gap-3 sm:gap-4"}`}>
        {inFocus ? (
          <FocusBar
            worker={worker}
            agentLabel={agentLabel}
            activity={headerActivity}
            onExit={toggleFocus}
          />
        ) : (
          <WorkspaceHeader
            worker={worker}
            agentLabel={agentLabel}
            activity={headerActivity}
            activeTab={activeTab}
            sessionCount={sessions.length}
            onTabChange={setTab}
            onRename={() => setShowRenameDialog(true)}
            rail={
              activeTab === "terminal"
                ? { open: railOpen === true, onToggle: () => setRailOpen(railOpen !== true) }
                : null
            }
            onEnterFocus={canFocus ? toggleFocus : null}
          />
        )}

        {/* 1. Terminal Tab: the terminal fills the height (§11.2) */}
        {activeTab === "terminal" && (
          <div
            className={`flex gap-4 ${
              showLiveTerminal
                ? inFocus
                  ? "min-h-0 flex-1"
                  : "min-h-[360px] flex-1"
                : "items-start"
            }`}
          >
            {!isOnline ? (
              /* Offline Panel (§5.2) */
              <div
                data-testid="offline-panel"
                className="min-w-0 flex-1 rounded-xl border border-zinc-200 bg-white p-8 text-center dark:border-zinc-800 dark:bg-zinc-900 shadow-sm"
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
                  {worker.session?.end_reason && ` · ${formatEndReason(worker.session.end_reason)}`}
                </p>
                <p className="mt-4 text-sm text-zinc-600 dark:text-zinc-300 max-w-md mx-auto">
                  The agent keeps running in tmux on the machine; this reconnects by itself when the
                  worker comes back online.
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
                className={
                  inFocus
                    ? "flex-1"
                    : "flex-1 rounded-xl border border-zinc-200 dark:border-zinc-800"
                }
              />
            ) : (
              /* No Live Session Panel */
              <div className="min-w-0 flex-1 rounded-xl border border-dashed border-zinc-300 bg-white p-10 text-center dark:border-zinc-800 dark:bg-zinc-900">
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

            {showRail && (
              <WorkspaceRail
                worker={worker}
                sessions={sessions}
                onShowActivity={() => setTab("activity")}
              />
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
              Timeline of connects, disconnects with reasons, agent lifecycle, and byte counts will
              populate here once backend Phase 2 lands.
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
                          <tr key={s.id} className="hover:bg-zinc-50/50 dark:hover:bg-zinc-800/30">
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
                                  {s.ended_at ? formatTimeAgo(new Date(s.ended_at).getTime()) : ""}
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
          <DetailsTab
            worker={worker}
            onRename={() => setShowRenameDialog(true)}
            onRevoke={() => setShowRevokeDialog(true)}
          />
        )}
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
