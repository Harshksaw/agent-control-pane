"use client";

import { createContext, type ReactNode, useContext, useEffect, useMemo } from "react";
import { useStore } from "zustand";

import {
  type AgentTabsStore,
  type AgentTabsStoreApi,
  createAgentTabsStore,
} from "@/lib/stores/agent-tabs-store";

const AgentTabsStoreContext = createContext<AgentTabsStoreApi | null>(null);

export function AgentTabsStoreProvider({
  workerId,
  children,
}: {
  workerId: string;
  children?: ReactNode;
}) {
  // A client-side worker navigation gets a fresh scope immediately, rather
  // than briefly selecting or tracking requests from the previous worker.
  const store = useMemo(() => createAgentTabsStore(workerId), [workerId]);

  useEffect(() => {
    // The first server and client snapshots are both initialAgentTabs. Read
    // browser storage only after hydration, before the first poll's timeout.
    store.getState().rehydrate();
    return () => {
      // Logout and unmount must not leave account/workspace data reachable
      // through a retained store. Persisted browser preferences stay intact.
      store.getState().reset();
    };
  }, [store]);

  return <AgentTabsStoreContext.Provider value={store}>{children}</AgentTabsStoreContext.Provider>;
}

export function useAgentTabsStore<T>(selector: (state: AgentTabsStore) => T): T {
  const store = useContext(AgentTabsStoreContext);
  if (store === null) {
    throw new Error("useAgentTabsStore must be used within AgentTabsStoreProvider");
  }
  return useStore(store, selector);
}
