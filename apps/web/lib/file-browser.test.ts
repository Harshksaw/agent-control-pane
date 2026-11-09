import {
  ApiError,
  type DirectoryListing,
  type FileEntry,
  type TerminalRequest,
  type TerminalSession,
  type Worker,
} from "@ro/api-client";
import { describe, expect, it } from "vitest";

import {
  BUSY_RETRY_MS,
  INVALID_NAME_TEXT,
  NOT_SUPPORTED_TEXT,
  STUCK_TEXT,
  type FolderCache,
  browserBlock,
  dropFolder,
  entryAction,
  entryNote,
  filesProblem,
  foldersToRefresh,
  formatBytes,
  gitBadge,
  gitSummary,
  msUntilIdle,
  parentFolder,
  pathSegments,
  pruneFolderCache,
  rowKey,
  startHereBlock,
  treeKey,
  upTarget,
  visibleRows,
  withBusyRetry,
} from "./file-browser";

const ROOT = "/home/me/projects";
const SHOP = `${ROOT}/shop-api`;

const entry = (over: Partial<FileEntry>): FileEntry => ({
  name: "README.md",
  path: `${SHOP}/README.md`,
  kind: "file",
  size: 120,
  modified_at: "2026-10-24T10:00:00Z",
  git: null,
  ignored: false,
  sensitive: false,
  outside_root: false,
  changed_inside: false,
  invalid_name: false,
  ...over,
});

const dir = (path: string, over: Partial<FileEntry> = {}): FileEntry =>
  entry({
    name: path.slice(path.lastIndexOf("/") + 1),
    path,
    kind: "directory",
    size: null,
    ...over,
  });

const listing = (
  path: string,
  entries: FileEntry[],
  over: Partial<DirectoryListing> = {},
): DirectoryListing => ({
  path,
  root: ROOT,
  parent: path === ROOT ? null : parentFolder(path),
  git: null,
  entries,
  truncated: false,
  ...over,
});

const problem = (status: number, code?: string, detail?: string) =>
  new ApiError(
    status,
    {
      type: "about:blank",
      title: "x",
      status,
      ...(code === undefined ? {} : { code }),
      ...(detail === undefined ? {} : { detail }),
    },
    `HTTP ${status}`,
  );

const session = (over: Partial<TerminalSession>): TerminalSession => ({
  id: "tsess_a",
  tmux_name: "ro-main",
  slot: "main",
  agent_type: "claude-code",
  workspace_dir: SHOP,
  status: "running",
  start_request_id: "",
  title: null,
  started_at: "2026-10-24T10:00:00Z",
  ended_at: null,
  ...over,
});

const request = (over: Partial<TerminalRequest>): TerminalRequest => ({
  id: "treq_a",
  kind: "start",
  agent_type: "codex",
  directory: `${ROOT}/blog`,
  session_id: "",
  tmux_name: "",
  state: "pending",
  reason: "",
  detail: "",
  at: "2026-10-24T10:05:00Z",
  requested_by: "owner",
  end_reason: "",
  ...over,
});

const worker = (over: Partial<Worker> = {}): Worker =>
  ({
    id: "wrk_a",
    status: "online",
    file_browser: true,
    max_terminal_sessions: 3,
    capabilities: {
      agents: ["claude-code", "codex"],
      features: ["pty", "tmux", "parallel_terminals", "file_browser"],
      cpu_count: 4,
      memory_bytes: 1,
    },
    ...over,
  }) as Worker;

describe("gitBadge", () => {
  it("maps each state to its letter", () => {
    expect(gitBadge("modified")?.letter).toBe("M");
    expect(gitBadge("added")?.letter).toBe("A");
    expect(gitBadge("untracked")?.letter).toBe("U");
    expect(gitBadge("renamed")?.letter).toBe("R");
    expect(gitBadge("conflicted")?.letter).toBe("!");
    expect(gitBadge("conflicted")?.label).toBe("Conflicted");
  });
  it("has none for a clean entry", () => {
    expect(gitBadge(null)).toBeNull();
    expect(gitBadge(undefined)).toBeNull();
  });
});

