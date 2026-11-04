// The file browser beside the terminal (D-047, spec §4.6): what the worker's
// listings mean on screen, the tree's rows and keys, the path bar, the error
// codes in words, and when "Start agent here" is refused. Listings and file
// contents are relayed by the control plane and never stored; this page keeps
// them in memory only. Pure, so it is tested without a browser.

import {
  ApiError,
  type DirectoryListing,
  type FileEntry,
  type TerminalRequest,
  type TerminalSession,
  type Worker,
} from "@ro/api-client";

import { folderInUse, foldersOverlap } from "./agent-folders";
import { addAgentBlock } from "./agent-tabs";
import { formatAgentLabel } from "./agents";
import { ACTIVITY_TIMEOUT_MS } from "./status";

/** Where a browser keeps whether the Explorer panel is open (D-031). */
export const EXPLORER_KEY = "ro.workspace.explorer";
/** Below this width the Explorer is a drawer the header's Files button opens. */
export const EXPLORER_PANEL_MIN_WIDTH_PX = 1024;
/** A busy worker is asked once more after this long (§4.6). */
export const BUSY_RETRY_MS = 1_000;

export const STUCK_TEXT =
  "Reading files on this worker is stuck, probably on a network folder. Browsing resumes on its own if those reads finish; otherwise restart the worker.";
export const NOT_SUPPORTED_TEXT = "Update this worker to browse files";
export const INVALID_NAME_TEXT =
  "This name has characters that cannot be shown, so it cannot be opened here";
export const SENSITIVE_TEXT = "This file may hold passwords or keys. Show it anyway?";
export const TRUNCATED_LISTING_TEXT = "Showing the first 2,000 entries";
export const TRUNCATED_FILE_TEXT = "Truncated at 512 KiB";
export const BINARY_FILE_TEXT = "Binary file, not shown";

// ---------------------------------------------------------------------------
// Entries

export interface GitBadge {
  letter: "M" | "A" | "U" | "R" | "!";
  label: string;
}

const BADGES: Record<NonNullable<FileEntry["git"]>, GitBadge> = {
  modified: { letter: "M", label: "Modified" },
  added: { letter: "A", label: "Added" },
  untracked: { letter: "U", label: "Untracked" },
  renamed: { letter: "R", label: "Renamed" },
  conflicted: { letter: "!", label: "Conflicted" },
};

/** The entry's own git badge, or null when it is clean or outside a repository. */
export function gitBadge(state: FileEntry["git"] | undefined): GitBadge | null {
  return state ? (BADGES[state] ?? null) : null;
}

/** What a click does: open a folder, preview a file, or nothing. */
export type EntryAction = "folder" | "file" | "none";

export function entryAction(e: FileEntry): EntryAction {
  if (e.invalid_name || !e.path) return "none";
  if (e.kind === "directory") return "folder";
  if (e.kind === "file") return "file";
  return "none";
}

/** Why an entry cannot be opened, for its tooltip; null when it can be. */
export function entryNote(e: FileEntry): string | null {
  if (e.invalid_name || !e.path) return INVALID_NAME_TEXT;
  if (e.kind === "symlink") {
    return e.outside_root
      ? "A link to somewhere outside the projects folder and the workspace; it cannot be opened here"
      : "A link whose target is missing or loops; it cannot be opened here";
  }
  if (e.kind === "other") return "Not a file or folder (a socket, device or pipe)";
  return null;
}

/** 0 B, 812 B, 4.2 KiB, 1.5 MiB. */
export function formatBytes(n: number | null | undefined): string {
  if (n === null || n === undefined || !Number.isFinite(n) || n < 0) return "";
  if (n < 1024) return `${n} B`;
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let v = n / 1024;
  let u = 0;
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024;
    u++;
  }
  return `${v >= 100 ? Math.round(v) : v.toFixed(1).replace(/\.0$/, "")} ${units[u]}`;
}

