import { createStore } from "zustand/vanilla";

import {
  type AgentTabsAction,
  type AgentTabsState,
  agentTabsReducer,
  byHomeKey,
  dismissedKey,
  initialAgentTabs,
  readDismissed,
  writeDismissed,
} from "@/lib/agent-tabs";

export interface AgentTabsStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

export type AgentTabsStorageSource = () => AgentTabsStorage | null;

const browserStorage: AgentTabsStorageSource = () => {
  try {
    return typeof window === "undefined" ? null : window.localStorage;
  } catch {
    return null;
  }
};

export interface AgentTabsStore {
  tabs: AgentTabsState;
  dispatch: (action: AgentTabsAction) => void;
  /** Load the two browser-persisted lists after the matching server/client first render. */
  rehydrate: () => void;
  /** Forget this scoped instance's in-memory data without deleting browser preferences. */
  reset: () => void;
}

export type AgentTabsStoreApi = ReturnType<typeof createAgentTabsStore>;

/** One store per mounted worker workspace; never a module-level, request-shared singleton. */
export function createAgentTabsStore(
  workerId: string,
  storage: AgentTabsStorageSource = browserStorage,
) {
  return createStore<AgentTabsStore>()((set, get) => ({
    tabs: { ...initialAgentTabs },

    dispatch(action) {
      const previous = get().tabs;
      const tabs = agentTabsReducer(previous, action);
      set({ tabs });

      // Keep the existing keys and failure behavior. Only the two lists that
      // were persisted before Zustand are written; transient tabs never are.
      const target = storage();
      if (tabs.dismissed !== previous.dismissed) {
        writeDismissed(target, dismissedKey(workerId), tabs.dismissed);
      }
      if (tabs.byHome !== previous.byHome) {
        writeDismissed(target, byHomeKey(workerId), tabs.byHome);
      }
    },

    rehydrate() {
      const target = storage();
      const dismissed = readDismissed(target, dismissedKey(workerId));
      const byHome = readDismissed(target, byHomeKey(workerId));
      set((state) => ({ tabs: { ...state.tabs, dismissed, byHome } }));
    },

    reset() {
      set({ tabs: { ...initialAgentTabs } });
    },
  }));
}
