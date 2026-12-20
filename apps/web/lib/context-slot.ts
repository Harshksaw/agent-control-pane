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
export const DROPPED_TEXT = "The upload was refused or the connection dropped. Try again.";

/** The slot of a project folder: where its files are listed. */
export function slotPath(folder: string): string {
  return `${folder.replace(/\/+$/, "")}/${SLOT_DIR}`;
}

/**
 * The folder whose slot the Explorer shows: the selected tab's project, or
 * null for none. The Home tab's folder is the projects root, not a project,
 * so it has no slot in v1.
 */
export function slotFolder(
  tab: {
    slot: string;
    directory?: string | null;
    session: { workspace_dir: string } | null;
  } | null,
): string | null {
  if (!tab || tab.slot === "home") return null;
  const folder = tab.session?.workspace_dir || tab.directory || "";
  return folder === "" ? null : folder;
}

/**
 * An upload's part file, as the worker names it (.upload-<random>.part, in
 * any case). Only those are the worker's own; a "movie.part" the owner added
 * is a file like any other.
 */
export function isPartFile(name: string): boolean {
  const lower = name.toLowerCase();
  return lower.startsWith(".upload-") && lower.endsWith(".part");
}

/**
 * The files in a slot's listing, in order: the worker's own .gitignore, the
 * part files of uploads in progress (or killed mid-way) and anything that is
 * not a regular file are left out.
 */
export function slotFiles(listing: DirectoryListing | null | undefined): FileEntry[] {
  if (!listing) return [];
  return listing.entries.filter(
    (e) => e.kind === "file" && e.name !== ".gitignore" && !isPartFile(e.name) && e.path,
  );
}

export interface SlotUsage {
  count: number;
  bytes: number;
  /** Of those bytes, the part files': an upload in flight is one of them. */
  partBytes: number;
}

/** The worker deletes part files this old when an upload begins. */
export const PART_MAX_AGE_MS = 60 * 60 * 1000;

/**
 * What the slot's caps count, as the worker's checkRoom does: every entry but
 * .gitignore and part files, folders and links an agent made included, and
 * the bytes of every regular file, part files included.
 */
export function slotUsage(
  entries: readonly Pick<FileEntry, "name" | "kind" | "size" | "modified_at">[],
  nowMs: number = Date.now(),
): SlotUsage {
  let count = 0;
  let bytes = 0;
  let partBytes = 0;
  for (const e of entries) {
    if (e.name === ".gitignore") continue;
    const part = isPartFile(e.name) && e.kind === "file";
    if (part) {
      // Swept before the worker counts, so not counted here either.
      const modified = e.modified_at ? Date.parse(e.modified_at) : NaN;
      if (Number.isFinite(modified) && nowMs - modified > PART_MAX_AGE_MS) continue;
      partBytes += e.size ?? 0;
    } else {
      count++;
    }
    if (e.kind === "file") bytes += e.size ?? 0;
  }
  return { count, bytes, partBytes };
}

// The worker's sensitive names (go/internal/worker/files/sensitive.go), as
// path.Match patterns in lower case. The worker decides; asking here first
// keeps a refusal from arriving as a dropped connection.
const SENSITIVE_PATTERNS = [
  ".env",
  ".env.*",
  "*.pem",
  "*.key",
  "*.p12",
  "*.pfx",
  "id_rsa*",
  "id_ecdsa*",
  "id_ed25519*",
  ".netrc",
  ".npmrc",
  ".pypirc",
  ".git-credentials",
  "credentials",
  "credentials.json",
  "hosts.yml",
];

const SENSITIVE_RES = SENSITIVE_PATTERNS.map(
  (p) =>
    new RegExp(
      `^${p
        .replace(/[.+^${}()|[\]\\]/g, "\\$&")
        .replace(/\*/g, "[^/]*")
        .replace(/\?/g, "[^/]")}$`,
    ),
);

function matchesSensitive(name: string): boolean {
  const lower = name.toLowerCase();
  return SENSITIVE_RES.some((re) => re.test(lower));
}

const trimRight = (s: string) => s.replace(/[. ]+$/u, "");
const trimLeft = (s: string) => s.replace(/^[. ]+/u, "");