/** The git line over the tree: "main ↑2 ↓1", "detached at 1a2b3c4", or null outside a repository. */
export function gitSummary(
  git: DirectoryListing["git"] | undefined,
): { branch: string; sync: string | null; unavailable: boolean } | null {
  if (!git) return null;
  if (git.unavailable) return { branch: "", sync: null, unavailable: true };
  const branch = git.branch ? git.branch : git.head ? `detached at ${git.head}` : "detached";
  let sync: string | null = null;
  if (git.has_upstream) {
    const parts = [];
    if (git.ahead > 0) parts.push(`↑${git.ahead}`);
    if (git.behind > 0) parts.push(`↓${git.behind}`);
    sync = parts.length > 0 ? parts.join(" ") : "up to date";
  }
  return { branch, sync, unavailable: false };
}

// ---------------------------------------------------------------------------
// Paths

function trimSlashes(p: string): string {
  const t = p.replace(/\/+$/, "");
  return t === "" && p.startsWith("/") ? "/" : t;
}

function inside(parent: string, path: string): boolean {
  return path === parent || path.startsWith(parent === "/" ? "/" : `${parent}/`);
}

export interface PathSegment {
  label: string;
  /** What to list to make this the tree's top. */
  path: string;
}

/**
 * The path bar: "All projects" (the projects root), then one segment per
 * folder down to the one shown. A folder outside the root (the workspace can
 * be) shows its whole path as one segment after "All projects".
 */
export function pathSegments(path: string, root: string): PathSegment[] {
  const r = trimSlashes(root);
  const p = trimSlashes(path);
  const top: PathSegment = { label: "All projects", path: r };
  if (r === "" || p === "" || p === r) return [top];
  if (!inside(r, p)) return [top, { label: p, path: p }];
  const rest = p.slice(r === "/" ? 1 : r.length + 1).split("/");
  const out = [top];
  let at = r;
  for (const name of rest) {
    at = at === "/" ? `/${name}` : `${at}/${name}`;
    out.push({ label: name, path: at });
  }
  return out;
}

/** The folder one level up, or null at the projects root. */
export function upTarget(
  listing: Pick<DirectoryListing, "path" | "root" | "parent">,
): string | null {
  if (listing.parent) return listing.parent;
  return trimSlashes(listing.path) === trimSlashes(listing.root) ? null : listing.root;
}

// ---------------------------------------------------------------------------
// Errors

export interface FilesProblem {
  /** The problem's code, or "network" / "http" when it had none. */
  code: string;
  text: string;
  /** The control plane's detail; may name files, so it is shown isolated. */
  detail?: string | undefined;
}

/** The problem code of an API error, or null. */
export function problemCode(err: unknown): string | null {
  return err instanceof ApiError ? (err.problem?.code ?? null) : null;
}

const TEXTS: Record<string, string> = {
  not_supported: NOT_SUPPORTED_TEXT,
  worker_offline: "This machine is offline. Its files show again when it reconnects.",
  busy: "The worker is busy reading other files. Try again in a moment.",
  worker_timeout: "The worker did not answer in time. Try again.",
  worker_error: "The worker could not read this.",
  permission_denied: "The worker's user is not allowed to read this.",
  files_stuck: STUCK_TEXT,
  not_found: "This is no longer there.",
  outside_root: "This is outside the projects folder and the workspace, so it cannot be opened.",
  not_a_directory: "This is not a folder.",
  not_a_file: "This is not a regular file.",
  invalid_name: INVALID_NAME_TEXT,
  invalid_path: "This path cannot be used.",
  confirm_sensitive: SENSITIVE_TEXT,
};

/** A failed listFiles or readFile in words. */
export function filesProblem(err: unknown): FilesProblem {
  if (!(err instanceof ApiError)) {
    return { code: "network", text: "Could not reach the control plane. Try again." };
  }
  const code = err.problem?.code;
  const detail = err.problem?.detail || undefined;
  if (code && TEXTS[code]) {
    // The fixed texts say it all for these; the rest add the worker's words.
    const keepDetail = code === "worker_error" || code === "permission_denied";
    return { code, text: TEXTS[code], detail: keepDetail ? detail : undefined };
  }
  if (err.status === 404) return { code: "not_found", text: TEXTS.not_found as string };
  return { code: code ?? "http", text: `Could not read files (HTTP ${err.status}).`, detail };
}

/** Calls once more after BUSY_RETRY_MS when the worker answers busy (§4.6); then gives up. */
export async function withBusyRetry<T>(
  call: () => Promise<T>,
  wait: (ms: number) => Promise<void> = (ms) => new Promise((r) => setTimeout(r, ms)),
): Promise<T> {
  try {
    return await call();
  } catch (err) {
    if (problemCode(err) !== "busy") throw err;
    await wait(BUSY_RETRY_MS);
    return call();
  }
}

