"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { use, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { TerminalRequest, TerminalSession, Worker, WorkerUpdate } from "@ro/api-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@ro/ui";

import { ApiError } from "@ro/api-client";
import { api } from "@/lib/api";
import { agentActivity } from "@/lib/agent-activity";
import {
  type AgentTab,
  buildAgentTabs,
  homeEndRequests,
  requestsForActivity,
  requestsInView,
} from "@/lib/agent-tabs";
import { formatAgentLabel, homeLabel } from "@/lib/agents";
import { type Account, getMe } from "@/lib/auth";
import { EXPLORER_KEY, EXPLORER_PANEL_MIN_WIDTH_PX } from "@/lib/file-browser";
import { useContextSlot } from "@/lib/hooks/use-context-slot";
import { useFileTree } from "@/lib/hooks/use-file-tree";
import { useMediaQuery } from "@/lib/hooks/use-media-query";
import { usePersistedToggle } from "@/lib/hooks/use-persisted-toggle";
import {
  VIEW_SAVE_MS,
  restoredPanel,
  restoredTab,
  viewKey,
  viewToSave,
} from "@/lib/workspace-view";
import type { SessionStatus } from "@/lib/terminal-wire";
import type { RestartTrack } from "@/lib/worker-controls";
import {
  RAIL_KEY,
  RAIL_MIN_WIDTH_PX,
  railOpenByDefault,
  workspaceShortcut,
} from "@/lib/workspace-layout";
import { AppShell } from "../../components/app-shell";
import { RenameWorkerDialog } from "../../components/rename-worker-dialog";
import { ActivityTab } from "../../components/workspace/activity-tab";
import {
  AgentTabsStoreProvider,
  useAgentTabsStore,
} from "../../components/workspace/agent-tabs-store-provider";
import { tabLabel } from "../../components/workspace/agent-tab-strip";
import { DetailsTab } from "../../components/workspace/details-tab";
import { FocusBar } from "../../components/workspace/focus-bar";
import { HomeEndBanner } from "../../components/workspace/home-end-banner";
import { SessionsTab } from "../../components/workspace/sessions-tab";
import { TerminalTab } from "../../components/workspace/terminal-tab";
import {
  type HeaderActivity,
  WorkspaceHeader,
  type WorkspaceTab,
} from "../../components/workspace/workspace-header";
import { WorkspaceRail } from "../../components/workspace/workspace-rail";

const railDefault = () => railOpenByDefault(window.innerWidth);
const explorerDefault = () => true;
const WIDE_QUERY = `(min-width: ${EXPLORER_PANEL_MIN_WIDTH_PX}px)`;

/** After a command, look again sooner than the 5 s poll: a start takes about a second. */
const FOLLOW_UP_MS = [800, 2500];

// The page has one terminal; give it the keyboard after the layout changes.
function focusTerminal() {
  requestAnimationFrame(() => {
    document.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea")?.focus();
  });
}

export default function WorkerWorkspacePage({ params }: { params: Promise<{ id: string }> }) {
  const { id: workerId } = use(params);
  return (
    <AgentTabsStoreProvider workerId={workerId}>
      <WorkerWorkspace workerId={workerId} />
    </AgentTabsStoreProvider>
  );
}

