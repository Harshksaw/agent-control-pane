// Folders an agent can run in (D-035, spec §4.2 and §4.9): names for labels,
// the one-agent-per-folder rule, the list the "+ Agent" dialog offers, and
// the check on a typed path. Pure, so it is tested without a browser.

import type { Projects, TerminalRequest, TerminalSession } from "@ro/api-client";

import { formatAgentLabel } from "./agents";

/**
 * The last segment of a folder: /home/me/projects/website → website. Empty
 * when the folder is unknown (a session from before folders were recorded).
 */
export function folderName(path: string | null | undefined): string {
  if (!path) return "";
  const trimmed = path.replace(/\/+$/, "");
  if (trimmed === "") return path.startsWith("/") ? "/" : "";
  return trimmed.slice(trimmed.lastIndexOf("/") + 1);
}

/** An absolute path with `.`, `..`, repeated and trailing slashes resolved. */
function cleanAbsolute(path: string): string {
  const parts: string[] = [];
  for (const part of path.split("/")) {
    if (part === "" || part === ".") continue;
    if (part === "..") parts.pop();
    else parts.push(part);
  }
  return `/${parts.join("/")}`;
}

function within(parent: string, path: string): boolean {
  return path === parent || path.startsWith(parent === "/" ? "/" : `${parent}/`);
}

/**
 * Whether two folders are the same or one is inside the other: two agents
 * there would edit the same files (§4.1). Only absolute paths can be
 * compared here; the worker checks every folder again after resolving it.
 */
export function foldersOverlap(a: string, b: string): boolean {
  if (!a.startsWith("/") || !b.startsWith("/")) return false;
  const x = cleanAbsolute(a);
  const y = cleanAbsolute(b);
  return within(x, y) || within(y, x);
}

/**
 * Whether the folder a request asked for is the one a session runs in. The
 * worker records the resolved path; an absolute request is compared after
 * cleaning. One starting with ~/ never matches: the API does not give the
 * worker's home directory, and its part after ~ alone could be any folder
 * that ends the same way (~/blog and /home/me/projects/blog). A symlink can
 * make an absolute one differ too.
 */
export function sameFolder(asked: string, dir: string): boolean {
  if (!asked.startsWith("/") || !dir.startsWith("/")) return false;
  return cleanAbsolute(asked) === cleanAbsolute(dir);
}

/**
 * Who runs in a folder, or around or inside it, if anyone: "Claude Code is
 * running here". The Home tab does not count: it runs in the projects root,
 * around every folder, and the worker exempts it (D-046).
 */
export function folderInUse(
  path: string,
  live: TerminalSession[],
  exceptSessionId?: string,
): string | null {
  for (const s of live) {
    if (s.id === exceptSessionId || s.status !== "running" || !s.workspace_dir) continue;
    if (s.slot === "home") continue;
    if (!foldersOverlap(s.workspace_dir, path)) continue;
    const agent = formatAgentLabel(s.agent_type);
    return cleanAbsolute(s.workspace_dir) === cleanAbsolute(path)
      ? `${agent} is running here`
      : `${agent} is running in ${folderName(s.workspace_dir)}`;
  }
  return null;
}

export interface FolderChoice {
  /** As the worker listed it: absolute and resolved. */
  path: string;
  name: string;
  /** Relative to the projects root when inside it, else the whole path. */
  shown: string;
  git: boolean;
  /** Why it cannot be chosen, or null. */
  busy: string | null;
  /** The tab's own folder, when changing it. */
  current: boolean;
}

/**
 * The folders to offer: git repositories first, and in each group the
 * free ones before the taken ones, otherwise in the worker's order. A folder where an agent runs, starts, or that holds or sits inside
 * one, is offered but disabled and says who (§4.9). `exceptSessionId` is the
 * tab being changed: its agent does not count, and if it is running, its
 * folder is marked current.
 */
export function folderChoices(
  projects: Projects | null | undefined,
  sessions: TerminalSession[],
  pending: TerminalRequest[],
  exceptSessionId?: string,
): FolderChoice[] {
  if (!projects) return [];
  const root = projects.root.replace(/\/+$/, "");
  const own = sessions.find((s) => s.id === exceptSessionId && s.status === "running");
  const starting = pending.filter(
    (r) => r.state === "pending" && r.kind === "start" && r.directory.startsWith("/"),
  );
  const choices = projects.items.map((item): FolderChoice => {
    const current =
      own !== undefined &&
      Boolean(own.workspace_dir) &&
      cleanAbsolute(own.workspace_dir) === cleanAbsolute(item.path);
    const startingHere = starting.find((r) => foldersOverlap(r.directory, item.path));
    return {
      path: item.path,
      name: folderName(item.path),
      shown:
        root !== "" && item.path.startsWith(`${root}/`)
          ? item.path.slice(root.length + 1)
          : item.path,
      git: item.git,
      current,
      busy: current
        ? null
        : (folderInUse(item.path, sessions, exceptSessionId) ??
          (startingHere ? `${formatAgentLabel(startingHere.agent_type)} is starting here` : null)),
    };
  });
  // Git repositories first; within each, the folders that can be chosen
  // before those that cannot, so a free one is in view without scrolling.
  // Stable: the worker's order holds within each group.
  const open = (c: FolderChoice) => c.busy === null && !c.current;
  return [
    ...choices.filter((c) => c.git && open(c)),
    ...choices.filter((c) => c.git && !open(c)),
    ...choices.filter((c) => !c.git && open(c)),
    ...choices.filter((c) => !c.git && !open(c)),
  ];
}

/** The choices whose name or path contains the query, ignoring case. */
export function filterFolders(choices: FolderChoice[], query: string): FolderChoice[] {
  const q = query.trim().toLowerCase();
  if (q === "") return choices;
  return choices.filter(
    (c) => c.path.toLowerCase().includes(q) || c.shown.toLowerCase().includes(q),
  );
}

/**
 * What is wrong with a typed folder, or null. The same rule as the control
 * plane's (an absolute path, or one starting with ~/); whether the folder
 * exists and may be used is for the worker to say.
 */
export function typedPathProblem(path: string): string | null {
  const p = path.trim();
  if (p === "") return "Type the folder's path.";
  if (p.length > 4096) return "That path is too long.";
  if (/[\u0000-\u001f\u007f]/.test(p)) return "That path has control characters in it.";
  if (p === "~" || p.startsWith("~/") || p.startsWith("/")) return null;
  return "Use an absolute path, or one starting with ~/";
}
