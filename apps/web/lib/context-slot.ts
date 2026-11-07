import type { ContextFile, DirectoryListing, FileEntry, Worker } from "@ro/api-client";

import { formatBytes } from "./file-browser";

// The context slot (D-069, spec docs/superpowers/specs/2026-11-03-context-slot-design.md
// §4.6): a project's .ro-context/ folder on the worker, which the owner fills
// from the browser so that an agent in that folder can read the files.

/** The slot's folder, inside the project. */
export const SLOT_DIR = ".ro-context";

// The control plane's and the worker's caps (§4.3), checked here first: a
// refusal of a large body may reach XMLHttpRequest as a network error rather
// than an answer (C4 found Next's rewrite resets the connection at times).
export const MAX_FILE_BYTES = 50 * 1024 * 1024;
export const SLOT_MAX_BYTES = 200 * 1024 * 1024;
export const SLOT_MAX_FILES = 100;

/** After a busy answer, one more try this much later; then the page says so. */
export const BUSY_RETRY_MS = 1_000;

export const NOT_SUPPORTED_TEXT = "Update this worker to add files";
export const OFFLINE_TEXT = "This machine is offline. Add files when it reconnects.";
export const SENSITIVE_TEXT =
  "This file may hold passwords or keys, and every agent in this folder can read it. Add it anyway?";
export const TOO_LARGE_TEXT = `The limit is ${formatBytes(MAX_FILE_BYTES)} a file.`;
export const SLOT_FULL_TEXT = `This project's context folder is full: at most ${SLOT_MAX_FILES} files and ${formatBytes(SLOT_MAX_BYTES)}. Delete a file first.`;
export const PROXY_TOO_LARGE_TEXT =
  "A proxy in front of Run Control refused this size: see the install guide.";
export const TIMEOUT_TEXT =
  "The worker did not answer in time. The file may have been stored, so the list was refreshed.";
export const DROPPED_TEXT =
  "The upload was refused or the connection dropped. Try again.";

/** The slot of a project folder: where its files are listed. */
export function slotPath(folder: string): string {
  return `${folder.replace(/\/+$/, "")}/${SLOT_DIR}`;
}

/**
 * The folder whose slot the Explorer shows: the selected tab's project, or
 * null for none. The Home tab's folder is the projects root, not a project,
 * so it has no slot in v1.
 */
export function slotFolder(tab: { slot: string; directory?: string | null; session: { workspace_dir: string } | null } | null): string | null {
  if (!tab || tab.slot === "home") return null;
  const folder = tab.session?.workspace_dir || tab.directory || "";
  return folder === "" ? null : folder;
}

/**
 * The files in a slot's listing, in order: the worker's own .gitignore, the
 * part files of uploads in progress (or killed mid-way) and anything that is
 * not a regular file are left out.
 */
export function slotFiles(listing: DirectoryListing | null | undefined): FileEntry[] {
  if (!listing) return [];
  return listing.entries.filter(
    (e) => e.kind === "file" && e.name !== ".gitignore" && !e.name.endsWith(".part") && e.path,
  );
}

/** The slot's files and bytes, as its cap counts them. */
export function slotUsage(files: FileEntry[]): { count: number; bytes: number } {
  return { count: files.length, bytes: files.reduce((sum, f) => sum + (f.size ?? 0), 0) };
}

// The worker's sensitive names (go/internal/worker/files/sensitive.go), as
// path.Match patterns in lower case. The worker decides; asking here first
// keeps a refusal from arriving as a dropped connection.
const SENSITIVE_PATTERNS = [
  ".env", ".env.*",
  "*.pem", "*.key", "*.p12", "*.pfx",
  "id_rsa*", "id_ecdsa*", "id_ed25519*",
  ".netrc", ".npmrc", ".pypirc", ".git-credentials",
  "credentials", "credentials.json", "hosts.yml",
];

const SENSITIVE_RES = SENSITIVE_PATTERNS.map(
  (p) => new RegExp(`^${p.replace(/[.+^${}()|[\]\\]/g, "\\$&").replace(/\*/g, "[^/]*").replace(/\?/g, "[^/]")}$`),
);

/** Whether the worker would ask before storing a file with this name. */
export function isSensitiveName(name: string): boolean {
  const base = name.split(/[\\/]/).pop() ?? name;
  const lower = base.toLowerCase();
  return SENSITIVE_RES.some((re) => re.test(lower));
}

/** Why a file cannot be sent, from what the page knows, or null to send it. */
export function preflight(
  file: { name: string; size: number },
  files: FileEntry[],
): "too_large" | "slot_full" | null {
  if (file.size > MAX_FILE_BYTES) return "too_large";
  const { count, bytes } = slotUsage(files);
  if (count + 1 > SLOT_MAX_FILES || bytes + file.size > SLOT_MAX_BYTES) return "slot_full";
  return null;
}