describe("entryAction and entryNote", () => {
  it("opens folders and files", () => {
    expect(entryAction(dir(SHOP))).toBe("folder");
    expect(entryAction(entry({}))).toBe("file");
    expect(entryNote(entry({}))).toBeNull();
  });
  it("never opens a symlink, a socket, or a name that cannot be shown", () => {
    const link = entry({ kind: "symlink", outside_root: true });
    expect(entryAction(link)).toBe("none");
    expect(entryNote(link)).toMatch(/outside the projects folder/);
    expect(entryNote(entry({ kind: "symlink" }))).toMatch(/missing or loops/);
    expect(entryAction(entry({ kind: "other" }))).toBe("none");
    const bad = entry({ name: "caf�", path: null, invalid_name: true });
    expect(entryAction(bad)).toBe("none");
    expect(entryNote(bad)).toBe(INVALID_NAME_TEXT);
    // A folder with an invalid name is not opened either.
    expect(entryAction(dir(SHOP, { invalid_name: true, path: null }))).toBe("none");
  });
});

describe("formatBytes", () => {
  it("uses binary units", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(1023)).toBe("1023 B");
    expect(formatBytes(1024)).toBe("1 KiB");
    expect(formatBytes(1536)).toBe("1.5 KiB");
    expect(formatBytes(512 * 1024)).toBe("512 KiB");
    expect(formatBytes(3 * 1024 * 1024)).toBe("3 MiB");
    expect(formatBytes(null)).toBe("");
  });
});

describe("gitSummary", () => {
  const git = {
    repo_root: SHOP,
    branch: "main",
    head: "1a2b3c4",
    ahead: 2,
    behind: 1,
    has_upstream: true,
    unavailable: false,
  };
  it("shows ahead and behind only with an upstream", () => {
    expect(gitSummary(git)).toEqual({ branch: "main", sync: "↑2 ↓1", unavailable: false });
    expect(gitSummary({ ...git, ahead: 0, behind: 0 })?.sync).toBe("up to date");
    expect(gitSummary({ ...git, has_upstream: false, ahead: 0, behind: 0 })?.sync).toBeNull();
  });
  it("names a detached head and an unavailable git", () => {
    expect(gitSummary({ ...git, branch: "" })?.branch).toBe("detached at 1a2b3c4");
    expect(gitSummary({ ...git, unavailable: true })?.unavailable).toBe(true);
    expect(gitSummary(null)).toBeNull();
  });
});

describe("pathSegments and upTarget", () => {
  it("goes from All projects down to the folder", () => {
    expect(pathSegments(`${SHOP}/src`, ROOT)).toEqual([
      { label: "All projects", path: ROOT },
      { label: "shop-api", path: SHOP },
      { label: "src", path: `${SHOP}/src` },
    ]);
    expect(pathSegments(ROOT, `${ROOT}/`)).toEqual([{ label: "All projects", path: ROOT }]);
    expect(pathSegments("", ROOT)).toEqual([{ label: "All projects", path: ROOT }]);
  });
  it("shows a folder outside the root whole", () => {
    expect(pathSegments("/home/me/ro-workspace", ROOT)).toEqual([
      { label: "All projects", path: ROOT },
      { label: "/home/me/ro-workspace", path: "/home/me/ro-workspace" },
    ]);
    // A sibling whose name starts the same is not inside.
    expect(pathSegments(`${ROOT}-old/x`, ROOT)).toHaveLength(2);
  });
  it("works with / as the root", () => {
    expect(pathSegments("/srv/app", "/")).toEqual([
      { label: "All projects", path: "/" },
      { label: "srv", path: "/srv" },
      { label: "app", path: "/srv/app" },
    ]);
  });
  it("goes up to the parent, then the root, then nowhere", () => {
    expect(upTarget(listing(`${SHOP}/src`, []))).toBe(SHOP);
    expect(upTarget({ path: "/home/me/ro-workspace", root: ROOT, parent: null })).toBe(ROOT);
    expect(upTarget(listing(ROOT, []))).toBeNull();
  });
});