// The worker's invisible(): letters and marks that show nothing.
const INVISIBLE =
  /[\u034F\u115F\u1160\u17B4\u17B5\u3164\uFFA0\u180B-\u180F\uFE00-\uFE0F\u{E0100}-\u{E01EF}]/gu;

/**
 * Whether the worker would ask before storing a file with this name. As the
 * worker's cleanName judges it: the base name as sent, without trailing dots
 * and spaces, as cleaned (Go's IsDigit is \p{Nd}; invisible letters become
 * "_"), and with leading dots and spaces trimmed. So ".env " asks; " .env"
 * does not, on either side: it is stored as "env".
 */
export function isSensitiveName(name: string): boolean {
  const base = name.split(/[\\/]/).pop() ?? name;
  const mapped = mapName(base);
  const trimmed = trimLeft(mapped);
  return [base, trimRight(base), mapped, trimmed, trimRight(trimmed)].some(matchesSensitive);
}

// The worker's mapping: anything but a letter, digit (\p{Nd}), mark, ".", "_",
// "-" or space, and the invisible letters, become "_".
const mapName = (base: string) =>
  base.replace(INVISIBLE, "_").replace(/[^\p{L}\p{Nd}\p{M}._ -]/gu, "_");

// Go's path.Ext on a base name: from its last dot, or "".
const extOf = (name: string) => {
  const dot = name.lastIndexOf(".");
  return dot >= 0 ? name.slice(dot) : "";
};

// The worker's capName: at most 200 bytes, keeping an extension of up to 32
// and cutting the stem back to whole characters.
function capName(name: string): string {
  const enc = new TextEncoder();
  const bytes = enc.encode(name);
  if (bytes.length <= 200) return name;
  let ext = extOf(name);
  if (enc.encode(ext).length > 32) ext = "";
  const dec = new TextDecoder("utf-8", { fatal: true });
  for (let end = 200 - enc.encode(ext).length; end > 0; end--) {
    try {
      return dec.decode(bytes.slice(0, end)) + ext;
    } catch {
      // Cut inside a character: one byte less.
    }
  }
  return ext;
}

/**
 * Whether a listed slot file can be the one stored for a file sent with this
 * name: as the worker's cleanName stores it (the base name mapped, leading
 * dots and spaces trimmed, capped at 200 bytes), or numbered ("notes-2.md")
 * when that name was taken.
 */
export function storedAs(listed: string, sent: string): boolean {
  const trimmed = trimLeft(mapName(sent.split(/[\\/]/).pop() ?? sent));
  if (trimmed.trim() === "") return false;
  const cleaned = capName(trimmed);
  if (listed === cleaned) return true;
  const ext = extOf(cleaned);
  const stem = cleaned.slice(0, cleaned.length - ext.length);
  if (!listed.startsWith(stem + "-") || !listed.endsWith(ext)) return false;
  return /^[0-9]+$/.test(listed.slice(stem.length + 1, listed.length - ext.length));
}