/**
 * Why no file can be added to this worker's slots now, or null. The slot is
 * listed through the file browser, which every worker with a slot has; one
 * without it is asked nothing.
 */
export function slotBlock(worker: Pick<Worker, "status" | "context_slot" | "file_browser">): {
  code: "worker_offline" | "not_supported";
  text: string;
} | null {
  if (worker.status !== "online") return { code: "worker_offline", text: OFFLINE_TEXT };
  if (worker.context_slot === false || worker.file_browser === false) {
    return { code: "not_supported", text: NOT_SUPPORTED_TEXT };
  }
  return null;
}

/**
 * What Insert puts in the terminal: the path from the tab's folder, in
 * double quotes if it has a space. Never an Enter (D-069). The worker keeps
 * only letters, digits, ".", "_", "-" and spaces in a name, so nothing else
 * needs quoting; anything else is quoted all the same.
 */
export function insertText(name: string): string {
  // A control character would act in the terminal: a carriage return is Enter.
  const path = `${SLOT_DIR}/${name.replace(/[\u0000-\u001f\u007f-\u009f]/g, "_")}`;
  if (/^[\p{L}\p{N}._/-]+$/u.test(path)) return path;
  return `"${path.replace(/["\\$`]/g, "\\$&")}"`;
}

/** The outcome of one upload, as the page shows it. */
export type UploadResult =
  | { kind: "stored"; file: ContextFile }
  | { kind: "problem"; status: number; code: string; detail?: string | undefined }
  | { kind: "network" }
  | { kind: "aborted" };

/**
 * Reads an XMLHttpRequest's answer. A problem has a code; a 413 without one
 * came from a proxy in front of the control plane, not from it.
 */
export function readUploadAnswer(status: number, contentType: string | null, body: string): UploadResult {
  if (status === 0) return { kind: "network" };
  let parsed: unknown = null;
  try {
    parsed = JSON.parse(body);
  } catch {
    parsed = null;
  }
  if (status === 201 && isContextFile(parsed)) return { kind: "stored", file: parsed };
  const problem =
    contentType?.includes("json") && parsed && typeof parsed === "object" ? (parsed as Record<string, unknown>) : null;
  const code = typeof problem?.code === "string" ? problem.code : null;
  const detail = typeof problem?.detail === "string" && problem.detail ? problem.detail : undefined;
  if (code) return { kind: "problem", status, code, detail };
  if (status === 413) return { kind: "problem", status, code: "proxy_too_large" };
  return { kind: "problem", status, code: "http" };
}

function isContextFile(v: unknown): v is ContextFile {
  if (!v || typeof v !== "object") return false;
  const f = v as Record<string, unknown>;
  return typeof f.name === "string" && typeof f.path === "string" && typeof f.size === "number";
}

const TEXTS: Record<string, string> = {
  not_supported: NOT_SUPPORTED_TEXT,
  worker_offline: OFFLINE_TEXT,
  busy: "The worker is taking another file. Try again in a moment.",
  too_large: TOO_LARGE_TEXT,
  proxy_too_large: PROXY_TOO_LARGE_TEXT,
  length_required: "The browser sent no size for this file. Try again.",
  slot_full: SLOT_FULL_TEXT,
  no_space: "The worker's disk is nearly full, so the file was not stored.",
  permission_denied: "The worker's user is not allowed to write in this folder.",
  invalid_name: "Nothing is left of this name once it is made safe. Rename the file and try again.",
  invalid_path: "This folder's path cannot be used.",
  outside_root: "This folder is outside the projects folder, or its context folder is a link, so nothing was stored.",
  not_a_directory: "This is not a folder.",
  not_found: "This folder is no longer there.",
  incomplete_body: "The upload was cut off before it ended. Try again.",
  worker_timeout: TIMEOUT_TEXT,
  worker_error: "The worker could not store this file.",
  network: DROPPED_TEXT,
};

/** A failed upload or removal in words. The worker's detail is kept only where it says more. */
export function uploadProblemText(code: string, status: number, detail?: string): { text: string; detail?: string | undefined } {
  const text = TEXTS[code];
  if (text) return { text, detail: code === "worker_error" || code === "permission_denied" ? detail : undefined };
  return { text: `The file was not stored (HTTP ${status}).`, detail };
}

/** Whether Retry helps. After a timeout the file may be there: retrying would make a second copy. */
export function canRetry(code: string): boolean {
  return !["worker_timeout", "not_supported", "too_large", "slot_full", "invalid_name", "outside_root", "not_a_directory", "proxy_too_large"].includes(code);
}

/** How much of the file was sent, as a percentage; "" without a size. */
export function progressText(loaded: number, total: number): string {
  if (total <= 0) return "";
  return `${Math.floor((Math.min(loaded, total) / total) * 100)}%`;
}
