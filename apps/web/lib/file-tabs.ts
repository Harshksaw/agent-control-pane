// The file pane's tabs: which files are open and which is shown. A pure
// reducer, tested without a browser.
//
// Like an editor's preview tab: a file opened with one click takes the
// unpinned tab's place, so browsing does not pile up tabs. Pinning (a
// double-click, or the tab's pin button) keeps a tab when the next file
// opens.

export interface FileTab {
  path: string;
  name: string;
  pinned: boolean;
  /** A heading to scroll to once the file is shown. */
  anchor: string | null;
  /** From the Explorer's listing; null for a file reached by a link or the address. */
  size: number | null;
  modified_at: string | null;
}

export interface FileTabs {
  tabs: FileTab[];
  active: string | null;
}

/** More tabs than this and the oldest pinned one is closed. */
export const MAX_FILE_TABS = 12;

export const noFileTabs: FileTabs = { tabs: [], active: null };

export type FileTabsAction =
  | {
      type: "open";
      path: string;
      name: string;
      pin?: boolean;
      anchor?: string | null;
      size?: number | null;
      modified_at?: string | null;
    }
  | { type: "pin"; path: string }
  | { type: "activate"; path: string }
  | { type: "close"; path: string }
  | { type: "closeAll" };

export function fileTabsReducer(state: FileTabs, action: FileTabsAction): FileTabs {
  switch (action.type) {
    case "open": {
      const anchor = action.anchor ?? null;
      const existing = state.tabs.find((t) => t.path === action.path);
      if (existing) {
        return {
          tabs: state.tabs.map((t) =>
            t.path === action.path
              ? {
                  ...t,
                  pinned: t.pinned || !!action.pin,
                  anchor,
                  size: action.size ?? t.size,
                  modified_at: action.modified_at ?? t.modified_at,
                }
              : t,
          ),
          active: action.path,
        };
      }
      const tab: FileTab = {
        path: action.path,
        name: action.name,
        pinned: !!action.pin,
        anchor,
        size: action.size ?? null,
        modified_at: action.modified_at ?? null,
      };
      const preview = state.tabs.findIndex((t) => !t.pinned);
      let tabs: FileTab[];
      if (preview >= 0) {
        tabs = [...state.tabs];
        tabs[preview] = tab;
      } else {
        tabs = [...state.tabs, tab];
      }
      while (tabs.length > MAX_FILE_TABS) {
        const oldest = tabs.findIndex((t) => t.path !== tab.path);
        tabs.splice(oldest, 1);
      }
      return { tabs, active: tab.path };
    }
    case "pin":
      return {
        ...state,
        tabs: state.tabs.map((t) => (t.path === action.path ? { ...t, pinned: true } : t)),
      };
    case "activate":
      return state.tabs.some((t) => t.path === action.path)
        ? { ...state, active: action.path }
        : state;
    case "close": {
      const i = state.tabs.findIndex((t) => t.path === action.path);
      if (i < 0) return state;
      const tabs = state.tabs.filter((t) => t.path !== action.path);
      let active = state.active;
      if (active === action.path) {
        // The neighbour to the right, else to the left, as editors do.
        active = tabs[i]?.path ?? tabs[i - 1]?.path ?? null;
      }
      return { tabs, active };
    }
    case "closeAll":
      return noFileTabs;
  }
}

/** The tab being shown, if any. */
export function activeTab(state: FileTabs): FileTab | null {
  return state.tabs.find((t) => t.path === state.active) ?? null;
}

// The pane's width beside the terminal, as a share of the space they split.
export const FILE_PANE_WIDTH_KEY = "ro.workspace.filePane.width";
export const FILE_PANE_MIN = 0.25;
export const FILE_PANE_MAX = 0.75;
export const FILE_PANE_DEFAULT = 0.45;

export function clampPaneShare(share: number): number {
  if (!Number.isFinite(share)) return FILE_PANE_DEFAULT;
  return Math.min(FILE_PANE_MAX, Math.max(FILE_PANE_MIN, share));
}

export function readPaneShare(storage: Pick<Storage, "getItem"> | null): number {
  try {
    const v = storage?.getItem(FILE_PANE_WIDTH_KEY);
    return v ? clampPaneShare(Number(v)) : FILE_PANE_DEFAULT;
  } catch {
    return FILE_PANE_DEFAULT;
  }
}

export function writePaneShare(storage: Pick<Storage, "setItem"> | null, share: number): void {
  try {
    storage?.setItem(FILE_PANE_WIDTH_KEY, String(clampPaneShare(share)));
  } catch {
    // Private windows: the width lasts only for this page.
  }
}