describe("filesProblem", () => {
  it("puts each code in words", () => {
    expect(filesProblem(problem(409, "not_supported")).text).toBe(NOT_SUPPORTED_TEXT);
    expect(filesProblem(problem(503, "files_stuck")).text).toBe(STUCK_TEXT);
    expect(filesProblem(problem(409, "worker_offline")).text).toMatch(/offline/);
    expect(filesProblem(problem(409, "busy")).text).toMatch(/busy/);
    expect(filesProblem(problem(504, "worker_timeout")).text).toMatch(/in time/);
    expect(filesProblem(problem(404, "not_found")).code).toBe("not_found");
    expect(filesProblem(problem(422, "invalid_name")).text).toBe(INVALID_NAME_TEXT);
  });
  it("keeps the worker's words for a worker error or a refusal to read", () => {
    const p = filesProblem(problem(502, "worker_error", 'open "/x": timed out'));
    expect(p).toEqual({
      code: "worker_error",
      text: "The worker could not read this.",
      detail: 'open "/x": timed out',
    });
    expect(filesProblem(problem(403, "permission_denied", "denied")).detail).toBe("denied");
    expect(filesProblem(problem(503, "files_stuck", "x")).detail).toBeUndefined();
  });
  it("covers an unknown code, a bare 404, and no answer", () => {
    expect(filesProblem(problem(500, "boom")).text).toBe("Could not read files (HTTP 500).");
    expect(filesProblem(new ApiError(404, undefined, "x")).code).toBe("not_found");
    expect(filesProblem(new TypeError("fetch failed")).code).toBe("network");
  });
});

describe("withBusyRetry", () => {
  it("asks once more after a second when busy, then gives up", async () => {
    const waits: number[] = [];
    let calls = 0;
    const busy = () => {
      calls++;
      return Promise.reject(problem(409, "busy"));
    };
    await expect(withBusyRetry(busy, async (ms) => void waits.push(ms))).rejects.toMatchObject({
      problem: { code: "busy" },
    });
    expect(calls).toBe(2);
    expect(waits).toEqual([BUSY_RETRY_MS]);
  });
  it("returns the second answer", async () => {
    let calls = 0;
    const flaky = () =>
      ++calls === 1 ? Promise.reject(problem(409, "busy")) : Promise.resolve("ok");
    await expect(withBusyRetry(flaky, async () => {})).resolves.toBe("ok");
  });
  it("does not retry other errors", async () => {
    let calls = 0;
    const fail = () => {
      calls++;
      return Promise.reject(problem(503, "files_stuck"));
    };
    await expect(withBusyRetry(fail, async () => {})).rejects.toBeInstanceOf(ApiError);
    expect(calls).toBe(1);
  });
});

describe("browserBlock", () => {
  it("says to update a worker without the feature, and that an offline one is offline", () => {
    expect(browserBlock(worker({ file_browser: false }))?.text).toBe(NOT_SUPPORTED_TEXT);
    expect(browserBlock(worker({ status: "offline", file_browser: null }))?.code).toBe(
      "worker_offline",
    );
    expect(browserBlock(worker())).toBeNull();
    // Not known yet: ask, and let the answer say.
    expect(browserBlock(worker({ file_browser: null }))).toBeNull();
  });
});