/**
 * The browser's state before asking anything, or null to ask: a worker that
 * said it cannot browse files, or one that is offline.
 */
export function browserBlock(worker: Pick<Worker, "status" | "file_browser">): FilesProblem | null {
  if (worker.status !== "online") {
    return { code: "worker_offline", text: TEXTS.worker_offline as string };
  }
  if (worker.file_browser === false) return { code: "not_supported", text: NOT_SUPPORTED_TEXT };
  return null;
}

// ---------------------------------------------------------------------------
// The tree

/** One folder's listing as this page holds it, by the path it was asked for. */
export type FolderState =
  | { status: "loading"; listing?: DirectoryListing | undefined }
  | { status: "loaded"; listing: DirectoryListing }
  | { status: "error"; problem: FilesProblem; listing?: DirectoryListing | undefined };

export type FolderCache = Readonly<Record<string, FolderState>>;

export interface TreeRow {
  /** Unique among the rows: the entry's path, or one made up for a name without one. */
  key: string;
  entry: FileEntry;
  /** 1 for the top folder's entries. */
  level: number;
  /** The row of the folder holding it, or null at the top. */
  parentKey: string | null;
  action: EntryAction;
  expanded: boolean;
}

/** A row's key: its path, or (invalid_name, no path) its folder, name and place. */
export function rowKey(folder: string, entry: FileEntry, index: number): string {
  return entry.path ?? `${folder}\u0000${index}\u0000${entry.name}`;
}

/**
 * The rows on screen, in order: each folder's entries, and under an
 * expanded folder that has loaded, its own. A folder loading for the first
 * time, or that failed, has no rows under it yet.
 */
export function visibleRows(
  top: string,
  cache: FolderCache,
  expanded: ReadonlySet<string>,
): TreeRow[] {
  const rows: TreeRow[] = [];
  const walk = (folder: string, level: number, parentKey: string | null, seen: Set<string>) => {
    const listing = cache[folder]?.listing;
    if (!listing) return;
    listing.entries.forEach((entry, i) => {
      const key = rowKey(folder, entry, i);
      const action = entryAction(entry);
      const open = action === "folder" && expanded.has(key);
      rows.push({ key, entry, level, parentKey, action, expanded: open });
      // A path seen above it means a loop; it is not walked again.
      if (open && !seen.has(key)) walk(key, level + 1, key, new Set(seen).add(key));
    });
  };
  walk(top, 1, null, new Set([top]));
  return rows;
}

export type TreeKeyResult =
  | { kind: "focus"; key: string }
  | { kind: "expand"; key: string }
  | { kind: "collapse"; key: string }
  | { kind: "open"; row: TreeRow };

/**
 * What a key does in the tree (WAI-ARIA tree pattern): ↑ ↓ Home End move,
 * → opens a folder or goes to its first entry, ← closes it or goes to the
 * folder holding it, Enter and Space open or close a folder and preview a
 * file. Null for any other key, or a row that cannot be opened.
 */
export function treeKey(
  rows: TreeRow[],
  focused: string | null,
  key: string,
): TreeKeyResult | null {
  if (rows.length === 0) return null;
  const at = rows.findIndex((r) => r.key === focused);
  const row = at >= 0 ? rows[at] : undefined;
  const focus = (i: number): TreeKeyResult | null => {
    const r = rows[Math.max(0, Math.min(rows.length - 1, i))];
    return r ? { kind: "focus", key: r.key } : null;
  };
  switch (key) {
    case "ArrowDown":
      return focus(at < 0 ? 0 : at + 1);
    case "ArrowUp":
      return focus(at < 0 ? 0 : at - 1);
    case "Home":
      return focus(0);
    case "End":
      return focus(rows.length - 1);
  }
  if (!row) return focus(0);
  switch (key) {
    case "ArrowRight": {
      if (row.action !== "folder") return null;
      if (!row.expanded) return { kind: "expand", key: row.key };
      const child = rows[at + 1];
      return child && child.parentKey === row.key ? { kind: "focus", key: child.key } : null;
    }
    case "ArrowLeft":
      if (row.action === "folder" && row.expanded) return { kind: "collapse", key: row.key };
      return row.parentKey ? { kind: "focus", key: row.parentKey } : null;
    case "Enter":
    case " ":
      if (row.action === "folder") {
        return { kind: row.expanded ? "collapse" : "expand", key: row.key };
      }
      return row.action === "file" ? { kind: "open", row } : null;
  }
  return null;
}

