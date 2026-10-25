"use client";

import { useCallback, useSyncExternalStore } from "react";

import { readStoredToggle, writeStoredToggle } from "../workspace-layout";

// Choices storage refused still hold for this page, ahead of what it has.
const memory = new Map<string, boolean>();
// The storage event fires only in other tabs; these hear this tab's writes.
const listeners = new Set<() => void>();

function subscribe(onChange: () => void) {
  listeners.add(onChange);
  window.addEventListener("storage", onChange);
  return () => {
    listeners.delete(onChange);
    window.removeEventListener("storage", onChange);
  };
}

function localStore(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

/**
 * A boolean kept in localStorage, a per-browser convenience (D-031). The
 * value is null during the server render; `fallback` gives the default when
 * nothing is stored and may read the viewport.
 */
export function usePersistedToggle(
  key: string,
  fallback: () => boolean,
): [boolean | null, (next: boolean) => void] {
  const value = useSyncExternalStore(
    subscribe,
    () => memory.get(key) ?? readStoredToggle(localStore(), key) ?? fallback(),
    () => null,
  );
  const set = useCallback(
    (next: boolean) => {
      if (writeStoredToggle(localStore(), key, next)) memory.delete(key);
      else memory.set(key, next);
      listeners.forEach((l) => l());
    },
    [key],
  );
  return [value, set];
}
