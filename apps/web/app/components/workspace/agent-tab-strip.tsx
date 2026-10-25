"use client";

import { type KeyboardEvent, type ReactNode, useEffect, useRef } from "react";
import type { Worker } from "@ro/api-client";
import { LoaderCircle, Plus, SquareTerminal, TriangleAlert, X, cn } from "@ro/ui";

import { folderName } from "@/lib/agent-folders";
import type { AgentTab, Block } from "@/lib/agent-tabs";
import { formatAgentLabel } from "@/lib/agents";
import type { SessionStatus } from "@/lib/terminal-wire";
import { ActivityDot } from "../activity-dot";

/** "Codex · website", or the agent alone when the folder is unknown. */
export function tabLabel(tab: Pick<AgentTab, "agentType" | "directory">): string {
  const folder = folderName(tab.directory);
  return folder
    ? `${formatAgentLabel(tab.agentType)} · ${folder}`
    : formatAgentLabel(tab.agentType);
}

function tabTitle(tab: AgentTab): string {
  const agent = formatAgentLabel(tab.agentType);
  const where = tab.directory ? `${agent} in ${tab.directory}` : agent;
  switch (tab.state) {
    case "pending":
      return `${where}: starting`;
    case "refused":
      return `${where}: refused`;
    case "lost":
      return `${where}: no answer`;
    case "exited":
      return `${where}: ended`;
    case "live":
      return where;
  }
}

interface AgentTabStripProps {
  worker: Worker;
  tabs: AgentTab[];
  selectedKey: string | null;
  /** The last status frame seen for each session, by id. */
  frames: Record<string, SessionStatus>;
  /** Why "+ Agent" is disabled, or null. */
  addBlock: Block | null;
  panelId: string;
  onSelect: (key: string) => void;
  onAdd: () => void;
  /** Closes a tab with no agent running: an exited extra tab, or one that did not start. */
  onClose: (tab: AgentTab) => void;
  /** The selected tab's menu button, if it has a menu. */
  menu: ReactNode;
}

/**
 * One tab per agent, over the terminal (spec §4.9): the agent and the
 * folder's last segment (the full path in the tooltip) and the agent's
 * activity. The main tab comes first. Below `sm` a tab shows only the
 * folder; the header names the selected tab's agent.
 */