describe("the tree", () => {
  const src = dir(`${SHOP}/src`);
  const docs = dir(`${SHOP}/docs`);
  const main = entry({ name: "main.go", path: `${SHOP}/src/main.go` });
  const bad = entry({ name: "caf�", path: null, invalid_name: true });
  const readme = entry({});
  const cache: FolderCache = {
    [SHOP]: { status: "loaded", listing: listing(SHOP, [docs, src, bad, readme]) },
    [`${SHOP}/src`]: { status: "loaded", listing: listing(`${SHOP}/src`, [main]) },
  };

  it("lists the top, and the folders open under it", () => {
    const closed = visibleRows(SHOP, cache, new Set());
    expect(closed.map((r) => r.entry.name)).toEqual(["docs", "src", "caf�", "README.md"]);
    const open = visibleRows(SHOP, cache, new Set([`${SHOP}/src`]));
    expect(open.map((r) => [r.entry.name, r.level])).toEqual([
      ["docs", 1],
      ["src", 1],
      ["main.go", 2],
      ["caf�", 1],
      ["README.md", 1],
    ]);
    expect(open[2]?.parentKey).toBe(`${SHOP}/src`);
    expect(open[1]?.expanded).toBe(true);
    // A folder open but not loaded yet has nothing under it.
    expect(visibleRows(SHOP, cache, new Set([`${SHOP}/docs`]))).toHaveLength(4);
    expect(visibleRows("/elsewhere", cache, new Set())).toEqual([]);
  });

  it("gives a name without a path a key of its own", () => {
    expect(rowKey(SHOP, bad, 2)).not.toBe(rowKey(SHOP, bad, 3));
    expect(rowKey(SHOP, readme, 3)).toBe(readme.path);
  });

  it("moves with the arrow keys, Home and End", () => {
    const rows = visibleRows(SHOP, cache, new Set([`${SHOP}/src`]));
    expect(treeKey(rows, null, "ArrowDown")).toEqual({ kind: "focus", key: docs.path });
    expect(treeKey(rows, docs.path, "ArrowDown")).toEqual({ kind: "focus", key: src.path });
    expect(treeKey(rows, docs.path, "ArrowUp")).toEqual({ kind: "focus", key: docs.path });
    expect(treeKey(rows, docs.path, "End")).toEqual({ kind: "focus", key: readme.path });
    expect(treeKey(rows, readme.path, "Home")).toEqual({ kind: "focus", key: docs.path });
    expect(treeKey(rows, readme.path, "ArrowDown")).toEqual({ kind: "focus", key: readme.path });
    expect(treeKey(rows, docs.path, "a")).toBeNull();
  });

  it("opens and closes folders with → ← Enter and Space", () => {
    const closed = visibleRows(SHOP, cache, new Set());
    expect(treeKey(closed, src.path, "ArrowRight")).toEqual({ kind: "expand", key: src.path });
    expect(treeKey(closed, src.path, "Enter")).toEqual({ kind: "expand", key: src.path });
    expect(treeKey(closed, src.path, " ")).toEqual({ kind: "expand", key: src.path });
    expect(treeKey(closed, src.path, "ArrowLeft")).toBeNull();

    const open = visibleRows(SHOP, cache, new Set([`${SHOP}/src`]));
    expect(treeKey(open, src.path, "ArrowRight")).toEqual({ kind: "focus", key: main.path });
    expect(treeKey(open, src.path, "ArrowLeft")).toEqual({ kind: "collapse", key: src.path });
    expect(treeKey(open, src.path, "Enter")).toEqual({ kind: "collapse", key: src.path });
    expect(treeKey(open, main.path, "ArrowLeft")).toEqual({ kind: "focus", key: src.path });
    expect(treeKey(open, main.path, "ArrowRight")).toBeNull();
  });

  it("previews a file with Enter or Space, and never opens what cannot be opened", () => {
    const rows = visibleRows(SHOP, cache, new Set());
    expect(treeKey(rows, readme.path, "Enter")).toMatchObject({
      kind: "open",
      row: { key: readme.path },
    });
    expect(treeKey(rows, readme.path, " ")).toMatchObject({ kind: "open" });
    const badKey = rows[2]?.key ?? "";
    expect(treeKey(rows, badKey, "Enter")).toBeNull();
    // An expanded folder whose listing is empty has no child to go to.
    const empty: FolderCache = {
      ...cache,
      [`${SHOP}/docs`]: { status: "loaded", listing: listing(`${SHOP}/docs`, []) },
    };
    const withDocs = visibleRows(SHOP, empty, new Set([`${SHOP}/docs`]));
    expect(treeKey(withDocs, docs.path, "ArrowRight")).toBeNull();
  });

  it("refreshes the top and the open folders on screen", () => {
    expect(
      foldersToRefresh(SHOP, cache, new Set([`${SHOP}/src`, `${SHOP}/docs`, "/far/away"])),
    ).toEqual([SHOP, `${SHOP}/src`]);
    expect(foldersToRefresh("", {}, new Set())).toEqual([""]);
  });

  it("drops a folder that is gone, with everything under it", () => {
    const deep: FolderCache = {
      ...cache,
      [`${SHOP}/src/a`]: { status: "loaded", listing: listing(`${SHOP}/src/a`, []) },
      [`${SHOP}/srcx`]: { status: "loaded", listing: listing(`${SHOP}/srcx`, []) },
    };
    const { cache: next, expanded } = dropFolder(
      deep,
      new Set([`${SHOP}/src`, `${SHOP}/src/a`, `${SHOP}/srcx`]),
      `${SHOP}/src`,
    );
    expect(Object.keys(next).sort()).toEqual([SHOP, `${SHOP}/srcx`]);
    expect([...expanded]).toEqual([`${SHOP}/srcx`]);
  });

  it("prunes oldest collapsed folders when exceeding cache cap", () => {
    const mockCache: FolderCache = {
      "/f1": { status: "loaded", listing: listing("/f1", []) },
      "/f2": { status: "loaded", listing: listing("/f2", []) },
      "/f3": { status: "loaded", listing: listing("/f3", []) },
      "/f4": { status: "loaded", listing: listing("/f4", []) },
      "/f5": { status: "loaded", listing: listing("/f5", []) },
    };
    // Keep /f1 (expanded) and /f5 (protected); cap = 3.
    // Evictable in insertion order: /f2, /f3, /f4.
    // 1 slot remaining from cap 3 -> keeps the latest evictable (/f4).
    const pruned = pruneFolderCache(mockCache, new Set(["/f1"]), new Set(["/f5"]), 3);
    expect(Object.keys(pruned).sort()).toEqual(["/f1", "/f4", "/f5"]);
  });

  it("leaves cache untouched when under max limit", () => {
    const small: FolderCache = {
      "/a": { status: "loaded", listing: listing("/a", []) },
    };
    expect(pruneFolderCache(small, new Set(), new Set(), 5)).toEqual(small);
  });

  it("finds the folder holding a path", () => {
    expect(parentFolder(`${SHOP}/README.md`)).toBe(SHOP);
    expect(parentFolder("/x")).toBe("/");
  });
});

