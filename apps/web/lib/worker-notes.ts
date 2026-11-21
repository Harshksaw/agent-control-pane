import type { Worker, WorkerUpdate } from "@ro/api-client";

// A worker's tags and notes (D-034, spec §13). The rules copy the server's
// (go/internal/domain/worker/notes.go) so the editor can say what is wrong
// before sending; the server still decides, and its 400 is shown as it is.

export const MAX_TAGS = 12;
export const MAX_TAG_LENGTH = 32;
export const MAX_NOTES_LENGTH = 4000;
/** Tags a card shows before "+N". */
export const CARD_TAGS = 3;

const TAG_PATTERN = /^[a-z0-9][a-z0-9._/-]*$/;
// Go's unicode.IsControl: C0, DEL and C1. Newline and tab are allowed.
const REFUSED_CONTROL = /[\u0000-\u0008\u000b-\u001f\u007f-\u009f]/;

/** Characters as the server counts them (code points, not UTF-16 units). */
export function charCount(s: string): number {
  return [...s].length;
}

/** The tag the server would store for this text, or null when it would refuse it. */
export function normalizeTag(s: string): string | null {
  const t = s.trim().toLowerCase().replace(/\s+/g, "-");
  if (charCount(t) > MAX_TAG_LENGTH || !TAG_PATTERN.test(t)) return null;
  return t;
}

export const TAG_RULE =
  "Tags are up to 32 characters from a-z, 0-9, - _ . and /, starting with a letter or digit.";

/**
 * Adds what was typed in the tag input to the tags: comma-separated, each
 * normalised, duplicates dropped. Returns the new list, or the problem.
 */
export function addTags(
  tags: readonly string[],
  typed: string,
): { tags: string[]; problem: null } | { tags: null; problem: string } {
  const out = [...tags];
  for (const part of typed.split(",")) {
    if (part.trim() === "") continue;
    const t = normalizeTag(part);
    if (t === null) return { tags: null, problem: `"${part.trim()}": ${TAG_RULE}` };
    if (!out.includes(t)) out.push(t);
  }
  if (out.length > MAX_TAGS) return { tags: null, problem: `At most ${MAX_TAGS} tags.` };
  return { tags: out, problem: null };
}

/** The notes the server would store: "\r\n" made "\n", trimmed; "" means none. */
export function normalizeNotes(s: string): string {
  return s.replace(/\r\n/g, "\n").trim();
}

/** Why the server would refuse these notes, or null. */
export function notesProblem(s: string): string | null {
  const n = normalizeNotes(s);
  if (charCount(n) > MAX_NOTES_LENGTH) return `At most ${MAX_NOTES_LENGTH} characters.`;
  if (REFUSED_CONTROL.test(n)) return "No control characters other than newline and tab.";
  return null;
}

/** The first line of the notes: the card's short description. */
export function notesSummary(notes: string | null | undefined): string | null {
  if (!notes) return null;
  const first = notes.split("\n", 1)[0]!.trim();
  return first === "" ? null : first;
}

/** The PATCH body for an edit: only what changed, so an unchanged field appends no event. */
export function notesUpdate(
  worker: Pick<Worker, "tags" | "notes">,
  tags: readonly string[],
  notes: string,
): WorkerUpdate {
  const update: WorkerUpdate = {};
  const before = worker.tags ?? [];
  if (tags.length !== before.length || tags.some((t, i) => t !== before[i])) {
    update.tags = [...tags];
  }
  const n = normalizeNotes(notes);
  if (n !== (worker.notes ?? "")) update.notes = n === "" ? null : n;
  return update;
}

export interface TagCount {
  tag: string;
  count: number;
}

/** The tags the workers carry, sorted, with how many carry each. */
export function tagCounts(workers: readonly Pick<Worker, "tags">[]): TagCount[] {
  const counts = new Map<string, number>();
  for (const w of workers) {
    for (const t of w.tags ?? []) counts.set(t, (counts.get(t) ?? 0) + 1);
  }
  return [...counts]
    .map(([tag, count]) => ({ tag, count }))
    .sort((a, b) => (a.tag < b.tag ? -1 : a.tag > b.tag ? 1 : 0));
}

/** The tag in `?tag=`, as the server would store it, or null when absent or not a tag. */
export function tagFromQuery(value: string | null): string | null {
  return value === null ? null : normalizeTag(value);
}

/**
 * Tags in use to suggest while typing: not already chosen, starting with
 * what was typed (everything when nothing is), at most `limit`.
 */
export function tagSuggestions(
  inUse: readonly string[],
  chosen: readonly string[],
  typed: string,
  limit = 8,
): string[] {
  const prefix = typed.trim().toLowerCase().replace(/\s+/g, "-");
  return inUse.filter((t) => !chosen.includes(t) && t.startsWith(prefix)).slice(0, limit);
}
