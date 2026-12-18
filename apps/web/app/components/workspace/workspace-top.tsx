"use client";

import type { Worker } from "@ro/api-client";

import type { AgentTab } from "@/lib/agent-tabs";
import type { WorkspaceLayout } from "@/lib/hooks/use-workspace-layout";
import type { HeaderActivity } from "@/lib/workspace-header";
import { tabLabel } from "./agent-tab-strip";
import { FocusBar } from "./focus-bar";
import { WorkspaceHeader, type WorkspaceTab } from "./workspace-header";

/**
 * The workspace's top row (§11.2): the header with its tabs and the rail,
 * Explorer and focus controls, or in focus mode the slim bar that leaves it.
 */
export function WorkspaceTop({
  worker,
  layout,
  selected,
  agentLabel,
  activity,
  activeTab,
  sessionCount,
  onTabChange,
  onRename,
}: {
  worker: Worker;
  layout: WorkspaceLayout;
  selected: AgentTab | null;
  agentLabel: string;
  activity: HeaderActivity;
  activeTab: WorkspaceTab;
  sessionCount: number;
  onTabChange: (tab: WorkspaceTab) => void;
  onRename: () => void;
}) {
  const { railOpen, explorerOpen } = layout;
  if (layout.inFocus) {
    return (
      <FocusBar
        worker={worker}
        agentLabel={selected ? tabLabel(selected) : agentLabel}
        activity={activity}
        onExit={layout.toggleFocus}
      />
    );
  }
  const terminal = activeTab === "terminal";
  return (
    <WorkspaceHeader
      worker={worker}
      agentLabel={agentLabel}
      activity={activity}
      activeTab={activeTab}
      sessionCount={sessionCount}
      onTabChange={onTabChange}
      onRename={onRename}
      rail={
        terminal
          ? { open: railOpen === true, onToggle: () => layout.setRailOpen(railOpen !== true) }
          : null
      }
      explorer={
        terminal
          ? {
              open: explorerOpen === true,
              onToggle: () => layout.setExplorerOpen(explorerOpen !== true),
              onOpenDrawer: () => layout.setDrawerOpen(true),
            }
          : null
      }
      onEnterFocus={layout.canFocus ? layout.toggleFocus : null}
    />
  );
}
