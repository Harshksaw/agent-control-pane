import { useCallback, useEffect, useReducer, useRef, useState } from "react";
import type { FileEntry } from "@ro/api-client";

import { basename, fileHash, readFileHash } from "../file-links";
import { activeTab, fileTabsReducer, noFileTabs, readPaneShare } from "../file-tabs";

/**
 * The files open beside the terminal, as tabs (spec §4.6), and the share of
 * the width their pane takes. The open file is in the page address
 * (#file=/path), so the page can be shared or reloaded; the fragment is
 * never sent to the server.
 */
export function useFileTabs() {
  const [files, dispatch] = useReducer(fileTabsReducer, noFileTabs);
  const current = activeTab(files);
  const [share, setShare] = useState(() =>
    readPaneShare(typeof window === "undefined" ? null : window.localStorage),
  );

  const openPath = useCallback((path: string, anchor: string | null = null, listed?: FileEntry) => {
    dispatch({
      type: "open",
      path,
      name: basename(path),
      anchor,
      size: listed?.size ?? null,
      modified_at: listed?.modified_at ?? null,
    });
  }, []);
  // A link in a Markdown file: the file it was in stays as a tab, to go back to.
  const followLink = (path: string, anchor: string | null) => {
    if (current) dispatch({ type: "pin", path: current.path });
    openPath(path, anchor);
  };

  useEffect(() => {
    const fromHash = () => {
      const path = readFileHash(window.location.hash);
      if (path) openPath(path);
    };
    fromHash();
    window.addEventListener("hashchange", fromHash);
    return () => window.removeEventListener("hashchange", fromHash);
  }, [openPath]);
  const currentPath = current?.path ?? null;
  const hadFile = useRef(false);
  useEffect(() => {
    // Until a file has been open, a #file= in the address is still waiting to be read.
    if (currentPath === null && !hadFile.current) return;
    hadFile.current = true;
    if (readFileHash(window.location.hash) === currentPath) return;
    const { pathname, search } = window.location;
    window.history.replaceState(
      window.history.state,
      "",
      `${pathname}${search}${fileHash(currentPath)}`,
    );
  }, [currentPath]);

  return { files, dispatch, current, openPath, followLink, share, setShare };
}

export type FileTabsState = ReturnType<typeof useFileTabs>;
