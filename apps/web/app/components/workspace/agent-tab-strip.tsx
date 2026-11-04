"use client";

import { type KeyboardEvent, type ReactNode, useEffect, useRef } from "react";
import type { Worker } from "@ro/api-client";
import { House, LoaderCircle, Plus, SquareTerminal, TriangleAlert, X, cn } from "@ro/ui";

import { folderName } from "@/lib/agent-folders";
import type { AgentTab, Block } from "@/lib/agent-tabs";
import { formatAgentLabel, homeLabel } from "@/lib/agents";
import type { SessionStatus } from "@/lib/terminal-wire";
import { ActivityDot } from "../activity-dot";

/**
 * "Codex · website", or the agent alone when the folder is unknown. The
 * Home tab is "Home · Claude Code": its folder is always the projects root.
 */
export function tabLabel(
  tab: Pick<AgentTab, "agentType" | "directory"> & { slot?: AgentTab["slot"] },
): string {
  if (tab.slot === "home") return homeLabel(tab.agentType);
  const folder = folderName(tab.directory);
  return folder
    ? `${formatAgentLabel(tab.agentType)} · ${folder}`
    : formatAgentLabel(tab.agentType);
}

function tabTitle(tab: AgentTab): string {
  const agent = formatAgentLabel(tab.agentType);
  const where =
    tab.slot === "home"
      ? `Home: ${agent} with Run Control's tools${tab.directory ? `, in ${tab.directory}` : ""}`
      : `${tab.directory ? `${agent} in ${tab.directory}` : agent}${tab.byHome ? ", opened by Home" : ""}`;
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
  /** Closes the selected tab when no agent runs in it: an exited extra tab, or one that did not start. */
  onClose: (tab: AgentTab) => void;
  /** The selected tab's menu button, if it has a menu; shown at the strip's end. */
  menu: ReactNode;
  /** "Start Home" (D-046), offered while the worker can run one and has none; else null. */
  startHome: { block: Block | null; onStart: () => void; hint: string } | null;
}

/** A live agent whose activity this page does not see: its terminal is not open here. */
function RunningDot() {
  return (
    <span className="inline-flex shrink-0 items-center" data-testid="agent-tab-running">
      <span aria-hidden="true" className="h-2 w-2 rounded-full bg-emerald-500/70" />
      <span className="sr-only">running</span>
    </span>
  );
}

