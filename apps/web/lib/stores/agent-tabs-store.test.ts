import type { TerminalRequest } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import { byHomeKey, dismissedKey, initialAgentTabs } from "@/lib/agent-tabs";

import { type AgentTabsStorage, createAgentTabsStore } from "./agent-tabs-store";

class MemoryStorage implements AgentTabsStorage {
  readonly values = new Map<string, string>();

  getItem(key: string): string | null {
    return this.values.get(key) ?? null;
  }

  setItem(key: string, value: string): void {
    this.values.set(key, value);
  }

  removeItem(key: string): void {
    this.values.delete(key);
  }
}

const request: TerminalRequest = {
  id: "treq_start",
  kind: "start",
  agent_type: "codex",
  directory: "/home/me/project",
  session_id: "",
  tmux_name: "",
  state: "pending",
  reason: "",
  detail: "",
  at: "2026-11-07T10:00:00Z",
  requested_by: "owner",
  end_reason: "",
};

describe("agent tabs store", () => {
  it("shares each reducer transition with every subscriber", () => {
    const store = createAgentTabsStore("worker_a", () => null);
    const first: string[] = [];
    const second: string[] = [];
    store.subscribe((state) => first.push(state.tabs.selected ?? "none"));
    store.subscribe((state) => second.push(state.tabs.selected ?? "none"));

    store.getState().dispatch({ type: "select", key: "ro-main" });

    expect(first).toEqual(["ro-main"]);
    expect(second).toEqual(["ro-main"]);
    expect(store.getState().tabs.selected).toBe("ro-main");
  });

  it("keeps workers isolated and resets memory without deleting their saved lists", () => {
    const storage = new MemoryStorage();
    storage.setItem(dismissedKey("worker_a"), JSON.stringify(["saved-a"]));
    storage.setItem(byHomeKey("worker_b"), JSON.stringify(["home-b"]));
    const a = createAgentTabsStore("worker_a", () => storage);
    const b = createAgentTabsStore("worker_b", () => storage);
    a.getState().rehydrate();
    b.getState().rehydrate();

    a.getState().dispatch({ type: "select", key: "ro-a" });
    a.getState().dispatch({ type: "dismiss", requestId: "new-a" });

    expect(a.getState().tabs).toMatchObject({
      selected: "ro-a",
      dismissed: ["saved-a", "new-a"],
      byHome: [],
    });
    expect(b.getState().tabs).toMatchObject({
      selected: null,
      dismissed: [],
      byHome: ["home-b"],
    });
    expect(storage.getItem(dismissedKey("worker_a"))).toBe(JSON.stringify(["saved-a", "new-a"]));
    expect(storage.getItem(dismissedKey("worker_b"))).toBeNull();

    a.getState().reset();
    expect(a.getState().tabs).toEqual(initialAgentTabs);
    expect(storage.getItem(dismissedKey("worker_a"))).toBe(JSON.stringify(["saved-a", "new-a"]));
    expect(b.getState().tabs.byHome).toEqual(["home-b"]);
  });

  it("loads the existing keys on reload but never persists selection or tracked requests", () => {
    const storage = new MemoryStorage();
    const first = createAgentTabsStore("worker_a", () => storage);
    first.getState().dispatch({ type: "select", key: "ro-main" });
    first.getState().dispatch({
      type: "sent",
      request,
      sessions: [],
      nowMs: Date.parse("2026-11-07T10:00:00Z"),
      select: true,
    });
    first.getState().dispatch({ type: "dismiss", requestId: "treq_refused" });

    expect([...storage.values.keys()]).toEqual([dismissedKey("worker_a")]);

    const reloaded = createAgentTabsStore("worker_a", () => storage);
    expect(reloaded.getState().tabs).toEqual(initialAgentTabs);
    reloaded.getState().rehydrate();
    expect(reloaded.getState().tabs).toEqual({
      ...initialAgentTabs,
      dismissed: ["treq_refused"],
    });
  });

  it("retains the current malformed and blocked storage fallbacks", () => {
    const malformed = new MemoryStorage();
    malformed.setItem(dismissedKey("worker_a"), "not json");
    malformed.setItem(byHomeKey("worker_a"), JSON.stringify(["home-ok", 42, null]));
    const store = createAgentTabsStore("worker_a", () => malformed);
    store.getState().rehydrate();
    expect(store.getState().tabs.dismissed).toEqual([]);
    expect(store.getState().tabs.byHome).toEqual(["home-ok"]);

    const blocked: AgentTabsStorage = {
      getItem() {
        throw new Error("blocked");
      },
      setItem() {
        throw new Error("blocked");
      },
      removeItem() {
        throw new Error("blocked");
      },
    };
    const withoutStorage = createAgentTabsStore("worker_a", () => blocked);
    expect(() => withoutStorage.getState().rehydrate()).not.toThrow();
    expect(() =>
      withoutStorage.getState().dispatch({ type: "dismiss", requestId: "treq_refused" }),
    ).not.toThrow();
    expect(withoutStorage.getState().tabs.dismissed).toEqual(["treq_refused"]);
  });
});
