"use client";

import { useRouter, useSearchParams } from "next/navigation";
import { use, useCallback, useMemo, useState } from "react";
import type { TerminalSession, WorkerPanel } from "@ro/api-client";

import { agentActivity } from "@/lib/agent-activity";
import {
  type AgentTab,
  buildAgentTabs,
  homeEndRequests,
  requestsForActivity,
  requestsInView,
} from "@/lib/agent-tabs";
import { useAgentCommands } from "@/lib/hooks/use-agent-commands";
import { useContextSlot } from "@/lib/hooks/use-context-slot";
import { useFileDropGuard } from "@/lib/hooks/use-file-drop-guard";
import { useFileTree } from "@/lib/hooks/use-file-tree";
import { useSignedIn } from "@/lib/hooks/use-signed-in";
import { useWorker } from "@/lib/hooks/use-worker";
import { useWorkspaceLayout } from "@/lib/hooks/use-workspace-layout";
import { useRestoreWorkspaceView, useSaveWorkspaceView } from "@/lib/hooks/use-workspace-view";
import type { SessionStatus } from "@/lib/terminal-wire";
import type { RestartTrack } from "@/lib/worker-controls";
import { headerActivity, headerAgentLabel } from "@/lib/workspace-header";
import { AppShell } from "../../components/app-shell";
import { ActivityTab } from "../../components/workspace/activity-tab";
import {
  AgentTabsStoreProvider,
  useAgentTabsStore,
} from "../../components/workspace/agent-tabs-store-provider";
import { DetailsTab } from "../../components/workspace/details-tab";
import { HomeEndBanner } from "../../components/workspace/home-end-banner";
import { SessionsTab } from "../../components/workspace/sessions-tab";
import { TerminalTab } from "../../components/workspace/terminal-tab";
import {
  WorkerLoadError,
  WorkerNotFound,
  WorkspaceLoading,
} from "../../components/workspace/worker-load-states";
import { type WorkerDialog, WorkerDialogs } from "../../components/workspace/worker-dialogs";
import type { WorkspaceTab } from "../../components/workspace/workspace-header";
import { WorkspaceRail } from "../../components/workspace/workspace-rail";
import { WorkspaceTop } from "../../components/workspace/workspace-top";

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
  const workerPath = `/workers/${encodeURIComponent(workerId)}`;
  const account = useSignedIn(`/workers/${workerId}`);

  // The agent tabs (D-035): which is selected and what each waits for. A
  // refusal dismissed here stays dismissed in this browser after a reload,
  // and so does what the Home agent opened (D-046), for its "by Home".
  const tabsState = useAgentTabsStore((state) => state.tabs);
  const dispatch = useAgentTabsStore((state) => state.dispatch);
  // The last status frame of each session the terminal has shown, by id, so
  // a frame from an ended session never describes the next one.
  const [frames, setFrames] = useState<Record<string, SessionStatus>>({});
  // A restart the worker panel follows (D-057), kept here so it survives
  // the panel moving between the rail and the Details tab.
  const [restartTrack, setRestartTrack] = useState<RestartTrack | null>(null);
  const [dialog, setDialog] = useState<WorkerDialog | null>(null);
  const fileTree = useFileTree(workerId);
  // The context slot (D-069): uploads go on while the owner looks at other tabs.
  const contextSlot = useContextSlot(workerId);
  useFileDropGuard();

  // Active tab from query param (?tab=)
  const activeTab: WorkspaceTab = useMemo(() => {
    const t = searchParams.get("tab");
    return t === "activity" || t === "sessions" || t === "details" ? t : "terminal";
  }, [searchParams]);
  const setTab = (tab: WorkspaceTab) =>
    router.replace(tab === "terminal" ? workerPath : `${workerPath}?tab=${tab}`, { scroll: false });

  const view = useRestoreWorkspaceView({
    urlPanel: searchParams.get("tab"),
    onSelectTab: useCallback((key: string) => dispatch({ type: "select", key }), [dispatch]),
    onOpenPanel: useCallback(
      (panel: WorkerPanel) => router.replace(`${workerPath}?tab=${panel}`, { scroll: false }),
      [router, workerPath],
    ),
  });
  const data = useWorker(workerId, (w, s) => {
    dispatch({
      type: "polled",
      sessions: s,
      requests: w.terminal_requests ?? [],
      nowMs: Date.now(),
    });
    view.restore(w, s);
  });
  const { worker, sessions, reload, refreshSoon, saveWorker } = data;
  const commands = useAgentCommands({
    workerId,
    sessions,
    setSessions: data.setSessions,
    dispatch,
    reload,
    refreshSoon,
  });

  // An update request was answered (D-056): ask for the worker again at once
  // and a few times soon, since an install ends with a restart and a reconnect.
  const updateChanged = () => {
    void reload();
    refreshSoon();
  };
  const controls = { sessions, restart: restartTrack, onRestartTrack: setRestartTrack };

  // The selected agent tab, and its terminal if one runs.
  const requests = requestsInView(tabsState, worker?.terminal_requests ?? [], sessions);
  const tabs = buildAgentTabs(tabsState, sessions, worker?.terminal_requests ?? []);
  const selected = tabs.selected;
  const liveSession = selected?.state === "live" ? (selected.session ?? null) : null;
  useSaveWorkspaceView(workerId, view, selected?.tmuxName ?? null, activeTab);

  // Focus mode needs a live terminal on screen; it ends when that goes.
  const layout = useWorkspaceLayout({
    terminalTab: activeTab === "terminal",
    canFocus: activeTab === "terminal" && worker?.status === "online" && liveSession !== null,
  });
  const { inFocus, railOpen } = layout;

  // Only the selected tab's terminal is open. Frames from an earlier visit
  // to another tab are stale; its terminal sends a fresh one when it opens.
  const selectTab = (key: string) => {
    if (key === selected?.key) return;
    setFrames({});
    dispatch({ type: "select", key });
  };
  const closeTab = (tab: AgentTab) => {
    if (tab.failed) dispatch({ type: "dismiss", requestId: tab.failed.request.id });
    dispatch({ type: "close", key: tab.key });
  };
  const onStatus = useCallback((sessionId: string, status: SessionStatus) => {
    setFrames((prev) => ({ ...prev, [sessionId]: status }));
  }, []);
  // Shows a session's tab, from the Sessions tab.
  const openSession = (s: TerminalSession) => {
    selectTab(s.tmux_name);
    setTab("terminal");
  };

  // Revoke's dialog says when it fails; once revoked or removed (204, or 404
  // when already gone) the worker is gone, so the fleet. A refusal to remove
  // stays in its dialog and says why.
  const leaveAfter = (action: () => Promise<void>) => async () => {
    await action();
    router.push("/");
  };

  if (account === undefined || (data.loading && !worker && !data.notFound)) {
    return <WorkspaceLoading />;
  }
  if (account === null) return null;
  if (data.notFound) {
    return (
      <AppShell account={account}>
        <WorkerNotFound />
      </AppShell>
    );
  }
  if (!worker) {
    return (
      <AppShell account={account}>
        <WorkerLoadError loadFailed={data.loadFailed} onRetry={reload} />
      </AppShell>
    );
  }

  const liveFrame = liveSession ? frames[liveSession.id] : undefined;
  const activity = headerActivity({
    workerStatus: worker.status,
    selected,
    liveSession,
    liveFrame,
  });
  const agentLabel = headerAgentLabel(selected, worker.capabilities.agents);
  const lines = agentActivity(
    sessions,
    requestsForActivity(tabsState, worker.terminal_requests ?? []),
    worker,
    new Set(tabsState.byHome),
  );
  const homeEnds = homeEndRequests(worker.terminal_requests ?? []).filter(
    (r) => !commands.answered.includes(r.id),
  );
  const showRail = activeTab === "terminal" && !inFocus && railOpen === true;

  // The tree keeps its shape in and out of focus mode, so the terminal is
  // never remounted and keeps its connection and scrollback.
  return (
    <AppShell
      account={account}
      currentWorkerId={worker.id}
      onWorkerAdded={reload}
      layout={inFocus ? "focus" : "workspace"}
    >
      <div className={`flex min-h-0 flex-1 flex-col ${inFocus ? "" : "gap-3 sm:gap-4"}`}>
        <WorkspaceTop
          worker={worker}
          layout={layout}
          selected={selected}
          agentLabel={agentLabel}
          activity={activity}
          activeTab={activeTab}
          sessionCount={sessions.length}
          onTabChange={setTab}
          onRename={() => setDialog("rename")}
        />

        {/* The Home agent asks before it ends an agent (D-046), on every tab. */}
        {worker.status === "online" && (
          <HomeEndBanner requests={homeEnds} sessions={sessions} onAnswer={commands.answerEnd} />
        )}

        {/* 1. Terminal tab: a tab per agent over the terminal (§4.9, §11.2) */}
        {activeTab === "terminal" && (
          <TerminalTab
            worker={worker}
            sessions={sessions}
            tabs={tabs.tabs}
            selected={selected}
            requests={requests}
            frames={frames}
            inFocus={inFocus}
            rail={
              showRail && (
                <WorkspaceRail
                  worker={worker}
                  activity={lines}
                  onShowActivity={() => setTab("activity")}
                  onUpdateChanged={updateChanged}
                  controls={controls}
                  onSaveNotes={saveWorker}
                />
              )
            }
            explorer={{
              mode: layout.explorerMode,
              tree: fileTree,
              lastOutputUnixMs: liveFrame?.lastOutputUnixMs,
              onClose: () =>
                layout.explorerMode === "drawer"
                  ? layout.setDrawerOpen(false)
                  : layout.setExplorerOpen(false),
            }}
            context={contextSlot}
            onSelect={selectTab}
            onStart={commands.start}
            onStartHome={commands.startHome}
            onRestart={commands.restart}
            onEnd={commands.end}
            onDismiss={(requestId) => dispatch({ type: "dismiss", requestId })}
            onClose={closeTab}
            onStatus={onStatus}
            onRename={commands.rename}
          />
        )}

        {/* 2. Activity tab (§4.9, §5.2) */}
        {activeTab === "activity" && <ActivityTab lines={lines} />}

        {/* 3. Sessions tab (§5.2, U5) */}
        {activeTab === "sessions" && (
          <SessionsTab
            worker={worker}
            sessions={sessions}
            requests={requests}
            onOpen={openSession}
            onStartAgain={async (s) => {
              await commands.restart(s, s.agent_type);
              setTab("terminal");
            }}
          />
        )}

        {/* 4. Details Tab (§5.2, U5) */}
        {activeTab === "details" && (
          <DetailsTab
            worker={worker}
            onRename={() => setDialog("rename")}
            onRevoke={() => setDialog("revoke")}
            onRemove={() => setDialog("remove")}
            onUpdateChanged={updateChanged}
            controls={controls}
            onSaveNotes={saveWorker}
          />
        )}
      </div>

      <WorkerDialogs
        worker={worker}
        open={dialog}
        onOpenChange={setDialog}
        onSave={saveWorker}
        onRevoke={leaveAfter(data.revoke)}
        onRemove={leaveAfter(data.remove)}
        onOnline={() => void reload()}
      />
    </AppShell>
  );
}