function WorkerWorkspace({ workerId }: { workerId: string }) {
  const router = useRouter();
  const searchParams = useSearchParams();

  const [account, setAccount] = useState<Account | null>(null);
  const [authChecked, setAuthChecked] = useState(false);
  const [worker, setWorker] = useState<Worker | null>(null);
  const [sessions, setSessions] = useState<TerminalSession[]>([]);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  // The agent tabs (D-035): which is selected and what each waits for. A
  // refusal dismissed here stays dismissed in this browser after a reload,
  // and so does what the Home agent opened (D-046), for its "by Home".
  const tabsState = useAgentTabsStore((state) => state.tabs);
  const dispatch = useAgentTabsStore((state) => state.dispatch);
  // The Home agent's end requests answered here, hidden before the next poll drops them.
  const [answered, setAnswered] = useState<string[]>([]);
  // The last status frame of each session the terminal has shown, by id, so
  // a frame from an ended session never describes the next one.
  const [frames, setFrames] = useState<Record<string, SessionStatus>>({});

  // A restart the worker panel follows (D-057), kept here so it survives
  // the panel moving between the rail and the Details tab.
  const [restartTrack, setRestartTrack] = useState<RestartTrack | null>(null);

  // Revoke dialog state
  const [showRevokeDialog, setShowRevokeDialog] = useState(false);
  const [revoking, setRevoking] = useState(false);
  // Remove dialog state (D-060): the refusal, when the server gave one.
  const [showRemoveDialog, setShowRemoveDialog] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [removeError, setRemoveError] = useState<{ code: string; text: string } | null>(null);
  const [showRenameDialog, setShowRenameDialog] = useState(false);

  // Layout (§11.2): the rail is kept per browser; focus mode lasts the visit.
  const [railOpen, setRailOpen] = usePersistedToggle(RAIL_KEY, railDefault);
  const [focusMode, setFocusMode] = useState(false);
  // The Explorer (spec §4.6): a panel from 1024 px, kept per browser like the
  // rail; below that a drawer the Files button opens. Listings last the visit.
  const [explorerOpen, setExplorerOpen] = usePersistedToggle(EXPLORER_KEY, explorerDefault);
  const wide = useMediaQuery(WIDE_QUERY);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const fileTree = useFileTree(workerId);
  // The context slot (D-069): uploads go on while the owner looks at other tabs.
  const contextSlot = useContextSlot(workerId);
  // The drawer belongs to narrow screens; widening the window ends it.
  if (wide && drawerOpen) setDrawerOpen(false);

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

  // Workspace memory (D-078): the first answer selects the tab and panel the
  // owner last chose, on any device; later changes are saved. A panel in the
  // URL wins over the remembered one.
  const initialPanel = useRef(searchParams.get("tab"));
  const restored = useRef(false);
  const savedView = useRef("");
  const [viewReady, setViewReady] = useState(false);

  // Polls can overlap (the interval, a follow-up after a command); only the
  // newest answer counts, so an older one never undoes a newer one.
  const pollSeq = useRef(0);
  const appliedSeq = useRef(0);

  // A file dropped where nothing takes it would open in place of this page,
  // ending its uploads and terminals. The Context section's targets take
  // their own drops first (D-069).
  useEffect(() => {
    const guard = (e: DragEvent) => {
      if (
        e.defaultPrevented ||
        !e.dataTransfer ||
        !Array.from(e.dataTransfer.types).includes("Files")
      )
        return;
      e.preventDefault();
      if (e.type === "dragover") e.dataTransfer.dropEffect = "none";
    };
    window.addEventListener("dragover", guard);
    window.addEventListener("drop", guard);
    return () => {
      window.removeEventListener("dragover", guard);
      window.removeEventListener("drop", guard);
    };
  }, []);

  // Load worker & sessions
  const loadWorkerData = useCallback(async () => {
    if (document.visibilityState === "hidden") return;
    const seq = ++pollSeq.current;
    try {
      // A failed sessions poll keeps the previous list: dropping it would
      // unmount the live terminal and lose its scrollback.
      const [w, s] = await Promise.all([
        api.getWorker(workerId),
        api.listWorkerSessions(workerId).catch(() => null),
      ]);
      if (seq < appliedSeq.current) return;
      appliedSeq.current = seq;
      setWorker(w);
      if (s !== null) {
        setSessions(s);
        dispatch({
          type: "polled",
          sessions: s,
          requests: w.terminal_requests ?? [],
          nowMs: Date.now(),
        });
        if (!restored.current) {
          restored.current = true;
          savedView.current = viewKey(w.view);
          const tab = restoredTab(w.view, s);
          if (tab) dispatch({ type: "select", key: tab });
          const panel = restoredPanel(w.view, initialPanel.current);
          if (panel) {
            router.replace(`/workers/${encodeURIComponent(workerId)}?tab=${panel}`, {
              scroll: false,
            });
          }
          setViewReady(true);
        }
      }
      setNotFound(false);
      setLoadFailed(false);
    } catch (err: unknown) {
      if (seq < appliedSeq.current) return;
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
  }, [dispatch, router, workerId]);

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

  const followUps = useRef<ReturnType<typeof setTimeout>[]>([]);
  useEffect(() => {
    const timers = followUps.current;
    return () => timers.forEach(clearTimeout);
  }, []);
  const refreshSoon = () => {
    followUps.current.push(...FOLLOW_UP_MS.map((ms) => setTimeout(loadWorkerData, ms)));
  };

  // An update request was answered (D-056): ask for the worker again at once
  // and a few times soon, since an install ends with a restart and a reconnect.
  const updateChanged = () => {
    void loadWorkerData();
    refreshSoon();
  };
  const controls = { sessions, restart: restartTrack, onRestartTrack: setRestartTrack };

  // Commands (D-035). Each answers 202, sent but not done; the polls show
  // the result. Errors reach the dialog or button that sent them.
  const startAgent = async (agentType: string, directory: string) => {
    const request = await api.startTerminal(workerId, { agent_type: agentType, directory });
    dispatch({ type: "sent", request, sessions, nowMs: Date.now(), select: true });
    refreshSoon();
  };
  const restartAgent = async (session: TerminalSession, agentType: string, directory?: string) => {
    const request = await api.restartTerminal(
      session.id,
      directory ? { agent_type: agentType, directory } : { agent_type: agentType },
    );
    dispatch({ type: "sent", request, sessions, nowMs: Date.now(), select: true });
    refreshSoon();
  };
  const startHome = async (agentType: string) => {
    const request = await api.startTerminal(workerId, { agent_type: agentType, role: "home" });
    dispatch({ type: "sent", request, sessions, nowMs: Date.now(), select: true });
    refreshSoon();
  };
  // End it or Keep, for the Home agent's end request (D-046). An allowed end
  // is followed like the page's own, so its tab closes rather than stays.
  const answerEnd = async (r: TerminalRequest, allow: boolean) => {
    if (allow) {
      const request = await api.allowTerminalRequest(r.id);
      dispatch({ type: "sent", request, sessions, nowMs: Date.now(), select: false });
    } else {
      await api.denyTerminalRequest(r.id);
    }
    setAnswered((prev) => [...prev, r.id].slice(-50));
    refreshSoon();
  };
  const endAgent = async (session: TerminalSession) => {
    const request = await api.endTerminal(session.id);
    dispatch({ type: "sent", request, sessions, nowMs: Date.now(), select: false });
    refreshSoon();
  };
  // Names a tab (D-078): shown at once, put back if the control plane refuses.
  const renameAgent = async (session: TerminalSession, title: string | null) => {
    const before = session.title ?? null;
    const show = (t: string | null) =>
      setSessions((prev) => prev.map((x) => (x.id === session.id ? { ...x, title: t } : x)));
    show(title);
    try {
      const saved = await api.renameTerminal(session.id, title);
      show(saved.title ?? null);
      void loadWorkerData();
    } catch (err) {
      show(before);
      const detail = err instanceof ApiError ? err.problem?.detail : undefined;
      throw new Error(
        detail
          ? `The tab could not be renamed: ${detail}`
          : "The tab could not be renamed. Try again.",
      );
    }
  };
  const closeTab = (tab: AgentTab) => {
    if (tab.failed) dispatch({ type: "dismiss", requestId: tab.failed.request.id });
    dispatch({ type: "close", key: tab.key });
  };
  const onStatus = useCallback((sessionId: string, status: SessionStatus) => {
    setFrames((prev) => ({ ...prev, [sessionId]: status }));
  }, []);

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

  // Remove (D-060): 204, or 404 when it is already gone, ends on the fleet.
  // A refusal stays in the dialog and says why.
  const handleRemove = async () => {
    if (!worker) return;
    setRemoving(true);
    setRemoveError(null);
    try {
      await api.removeWorker(worker.id);
      router.push("/");
      return;
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        router.push("/");
        return;
      }
      const code = err instanceof ApiError ? err.problem?.code : undefined;
      if (code === "worker_online") {
        setRemoveError({
          code,
          text: "This worker reconnected, so it can't be removed. Stop ro-worker on the machine, or revoke it, first.",
        });
        void loadWorkerData();
      } else if (code === "executions_unended") {
        setRemoveError({
          code,
          text: "A run is still open on this worker. It can be removed once every run on it has ended.",
        });
      } else {
        console.error("Failed to remove worker", err);
        setRemoveError({ code: "failed", text: "The worker could not be removed. Try again." });
      }
    }
    setRemoving(false);
  };

  // The dialog or editor shows the server's error; the saved worker replaces
  // ours, and a poll already on its way can no longer put the old one back.
  const saveWorker = async (update: WorkerUpdate) => {
    const saved = await api.updateWorker(workerId, update);
    appliedSeq.current = ++pollSeq.current;
    setWorker(saved);
  };
  const handleRename = async (update: WorkerUpdate) => {
    await saveWorker(update);
    setShowRenameDialog(false);
  };

  // The selected agent tab, and its terminal if one runs.
  const requests = requestsInView(tabsState, worker?.terminal_requests ?? [], sessions);
  const view = buildAgentTabs(tabsState, sessions, worker?.terminal_requests ?? []);
  const selected = view.selected;
  const selectedSession = selected?.session ?? null;
  const liveSession = selected?.state === "live" ? selectedSession : null;

  // Saves the selected tab and panel once they settle, for every device (D-078).
  const selectedTmux = selected?.tmuxName ?? null;
  useEffect(() => {
    if (!viewReady) return;
    const next = viewToSave(selectedTmux, activeTab);
    if (!next || viewKey(next) === savedView.current) return;
    const timer = setTimeout(() => {
      savedView.current = viewKey(next);
      api.setWorkerView(workerId, next).catch(() => {
        savedView.current = "";
      });
    }, VIEW_SAVE_MS);
    return () => clearTimeout(timer);
  }, [viewReady, selectedTmux, activeTab, workerId]);

  // Only the selected tab's terminal is open. Frames from an earlier visit
  // to another tab are stale; its terminal sends a fresh one when it opens.
  const selectTab = (key: string) => {
    if (key === selected?.key) return;
    setFrames({});
    dispatch({ type: "select", key });
  };

  // Focus mode needs a live terminal on screen; it ends when that goes.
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

  const liveFrame = liveSession ? frames[liveSession.id] : undefined;

  // The header's session: the selected tab's, live or last ended.
  // A STATE_EXITED frame wins over a poll that has not caught up yet.
  const headerActivity: HeaderActivity = {
    sessionStatus:
      liveFrame?.state === "STATE_EXITED"
        ? "exited"
        : liveSession
          ? "running"
          : selectedSession
            ? "exited"
            : null,
    lastOutputUnixMs: liveFrame?.lastOutputUnixMs,
    endedAt: selectedSession?.ended_at,
    // An agent not running yet is neither idle nor exited.
    note:
      worker.status !== "online" || !selected || liveSession
        ? undefined
        : selected.pending
          ? "starting…"
          : selected.state === "refused"
            ? "not started"
            : selected.state === "lost"
              ? "no answer"
              : undefined,
  };

  const agentLabel = selected
    ? selected.slot === "home"
      ? homeLabel(selected.agentType)
      : formatAgentLabel(selected.agentType)
    : worker.capabilities.agents.length > 0
      ? formatAgentLabel(worker.capabilities.agents[0])
      : "No agent";

  const activity = agentActivity(
    sessions,
    requestsForActivity(tabsState, worker.terminal_requests ?? []),
    worker,
    new Set(tabsState.byHome),
  );
  const homeEnds = homeEndRequests(worker.terminal_requests ?? []).filter(
    (r) => !answered.includes(r.id),
  );
  const showRail = activeTab === "terminal" && !inFocus && railOpen === true;
  const explorerMode =
    activeTab !== "terminal" || inFocus || wide === null
      ? null
      : wide
        ? explorerOpen === true
          ? "panel"
          : null
        : drawerOpen
          ? "drawer"
          : null;

  // Shows a session's tab, from the Sessions tab.
  const openSession = (s: TerminalSession) => {
    selectTab(s.tmux_name);
    setTab("terminal");
  };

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
            agentLabel={selected ? tabLabel(selected) : agentLabel}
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
            explorer={
              activeTab === "terminal"
                ? {
                    open: explorerOpen === true,
                    onToggle: () => setExplorerOpen(explorerOpen !== true),
                    onOpenDrawer: () => setDrawerOpen(true),
                  }
                : null
            }
            onEnterFocus={canFocus ? toggleFocus : null}
          />
        )}

        {/* The Home agent asks before it ends an agent (D-046), on every tab. */}
        {worker.status === "online" && (
          <HomeEndBanner requests={homeEnds} sessions={sessions} onAnswer={answerEnd} />
        )}

        {/* 1. Terminal tab: a tab per agent over the terminal (§4.9, §11.2) */}
        {activeTab === "terminal" && (
          <TerminalTab
            worker={worker}
            sessions={sessions}
            tabs={view.tabs}
            selected={selected}
            requests={requests}
            frames={frames}
            inFocus={inFocus}
            rail={
              showRail && (
                <WorkspaceRail
                  worker={worker}
                  activity={activity}
                  onShowActivity={() => setTab("activity")}
                  onUpdateChanged={updateChanged}
                  controls={controls}
                  onSaveNotes={saveWorker}
                />
              )
            }
            explorer={{
              mode: explorerMode,
              tree: fileTree,
              lastOutputUnixMs: liveFrame?.lastOutputUnixMs,
              onClose: () =>
                explorerMode === "drawer" ? setDrawerOpen(false) : setExplorerOpen(false),
            }}
            context={contextSlot}
            onSelect={selectTab}
            onStart={startAgent}
            onStartHome={startHome}
            onRestart={restartAgent}
            onEnd={endAgent}
            onDismiss={(requestId) => dispatch({ type: "dismiss", requestId })}
            onClose={closeTab}
            onStatus={onStatus}
            onRename={renameAgent}
          />
        )}

        {/* 2. Activity tab (§4.9, §5.2) */}
        {activeTab === "activity" && <ActivityTab lines={activity} />}

        {/* 3. Sessions tab (§5.2, U5) */}
        {activeTab === "sessions" && (
          <SessionsTab
            worker={worker}
            sessions={sessions}
            requests={requests}
            onOpen={openSession}
            onStartAgain={async (s) => {
              await restartAgent(s, s.agent_type);
              setTab("terminal");
            }}
          />
        )}

        {/* 4. Details Tab (§5.2, U5) */}
        {activeTab === "details" && (
          <DetailsTab
            worker={worker}
            onRename={() => setShowRenameDialog(true)}
            onRevoke={() => setShowRevokeDialog(true)}
            onRemove={() => {
              setRemoveError(null);
              setShowRemoveDialog(true);
            }}
            onUpdateChanged={updateChanged}
            controls={controls}
            onSaveNotes={saveWorker}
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

      {/* Remove Confirmation Dialog (D-060) */}
      <Dialog
        open={showRemoveDialog}
        onOpenChange={(open) => {
          if (!removing) setShowRemoveDialog(open);
        }}
      >
        <DialogContent data-testid="remove-confirm-dialog">
          <DialogHeader>
            <DialogTitle className="break-words">Remove {worker.display_name}?</DialogTitle>
            <DialogDescription>
              It disappears from your fleet and can no longer connect. Its history is kept. If the
              machine joins again, it comes back with its history.
            </DialogDescription>
          </DialogHeader>

          {/* "It reconnected" no longer holds once the poll sees it offline again. */}
          {removeError && !(removeError.code === "worker_online" && worker.status === "offline") ? (
            <p
              role="alert"
              data-testid="remove-worker-error"
              className="rounded-md border border-rose-200 bg-rose-50 px-3 py-2 text-sm text-rose-800 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-200"
            >
              {removeError.text}
            </p>
          ) : (
            worker.status !== "offline" && (
              // The worker came online while the dialog was open (the page polls).
              <p
                role="status"
                data-testid="remove-worker-online-hint"
                className="text-sm text-zinc-600 dark:text-zinc-400"
              >
                This worker is online. Stop ro-worker on the machine, or revoke it, to remove it.
              </p>
            )
          )}

          <DialogFooter className="mt-4 gap-2">
            <Button
              type="button"
              variant="outline"
              data-testid="cancel-remove-button"
              onClick={() => setShowRemoveDialog(false)}
              disabled={removing}
            >
              Cancel
            </Button>
            <Button
              type="button"
              variant="destructive"
              data-testid="confirm-remove-button"
              onClick={handleRemove}
              disabled={removing || worker.status !== "offline"}
            >
              {removing ? "Removing…" : "Remove"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </AppShell>
  );
}
