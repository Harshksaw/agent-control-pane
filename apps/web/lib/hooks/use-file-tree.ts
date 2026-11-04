"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { api } from "../api";
import {
  type FolderCache,
  dropFolder,
  filesProblem,
  foldersToRefresh,
  pruneFolderCache,
  withBusyRetry,
} from "../file-browser";

/** Where the Explorer's top is when it is not the tab's own folder. */
interface Nav {
  /** The tab folder it was moved from; a new tab folder resets it. */
  from: string;
  path: string;
}

export interface FileTree {
  /** Listings by the path asked for; "" is the projects root. Memory only. */
  cache: FolderCache;
  /** Folders open in the tree, by path. */
  expanded: ReadonlySet<string>;
  /** The tree's top for a tab folder ("" without one): that folder, or where the path bar moved it. */
  topFor: (folder: string) => string;
  /** Moves the tree's top, from the path bar. */
  navigate: (folder: string, path: string) => void;
  expand: (path: string) => void;
  collapse: (path: string) => void;
  /** Lists the top again, and every open folder on screen under it; a folder gone is dropped. */
  refresh: (top: string) => Promise<void>;
  /** Lists one folder again: its parent after a file in it was found gone. */
  reload: (path: string) => void;
}

/**
 * The Explorer's listings, kept for the page (spec §4.6): folders load when
 * opened, and a refresh lists again only what is on screen. A busy worker is
 * asked once more after a second.
 */
export function useFileTree(workerId: string): FileTree {
  const [cache, setCache] = useState<FolderCache>({});
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set());
  const [nav, setNav] = useState<Nav | null>(null);

  // What a refresh walks: the state as last rendered.
  const latest = useRef({ cache, expanded });
  useEffect(() => {
    latest.current = { cache, expanded };
  }, [cache, expanded]);

  // Only the newest answer for a folder counts.
  const seq = useRef(new Map<string, number>());
  const refreshing = useRef(new Set<string>());

  const fetchFolder = useCallback(
    async (path: string, dropIfGone: boolean) => {
      const n = (seq.current.get(path) ?? 0) + 1;
      seq.current.set(path, n);
      setCache((c) => ({ ...c, [path]: { status: "loading", listing: c[path]?.listing } }));
      try {
        const listing = await withBusyRetry(() => api.listFiles(workerId, path || undefined));
        if (seq.current.get(path) !== n) return;
        // Whatever answered, the tree only walks a listing with entries.
        if (!Array.isArray(listing?.entries)) throw new Error("not a listing");
        setCache((c) =>
          pruneFolderCache(
            { ...c, [path]: { status: "loaded", listing } },
            latest.current.expanded,
            new Set([path]),
          ),
        );
      } catch (err) {
        if (seq.current.get(path) !== n) return;
        const problem = filesProblem(err);
        if (dropIfGone && problem.code === "not_found") {
          // Gone since it was listed: the folder above no longer shows it either.
          const next = dropFolder(latest.current.cache, latest.current.expanded, path);
          setCache((c) => dropFolder(c, new Set(), path).cache);
          setExpanded(next.expanded);
          return;
        }
        setCache((c) => ({
          ...c,
          [path]: { status: "error", problem, listing: c[path]?.listing },
        }));
      }
    },
    [workerId],
  );

  const expand = useCallback(
    (path: string) => {
      setExpanded((e) => new Set(e).add(path));
      const known = latest.current.cache[path];
      if (!known || known.status === "error") void fetchFolder(path, false);
    },
    [fetchFolder],
  );

  const collapse = useCallback((path: string) => {
    setExpanded((e) => {
      const next = new Set(e);
      next.delete(path);
      return next;
    });
  }, []);

  const refresh = useCallback(
    async (top: string) => {
      // One refresh of a top at a time; a focus during one adds nothing.
      if (refreshing.current.has(top)) return;
      refreshing.current.add(top);
      try {
        const { cache: c, expanded: e } = latest.current;
        // One at a time, top first: the worker serves four reads at once.
        for (const path of foldersToRefresh(top, c, e)) {
          await fetchFolder(path, path !== top);
        }
      } finally {
        refreshing.current.delete(top);
      }
    },
    [fetchFolder],
  );

  const reload = useCallback((path: string) => void fetchFolder(path, false), [fetchFolder]);

  const topFor = useCallback(
    (folder: string) => (nav && nav.from === folder ? nav.path : folder),
    [nav],
  );
  const navigate = useCallback((folder: string, path: string) => {
    setNav(path === folder ? null : { from: folder, path });
  }, []);

  return { cache, expanded, topFor, navigate, expand, collapse, refresh, reload };
}