/** Why a file cannot be sent, from what the page knows, or null to send it. */
export function preflight(
  file: { name: string; size: number },
  usage: Pick<SlotUsage, "count" | "bytes">,
): "too_large" | "slot_full" | null {
  if (file.size > MAX_FILE_BYTES) return "too_large";
  if (usage.count + 1 > SLOT_MAX_FILES || usage.bytes + file.size > SLOT_MAX_BYTES)
    return "slot_full";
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
 * single quotes if it holds anything but letters, digits, ".", "_", "-" and
 * "/". Never an Enter (D-069). Single quotes, not double: inside them a shell
 * expands nothing, not "$", "`" or an interactive shell's "!". The worker
 * cleans the names it stores; an agent may write others into the slot.
 */
export function insertText(name: string): string {
  // A control character would act in the terminal: a carriage return is Enter.
  const path = `${SLOT_DIR}/${name.replace(/[\u0000-\u001f\u007f-\u009f]/g, "_")}`;
  if (/^[\p{L}\p{N}._/-]+$/u.test(path)) return path;
  return `'${path.replace(/'/g, "'\\''")}'`;
}

/** Give unnamed clipboard screenshots distinct, recognizable names. */
export function namePastedFiles(files: File[], now: number = Date.now()): File[] {
  return files.map((file, index) =>
    file.type === "image/png" && (!file.name || file.name === "image.png")
      ? new File([file], `pasted-${now}${index ? `-${index + 1}` : ""}.png`, {
          type: file.type,
          lastModified: file.lastModified,
        })
      : file,
  );
}

/** Whether an upload is waiting, going, or asking: a paste waits for it. */
export function hasPendingUpload(uploads: readonly { state: string }[]): boolean {
  return uploads.some(
    (u) => u.state === "queued" || u.state === "uploading" || u.state === "confirm",
  );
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
export function readUploadAnswer(
  status: number,
  contentType: string | null,
  body: string,
): UploadResult {
  if (status === 0) return { kind: "network" };
  let parsed: unknown = null;
  try {
    parsed = JSON.parse(body);
  } catch {
    parsed = null;
  }
  if (status === 201) {
    // Stored, by the status: an answer that cannot be read must not invite a
    // retry, which would store it twice.
    return isContextFile(parsed)
      ? { kind: "stored", file: parsed }
      : { kind: "problem", status, code: "unknown_outcome" };
  }
  const problem =
    contentType?.includes("json") && parsed && typeof parsed === "object"
      ? (parsed as Record<string, unknown>)
      : null;
  const code = typeof problem?.code === "string" ? problem.code : null;
  const detail = typeof problem?.detail === "string" && problem.detail ? problem.detail : undefined;
  if (code) return { kind: "problem", status, code, detail };
  // The control plane's 401 has no code: the session ended.
  if (status === 401) return { kind: "problem", status, code: "signed_out" };
  if (status === 413) return { kind: "problem", status, code: "proxy_too_large" };
  // A proxy's own 502, 503 or 504: the control plane may have stored the file
  // before it went away.
  if (status === 502 || status === 503 || status === 504)
    return { kind: "problem", status, code: "unknown_outcome" };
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
  outside_root:
    "This folder is outside the projects folder, or its context folder is a link, so nothing was stored.",
  not_a_directory: "This is not a folder.",
  not_found: "This folder, or its worker, is no longer there.",
  signed_out: "You were signed out. Sign in again, then add the file.",
  unknown_outcome:
    "The answer could not be read. The file may have been stored, so the list was refreshed.",
  incomplete_body: "The upload was cut off before it ended. Try again.",
  worker_timeout: TIMEOUT_TEXT,
  worker_error: "The worker could not store this file.",
  network: DROPPED_TEXT,
};

/** A failed upload or removal in words. The worker's detail is kept only where it says more. */
export function uploadProblemText(
  code: string,
  status: number,
  detail?: string,
): { text: string; detail?: string | undefined } {
  const text = TEXTS[code];
  if (text)
    return {
      text,
      detail: code === "worker_error" || code === "permission_denied" ? detail : undefined,
    };
  return { text: `The file was not stored (HTTP ${status}).`, detail };
}

/** Whether Retry helps. After a timeout the file may be there: retrying would make a second copy. */
export function canRetry(code: string): boolean {
  return ![
    "worker_timeout",
    "unknown_outcome",
    "signed_out",
    "not_supported",
    "too_large",
    "slot_full",
    "invalid_name",
    "outside_root",
    "not_a_directory",
    "proxy_too_large",
  ].includes(code);
}

/** A failed Delete in words. */
export function removeProblemText(code: string, status: number): string {
  if (code === "network") return "Could not reach the control plane. Try again.";
  if (code === "signed_out" || status === 401)
    return "You were signed out. Sign in again, then delete the file.";
  if (code === "busy") return "The worker is busy. Try again in a moment.";
  if (code === "worker_offline")
    return "This machine is offline. Delete the file when it reconnects.";
  if (code === "not_supported") return "Update this worker to delete files.";
  if (code === "invalid_name") return "This is not a file the context folder can delete.";
  const text = TEXTS[code];
  if (text && !["worker_timeout", "unknown_outcome", "worker_error", "busy"].includes(code))
    return text;
  return `The file was not deleted (HTTP ${status}).`;
}

/** How much of the file was sent, as a percentage; "" without a size. */
export function progressText(loaded: number, total: number): string {
  if (total <= 0) return "";
  return `${Math.floor((Math.min(loaded, total) / total) * 100)}%`;
}