/**
 * The folders a refresh lists again, the top first: the top and every open
 * folder under it that is on screen.
 */
export function foldersToRefresh(
  top: string,
  cache: FolderCache,
  expanded: ReadonlySet<string>,
): string[] {
  const shown = visibleRows(top, cache, expanded)
    .filter((r) => r.expanded && cache[r.key])
    .map((r) => r.key);
  return [top, ...shown];
}

/** The cache and open folders without a folder that is gone, and everything under it. */
export function dropFolder(
  cache: FolderCache,
  expanded: ReadonlySet<string>,
  path: string,
): { cache: FolderCache; expanded: Set<string> } {
  const under = (p: string) => inside(trimSlashes(path), trimSlashes(p));
  const nextCache: Record<string, FolderState> = {};
  for (const [k, v] of Object.entries(cache)) if (!under(k)) nextCache[k] = v;
  return { cache: nextCache, expanded: new Set([...expanded].filter((k) => !under(k))) };
}

/** Maximum folders retained in the in-memory cache to bound memory growth. */
export const MAX_FOLDER_CACHE_ENTRIES = 100;

/**
 * Bounds the in-memory cache to at most maxEntries by evicting the oldest
 * collapsed (non-expanded) folders when the cap is exceeded. Folders currently
 * expanded or in protectedPaths (the current top/folder) are retained.
 */
export function pruneFolderCache(
  cache: FolderCache,
  expanded: ReadonlySet<string>,
  protectedPaths: ReadonlySet<string> = new Set(),
  maxEntries = MAX_FOLDER_CACHE_ENTRIES,
): FolderCache {
  const keys = Object.keys(cache);
  if (keys.length <= maxEntries) return cache;

  const next: Record<string, FolderState> = {};
  const keep = new Set<string>();
  for (const p of protectedPaths) keep.add(p);
  for (const e of expanded) keep.add(e);

  const evictable: string[] = [];
  for (const k of keys) {
    if (keep.has(k)) {
      next[k] = cache[k]!;
    } else {
      evictable.push(k);
    }
  }

  const remainingSlots = Math.max(0, maxEntries - Object.keys(next).length);
  const toKeep = evictable.slice(-remainingSlots);
  for (const k of toKeep) {
    next[k] = cache[k]!;
  }

  return next;
}

/** The folder holding a path: /a/b/c → /a/b. */
export function parentFolder(path: string): string {
  const t = trimSlashes(path);
  const i = t.lastIndexOf("/");
  return i <= 0 ? "/" : t.slice(0, i);
}

// ---------------------------------------------------------------------------
// Refresh on idle, and Start agent here

/**
 * How long until an agent that printed at lastOutputUnixMs counts as idle,
 * or null when it already does (§6.2: idle after 10 s without output). The
 * Explorer refreshes when that time comes: the agent has just stopped.
 */
export function msUntilIdle(
  lastOutputUnixMs: number | null | undefined,
  now: number,
): number | null {
  if (!lastOutputUnixMs) return null;
  const left = lastOutputUnixMs + ACTIVITY_TIMEOUT_MS - now;
  return left > 0 ? left : null;
}

/**
 * Why "Start agent here" cannot be chosen for a folder, or null: the
 * machine cannot take a new agent now, or a live or starting agent's folder
 * is the same, holds it, or sits inside it (one agent per folder, D-035).
 */
export function startHereBlock(
  path: string,
  worker: Worker,
  sessions: TerminalSession[],
  requests: TerminalRequest[],
): string | null {
  const blocked = addAgentBlock(worker, sessions, requests);
  if (blocked) return blocked.text;
  const used = folderInUse(path, sessions);
  if (used) return used;
  const starting = requests.find(
    (r) =>
      r.state === "pending" &&
      r.kind === "start" &&
      r.directory.startsWith("/") &&
      foldersOverlap(r.directory, path),
  );
  return starting ? `${formatAgentLabel(starting.agent_type)} is starting here` : null;
}