/**
 * One tab per agent, over the terminal (spec §4.9): the agent and the
 * folder's last segment (the full path in the tooltip) and the agent's
 * activity. The main tab comes first, and "+ Agent" follows the last.
 * Below `sm` a tab shows only the folder; the header names the selected
 * tab's agent. The tablist holds only the tabs: the selected tab's actions
 * sit at the strip's end, as in an editor's tab bar. The Home tab (D-046)
 * is pinned first with a house; tabs the Home agent opened say "by Home".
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
  startHome,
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

  const selectedTab = tabs.find((t) => t.key === selectedKey) ?? null;
  const closable =
    selectedTab !== null &&
    selectedTab.slot !== "main" &&
    (selectedTab.state === "exited" ||
      selectedTab.state === "refused" ||
      selectedTab.state === "lost");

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
          className="flex min-w-0 shrink items-center gap-1.5 overflow-x-auto scrollbar-subtle py-0.5"
        >
          {tabs.map((tab) => {
            const selected = tab.key === selectedKey;
            // Only the selected tab's terminal is open, so only its status
            // frames are current; another's last frame would be stale.
            const frame = selected && tab.session ? frames[tab.session.id] : undefined;
            const home = tab.slot === "home";
            const agent = formatAgentLabel(tab.agentType);
            const folder = home ? "" : folderName(tab.directory);
            const exited = tab.state === "exited" || frame?.state === "STATE_EXITED";
            return (
              <button
                key={tab.key}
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
                className={cn(
                  "flex h-8 min-w-[4.5rem] max-w-[16rem] shrink items-center gap-1.5 rounded-lg border pl-2.5 pr-2 text-xs font-medium outline-none transition-colors focus-visible:ring-2 focus-visible:ring-blue-500/60",
                  selected
                    ? "border-zinc-300 bg-white text-zinc-950 shadow-xs dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-50"
                    : "border-transparent bg-zinc-100 text-zinc-600 hover:bg-zinc-200/70 hover:text-zinc-900 dark:bg-zinc-900/50 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100",
                )}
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
                ) : home ? (
                  <House
                    aria-hidden="true"
                    data-testid="home-tab-icon"
                    className={cn(
                      "h-3.5 w-3.5 shrink-0",
                      selected ? "text-violet-600 dark:text-violet-300" : "text-zinc-500",
                    )}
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
                  {home ? (
                    <>
                      Home
                      {/* Read out at every width; shown from sm. */}
                      <span data-testid="home-tab-agent" className="sr-only sm:not-sr-only">
                        {" "}
                        · {agent}
                      </span>
                    </>
                  ) : folder ? (
                    <>
                      {/* Read out at every width; shown from sm. */}
                      <span className="sr-only sm:not-sr-only">{agent} · </span>
                      {folder}
                    </>
                  ) : (
                    agent
                  )}
                  {tab.byHome && (
                    <span
                      data-testid="agent-tab-by-home"
                      className="sr-only sm:not-sr-only sm:ml-1 sm:text-[10px] sm:font-normal sm:text-violet-600 sm:dark:text-violet-300"
                    >
                      {" "}
                      by Home
                    </span>
                  )}
                </span>
                {tab.state === "live" && !exited && !frame ? (
                  <RunningDot />
                ) : tab.state === "live" || tab.state === "exited" ? (
                  <ActivityDot
                    workerStatus={worker.status}
                    sessionStatus={exited ? "exited" : "running"}
                    lastOutputUnixMs={frame?.lastOutputUnixMs}
                    endedAt={tab.session?.ended_at}
                    showLabel={false}
                    className="shrink-0"
                  />
                ) : null}
              </button>
            );
          })}
        </div>
        <button
          type="button"
          data-testid="add-agent-button"
          aria-label="Start another agent"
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
        {startHome && (
          <button
            type="button"
            data-testid="start-home-button"
            onClick={startHome.onStart}
            disabled={startHome.block !== null}
            title={startHome.block ? startHome.block.text : startHome.hint}
            aria-describedby={`${panelId}-home-hint`}
            className="flex h-8 shrink-0 items-center gap-1 rounded-lg border border-dashed border-violet-300 px-2.5 text-xs font-semibold text-violet-700 transition-colors hover:border-violet-400 hover:bg-violet-50/60 disabled:cursor-not-allowed disabled:border-zinc-200 disabled:bg-transparent disabled:text-zinc-400 dark:border-violet-800 dark:text-violet-300 dark:hover:border-violet-600 dark:hover:bg-violet-950/30 dark:disabled:border-zinc-800 dark:disabled:text-zinc-600"
          >
            <House aria-hidden="true" className="h-3.5 w-3.5" />
            <span>Start Home</span>
          </button>
        )}
        {selectedTab && (menu || closable) && (
          <div
            role="group"
            aria-label={`${tabLabel(selectedTab)}: actions`}
            data-testid="agent-tab-actions"
            className="ml-auto flex shrink-0 items-center gap-0.5"
          >
            {menu}
            {closable && (
              <button
                type="button"
                data-testid="agent-tab-close"
                aria-label={`Close ${tabLabel(selectedTab)}`}
                title="Close this tab"
                onClick={() => onClose(selectedTab)}
                className="flex h-8 w-8 items-center justify-center rounded-lg text-zinc-500 transition-colors hover:bg-zinc-100 hover:text-zinc-800 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
              >
                <X aria-hidden="true" className="h-4 w-4" />
              </button>
            )}
          </div>
        )}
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
      {startHome && (
        <p
          id={`${panelId}-home-hint`}
          data-testid="start-home-hint"
          className="truncate text-[11px] text-zinc-500 dark:text-zinc-400"
          title={startHome.hint}
        >
          {startHome.hint}
        </p>
      )}
    </div>
  );
}