describe("msUntilIdle", () => {
  it("counts down from the last output to idle", () => {
    expect(msUntilIdle(1_000, 4_000)).toBe(7_000);
    expect(msUntilIdle(1_000, 11_000)).toBeNull();
    expect(msUntilIdle(0, 1)).toBeNull();
    expect(msUntilIdle(undefined, 1)).toBeNull();
  });
});

describe("startHereBlock", () => {
  it("refuses a folder an agent runs in, holds, or sits inside", () => {
    const live = [session({})];
    expect(startHereBlock(SHOP, worker(), live, [])).toBe("Claude Code is running here");
    expect(startHereBlock(`${SHOP}/src`, worker(), live, [])).toBe(
      "Claude Code is running in shop-api",
    );
    expect(startHereBlock(ROOT, worker(), live, [])).toBe("Claude Code is running in shop-api");
    expect(startHereBlock(`${ROOT}/blog`, worker(), live, [])).toBeNull();
    // An ended agent holds nothing.
    expect(startHereBlock(SHOP, worker(), [session({ status: "exited" })], [])).toBeNull();
  });
  it("refuses a folder an agent is starting in", () => {
    expect(startHereBlock(`${ROOT}/blog/x`, worker(), [], [request({ tmux_name: "ro-1" })])).toBe(
      "Codex is starting here",
    );
  });
  it("says why the machine cannot take another agent", () => {
    expect(startHereBlock(`${ROOT}/blog`, worker({ status: "offline" }), [], [])).toBe(
      "This machine is offline",
    );
    const full = [
      session({ id: "a" }),
      session({ id: "b", workspace_dir: "/x" }),
      session({ id: "c", workspace_dir: "/y" }),
    ];
    expect(startHereBlock(`${ROOT}/blog`, worker(), full, [])).toMatch(/limit|at most|3/i);
  });
});
