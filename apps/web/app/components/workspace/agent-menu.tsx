"use client";

import type { Worker } from "@ro/api-client";
import {
  ArrowLeftRight,
  Ellipsis,
  FolderOpen,
  Menu,
  MenuItem,
  Pencil,
  MenuSeparator,
  MenuSub,
  Play,
  Power,
  RotateCcw,
  X,
} from "@ro/ui";

import type { AgentTab } from "@/lib/agent-tabs";
import { agentChoices, formatAgentLabel } from "@/lib/agents";
import { canRename, tabLabel } from "./agent-tab-strip";

interface AgentTabMenuProps {
  tab: AgentTab;
  worker: Worker;
  /** Why no command can be sent (offline, an old worker), or null. */
  blocked: string | null;
  /** For an ended tab: why it cannot start again, or null. */
  startAgainBlocked: string | null;
  onChangeAgent: (agentType: string) => void;
  onChangeFolder: () => void;
  onRestart: () => void;
  onEnd: () => void;
  onStartAgain: () => void;
  /** Start an ended tab with another agent or folder. */
  onChoose: () => void;
  onClose: () => void;
  /** Edit the tab's name in place (D-078). */
  onRename: () => void;
}

/**
 * The selected tab's menu (§4.9). Rename tab (D-078) for any tab but
 * Home. A running agent: Change agent ▸, Change
 * folder…, Restart, End; each asks first. An ended one: Start again, or
 * start it with another agent or folder; nothing is lost, so nothing asks.
 */
export function AgentTabMenu({
  tab,
  worker,
  blocked,
  startAgainBlocked,
  onChangeAgent,
  onChangeFolder,
  onRestart,
  onEnd,
  onStartAgain,
  onChoose,
  onClose,
  onRename,
}: AgentTabMenuProps) {
  const busy = tab.pending ? "A request for this tab is in progress" : null;
  const live = tab.state === "live";
  // The Home tab always runs in the projects root (D-046).
  const home = tab.slot === "home";
  return (
    <Menu
      label={`${tabLabel(tab)} actions`}
      align="end"
      data-testid="agent-menu"
      trigger={(props) => (
        <button
          {...props}
          disabled={blocked !== null}
          data-testid="agent-menu-button"
          aria-label={`Actions for ${tabLabel(tab)}`}
          title={blocked ?? "Change agent or folder, restart or end"}
          className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-zinc-500 transition-colors hover:bg-zinc-100 hover:text-zinc-800 disabled:cursor-not-allowed disabled:opacity-40 aria-expanded:bg-zinc-100 aria-expanded:text-zinc-800 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100 dark:aria-expanded:bg-zinc-800"
        >
          <Ellipsis aria-hidden="true" className="h-4 w-4" />
        </button>
      )}
    >
      {canRename(tab) && (
        <>
          <MenuItem
            icon={<Pencil />}
            disabledReason={busy}
            data-testid="agent-menu-rename"
            onSelect={onRename}
          >
            Rename tab
          </MenuItem>
          <MenuSeparator />
        </>
      )}
      {live ? (
        <>
          <MenuSub
            label="Change agent"
            icon={<ArrowLeftRight />}
            disabledReason={busy}
            data-testid="agent-menu-change-agent"
          >
            {agentChoices(worker.capabilities.agents).map((a) => (
              <MenuItem
                key={a.type}
                inset
                data-testid={`agent-menu-agent-${a.type}`}
                disabledReason={
                  a.type === tab.agentType
                    ? "Running in this tab"
                    : a.installed
                      ? null
                      : "Not installed on this machine"
                }
                onSelect={() => onChangeAgent(a.type)}
              >
                {a.label}
              </MenuItem>
            ))}
          </MenuSub>
          {!home && (
            <MenuItem
              icon={<FolderOpen />}
              disabledReason={busy}
              data-testid="agent-menu-change-folder"
              onSelect={onChangeFolder}
            >
              Change folder…
            </MenuItem>
          )}
          <MenuItem
            icon={<RotateCcw />}
            disabledReason={busy}
            data-testid="agent-menu-restart"
            onSelect={onRestart}
          >
            Restart
          </MenuItem>
          <MenuSeparator />
          <MenuItem
            icon={<Power />}
            tone="danger"
            disabledReason={busy}
            data-testid="agent-menu-end"
            onSelect={onEnd}
          >
            End
          </MenuItem>
        </>
      ) : (
        <>
          <MenuItem
            icon={<Play />}
            disabledReason={busy ?? startAgainBlocked}
            data-testid="agent-menu-start-again"
            onSelect={onStartAgain}
            hint={`${formatAgentLabel(tab.agentType)}${home ? "" : ", same folder"}`}
          >
            Start again
          </MenuItem>
          {!home && (
            <MenuItem
              icon={<ArrowLeftRight />}
              disabledReason={busy}
              data-testid="agent-menu-choose"
              onSelect={onChoose}
            >
              Choose agent and folder…
            </MenuItem>
          )}
          {tab.slot !== "main" && (
            <>
              <MenuSeparator />
              <MenuItem icon={<X />} data-testid="agent-menu-close" onSelect={onClose}>
                Close tab
              </MenuItem>
            </>
          )}
        </>
      )}
    </Menu>
  );
}