export function AgentTabStrip({
  worker,
  tabs,
  selectedKey,
  frames,
  addBlock,
  panelId,
  onSelect,
  onAdd,
  onClose,
  menu,
}: AgentTabStripProps) {
  const listRef = useRef<HTMLDivElement>(null);

  // Keep the selected tab in view when the strip scrolls.
  useEffect(() => {
    listRef.current
      ?.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')
      ?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [selectedKey]);

  // Arrow keys move between tabs; Enter or Space selects (manual activation,
  // so arrowing past a tab does not mount its terminal).
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const all = [...(listRef.current?.querySelectorAll<HTMLElement>('[role="tab"]') ?? [])];
    const at = all.indexOf(document.activeElement as HTMLElement);
    if (at < 0) return;
    const to =
      e.key === "ArrowRight"
        ? at + 1
        : e.key === "ArrowLeft"
          ? at - 1
          : e.key === "Home"
            ? 0
            : e.key === "End"
              ? all.length - 1
              : null;
    if (to === null) return;
    e.preventDefault();
    all[(to + all.length) % all.length]?.focus();
  };

  return (
    <div className="flex min-w-0 flex-col gap-1">
      <div className="flex min-w-0 items-center gap-1.5">
        <div
          ref={listRef}
          role="tablist"
          aria-label="Agents"
          data-testid="agent-tabs"
          onKeyDown={onKeyDown}
          // Only as wide as its tabs, so "+ Agent" follows the last one.
          className="flex min-w-0 shrink items-center gap-1.5 overflow-x-auto scrollbar-none"
        >
          {tabs.map((tab) => {
            const selected = tab.key === selectedKey;
            const frame = tab.session ? frames[tab.session.id] : undefined;
            const agent = formatAgentLabel(tab.agentType);
            const folder = folderName(tab.directory);
            const closable =
              tab.slot === "extra" &&
              (tab.state === "exited" || tab.state === "refused" || tab.state === "lost");
            return (
              <div
                key={tab.key}
                role="presentation"
                className={cn(
                  "flex min-w-[4.5rem] max-w-[16rem] shrink items-center rounded-lg border text-xs transition-colors",
                  selected
                    ? "border-zinc-300 bg-white text-zinc-950 shadow-xs dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-50"
                    : "border-transparent bg-zinc-100 text-zinc-600 hover:bg-zinc-200/70 hover:text-zinc-900 dark:bg-zinc-900/50 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100",
                )}
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  aria-controls={panelId}
                  tabIndex={selected ? 0 : -1}
                  data-testid="agent-tab"
                  data-tab-key={tab.key}
                  data-state={tab.state}
                  title={tabTitle(tab)}
                  onClick={() => onSelect(tab.key)}
                  className="flex h-8 min-w-0 flex-1 items-center gap-1.5 rounded-lg pl-2.5 pr-2 font-medium outline-none focus-visible:ring-2 focus-visible:ring-blue-500/60"
                >
                  {tab.pending ? (
                    <LoaderCircle
                      aria-hidden="true"
                      className="h-3.5 w-3.5 shrink-0 animate-spin text-blue-500"
                    />
                  ) : tab.failed ? (
                    <TriangleAlert
                      aria-hidden="true"
                      className="h-3.5 w-3.5 shrink-0 text-amber-500"
                    />
                  ) : (
                    <SquareTerminal
                      aria-hidden="true"
                      className={cn(
                        "hidden h-3.5 w-3.5 shrink-0 sm:block",
                        selected ? "text-blue-600 dark:text-blue-400" : "text-zinc-400",
                      )}
                    />
                  )}
                  <span className="min-w-0 truncate">
                    {folder ? (
                      <>
                        {/* Read out at every width; shown from sm. */}
                        <span className="sr-only sm:not-sr-only">{agent} · </span>
                        {folder}
                      </>
                    ) : (
                      agent
                    )}
                  </span>
                  {(tab.state === "live" || tab.state === "exited") && (
                    <ActivityDot
                      workerStatus={worker.status}
                      sessionStatus={
                        tab.state === "exited" || frame?.state === "STATE_EXITED"
                          ? "exited"
                          : "running"
                      }
                      lastOutputUnixMs={frame?.lastOutputUnixMs}
                      endedAt={tab.session?.ended_at}
                      showLabel={false}
                      className="shrink-0"
                    />
                  )}
                </button>
                {selected && menu}
                {closable && (
                  <button
                    type="button"
                    data-testid="agent-tab-close"
                    aria-label={`Close ${tabLabel(tab)}`}
                    title="Close this tab"
                    onClick={() => onClose(tab)}
                    className="mr-1 shrink-0 rounded p-0.5 text-zinc-400 transition-colors hover:bg-zinc-200 hover:text-zinc-700 dark:hover:bg-zinc-800 dark:hover:text-zinc-200"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
            );
          })}
        </div>
        <button
          type="button"
          data-testid="add-agent-button"
          onClick={onAdd}
          disabled={addBlock !== null}
          title={addBlock ? addBlock.text : "Start another agent, in a folder of your choice"}
          aria-describedby={
            addBlock && addBlock.reason !== "starting" ? `${panelId}-add-reason` : undefined
          }
          className="flex h-8 shrink-0 items-center gap-1 rounded-lg border border-dashed border-zinc-300 px-2.5 text-xs font-semibold text-blue-600 transition-colors hover:border-blue-400 hover:bg-blue-50/60 disabled:cursor-not-allowed disabled:border-zinc-200 disabled:bg-transparent disabled:text-zinc-400 dark:border-zinc-700 dark:text-blue-400 dark:hover:border-blue-500 dark:hover:bg-blue-950/30 dark:disabled:border-zinc-800 dark:disabled:text-zinc-600"
        >
          <Plus aria-hidden="true" className="h-3.5 w-3.5" />
          <span>Agent</span>
        </button>
      </div>
      {/* The reason is on screen, not only in a tooltip a phone cannot show.
          A start in progress already shows on its own tab. */}
      {addBlock && addBlock.reason !== "starting" && (
        <p
          id={`${panelId}-add-reason`}
          data-testid="add-agent-reason"
          className="truncate text-[11px] text-zinc-500 dark:text-zinc-400"
          title={addBlock.text}
        >
          {addBlock.text}
        </p>
      )}
    </div>
  );
}
