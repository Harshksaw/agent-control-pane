// Links inside a rendered Markdown file, and the open file's place in the
// page address. Pure functions, tested without a browser.

/** Names rendered as Markdown. */
export function isMarkdown(name: string): boolean {
  return /\.(md|markdown|mdown|mkd)$/i.test(name);
}

export type LinkTarget =
  /** Another file on the worker: opened in the file pane. */
  | { kind: "file"; path: string; anchor: string | null }
  /** A heading in the file being read. */
  | { kind: "anchor"; id: string }
  /** A web page: opened in a new browser tab. */
  | { kind: "external"; url: string }
  /** Anything else (javascript:, data:, a path above the root): not followed. */
  | { kind: "blocked" };

const EXTERNAL = /^(https?:|mailto:)/i;
const SCHEME = /^[a-z][a-z0-9+.-]*:/i;

/** dirname of an absolute POSIX path; "/" for a top-level entry. */
export function dirname(path: string): string {
  const i = path.lastIndexOf("/");
  return i <= 0 ? "/" : path.slice(0, i);
}

/** basename of a POSIX path. */
export function basename(path: string): string {
  const trimmed = path.endsWith("/") && path.length > 1 ? path.slice(0, -1) : path;
  return trimmed.slice(trimmed.lastIndexOf("/") + 1);
}

/**
 * Joins and normalises POSIX segments onto an absolute base. Returns null
 * when `..` would climb above `/`.
 */
function join(base: string, rel: string): string | null {
  const out = base.split("/").filter(Boolean);
  for (const seg of rel.split("/")) {
    if (seg === "" || seg === ".") continue;
    if (seg === "..") {
      if (out.length === 0) return null;
      out.pop();
      continue;
    }
    out.push(seg);
  }
  return `/${out.join("/")}`;
}

/** Whether path is root or inside it. */
function within(path: string, root: string): boolean {
  if (root === "/") return true;
  return path === root || path.startsWith(`${root}/`);
}

/**
 * Where a link in a Markdown file leads.
 *
 * - `#heading` is a heading in the same file.
 * - `http(s):` and `mailto:` are external.
 * - A relative path (`docs/plan.md`, `../README.md`) is resolved against the
 *   file's folder; a path starting with `/` against `root`, the folder the
 *   Explorer shows, as a repository's README means it. The query is dropped;
 *   a `#fragment` is kept as the heading to scroll to.
 * - A file outside `root` is not followed, nor is any other scheme.
 */
export function resolveLink(href: string, fromPath: string, root: string): LinkTarget {
  const raw = href.trim();
  if (raw === "") return { kind: "blocked" };
  if (raw.startsWith("#")) {
    const id = safeDecode(raw.slice(1));
    return id ? { kind: "anchor", id } : { kind: "blocked" };
  }
  if (EXTERNAL.test(raw)) return { kind: "external", url: raw };
  if (SCHEME.test(raw) || raw.startsWith("//")) return { kind: "blocked" };

  const hashAt = raw.indexOf("#");
  const anchor = hashAt >= 0 ? safeDecode(raw.slice(hashAt + 1)) || null : null;
  let rel = hashAt >= 0 ? raw.slice(0, hashAt) : raw;
  const queryAt = rel.indexOf("?");
  if (queryAt >= 0) rel = rel.slice(0, queryAt);
  const decoded = safeDecode(rel);
  if (decoded === null || decoded === "" || decoded.includes("\0")) return { kind: "blocked" };

  const base = decoded.startsWith("/") ? root : dirname(fromPath);
  const path = join(base, decoded);
  if (path === null || !within(path, root)) return { kind: "blocked" };
  return { kind: "file", path, anchor };
}

function safeDecode(s: string): string | null {
  try {
    return decodeURIComponent(s);
  } catch {
    return null;
  }
}

/**
 * The id a heading gets, so `#some-heading` links reach it: lower case,
 * punctuation dropped, spaces as dashes, as GitHub does.
 */
export function slugify(text: string): string {
  return text
    .trim()
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, "")
    .replace(/\s/g, "-");
}

const FILE_PARAM = "file";

/**
 * The open file from the page address's fragment (`#file=/abs/path`), or
 * null. The path lives in the fragment, never the query, so it is never
 * sent to the server or written to its logs.
 */
export function readFileHash(hash: string): string | null {
  const params = new URLSearchParams(hash.startsWith("#") ? hash.slice(1) : hash);
  const path = params.get(FILE_PARAM);
  if (!path || !path.startsWith("/") || path.includes("\0")) return null;
  return path;
}

/** The fragment for an open file, or "" when none is open. */
export function fileHash(path: string | null): string {
  if (!path) return "";
  const params = new URLSearchParams();
  params.set(FILE_PARAM, path);
  return `#${params.toString()}`;
}
