"use client";

import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { ApiError, type Worker, type WorkerUpdate } from "@ro/api-client";
import { Button, CollapsibleSection, Input, Pencil, X, cn } from "@ro/ui";

import { api } from "@/lib/api";
import {
  MAX_NOTES_LENGTH,
  addTags,
  charCount,
  normalizeNotes,
  notesProblem,
  notesUpdate,
  tagCounts,
  tagSuggestions,
} from "@/lib/worker-notes";
import { TagChip } from "../tag-chip";

interface NotesSectionProps {
  worker: Worker;
  /** Sends the change; the editor closes when it resolves and shows its error when it throws. */
  onSave: (update: WorkerUpdate) => Promise<void>;
  /** "rail" in the terminal tab's side panel, "details" atop the Details tab. */
  variant: "rail" | "details";
  open?: boolean | undefined;
  onOpenChange?: ((open: boolean) => void) | undefined;
}

const styles = {
  rail: {
    panel:
      "rounded-xl border border-zinc-200 bg-white p-3.5 text-xs shadow-sm dark:border-zinc-800 dark:bg-zinc-900",
    title:
      "font-mono text-[11px] font-semibold uppercase tracking-wider text-zinc-500 dark:text-zinc-400",
    body: "mt-3",
  },
  details: {
    panel:
      "rounded-xl border border-zinc-200 bg-white p-4 text-sm shadow-sm sm:p-6 dark:border-zinc-800 dark:bg-zinc-900",
    title: "text-sm font-semibold text-zinc-900 dark:text-zinc-100",
    body: "mt-4 border-t border-zinc-100 pt-4 dark:border-zinc-800",
  },
};

/**
 * The worker's tags and notes (D-034, spec §13.3): plain text to read, and
 * an editor whose fields hold the keyboard, so nothing typed reaches the
 * terminal.
 */
export function NotesSection({ worker, onSave, variant, open, onOpenChange }: NotesSectionProps) {
  const [editing, setEditing] = useState(false);
  const s = styles[variant];
  const tags = worker.tags ?? [];
  const empty = tags.length === 0 && !worker.notes;

  const startEditing = () => {
    if (open === false) onOpenChange?.(true);
    setEditing(true);
  };

  return (
    <CollapsibleSection
      data-testid={`${variant}-notes`}
      title={<span className={s.title}>Notes</span>}
      {...(open === undefined ? {} : { open })}
      {...(onOpenChange ? { onOpenChange } : {})}
      className={s.panel}
      bodyClassName={s.body}
      actions={
        !editing &&
        !empty && (
          <button
            type="button"
            data-testid="notes-edit-button"
            onClick={startEditing}
            className="inline-flex shrink-0 items-center gap-1 text-xs font-semibold text-blue-600 transition-colors hover:text-blue-700 dark:text-blue-400 dark:hover:text-blue-300"
          >
            <Pencil className="h-3 w-3" />
            Edit
          </button>
        )
      }
    >
      {editing ? (
        // Mounted only while editing, so each edit starts from the worker as it is.
        <NotesEditor
          worker={worker}
          onSave={async (update) => {
            await onSave(update);
            setEditing(false);
          }}
          onCancel={() => setEditing(false)}
        />
      ) : empty ? (
        <button
          type="button"
          data-testid="notes-add-button"
          onClick={startEditing}
          className="w-full rounded-lg border border-dashed border-zinc-300 px-3 py-3 text-left text-xs text-zinc-500 transition-colors hover:border-blue-400 hover:text-blue-600 dark:border-zinc-700 dark:text-zinc-400 dark:hover:border-blue-500 dark:hover:text-blue-300"
        >
          Add notes and tags
        </button>
      ) : (
        <div className="space-y-2.5">
          {tags.length > 0 && (
            <div data-testid="notes-tags" className="flex flex-wrap gap-1">
              {tags.map((t) => (
                <TagChip key={t} tag={t} />
              ))}
            </div>
          )}
          {worker.notes && (
            // Plain text: never Markdown or HTML, and links are not made (§13.1).
            <p
              data-testid="notes-text"
              className="whitespace-pre-wrap break-words text-zinc-700 dark:text-zinc-300"
            >
              {worker.notes}
            </p>
          )}
        </div>
      )}
    </CollapsibleSection>
  );
}

function NotesEditor({
  worker,
  onSave,
  onCancel,
}: {
  worker: Worker;
  onSave: (update: WorkerUpdate) => Promise<void>;
  onCancel: () => void;
}) {
  const [tags, setTags] = useState<string[]>(worker.tags ?? []);
  const [typed, setTyped] = useState("");
  const [tagProblem, setTagProblem] = useState<string | null>(null);
  const [notes, setNotes] = useState(worker.notes ?? "");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [inUse, setInUse] = useState<string[]>([]);
  const textareaRef = useRef<HTMLTextAreaElement>(null);

  // The tags the account's workers carry, for suggestions. Without them the editor still works.
  useEffect(() => {
    let active = true;
    api
      .listWorkers()
      .then((ws) => {
        if (active) setInUse(tagCounts(ws).map((c) => c.tag));
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, []);

  // The textarea holds the keyboard while editing (§13.3).
  useEffect(() => {
    textareaRef.current?.focus();
  }, []);

  const notesIssue = notesProblem(notes);
  const count = charCount(normalizeNotes(notes));
  const suggestions = tagSuggestions(inUse, tags, typed);

  /** Adds what is typed; returns the tags, or null when it is refused. */
  const commitTyped = (text = typed): string[] | null => {
    const result = addTags(tags, text);
    if (result.tags === null) {
      setTagProblem(result.problem);
      return null;
    }
    setTags(result.tags);
    setTyped("");
    setTagProblem(null);
    return result.tags;
  };

  const save = async () => {
    if (saving || notesIssue) return;
    const finalTags = commitTyped();
    if (finalTags === null) return;
    const update = notesUpdate(worker, finalTags, notes);
    if (Object.keys(update).length === 0) {
      onCancel();
      return;
    }
    setSaving(true);
    setError(null);
    try {
      await onSave(update);
    } catch (err) {
      setError(
        err instanceof ApiError && err.problem?.detail
          ? err.problem.detail
          : "Could not save. Try again.",
      );
      setSaving(false);
    }
  };

  const saveOnModEnter = (e: KeyboardEvent) => {
    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      e.stopPropagation();
      void save();
      return true;
    }
    return false;
  };

  const onTagKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (saveOnModEnter(e)) return;
    if (e.key === "Enter" || e.key === ",") {
      e.preventDefault();
      commitTyped();
    } else if (e.key === "Backspace" && typed === "" && tags.length > 0) {
      e.preventDefault();
      setTags(tags.slice(0, -1));
      setTagProblem(null);
    }
  };

  // A pasted "a, b, c" adds every part before the last comma.
  const onTagChange = (value: string) => {
    setError(null);
    const cut = value.lastIndexOf(",");
    if (cut === -1) {
      setTyped(value);
      setTagProblem(null);
      return;
    }
    const result = addTags(tags, value.slice(0, cut));
    if (result.tags === null) {
      setTyped(value);
      setTagProblem(result.problem);
      return;
    }
    setTags(result.tags);
    setTyped(value.slice(cut + 1).trimStart());
    setTagProblem(null);
  };

  return (
    <form
      data-testid="notes-editor"
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        void save();
      }}
    >
      <div className="space-y-1.5">
        <label
          htmlFor="notes-tag-input"
          className="text-xs font-medium text-zinc-700 dark:text-zinc-300"
        >
          Tags
        </label>
        {tags.length > 0 && (
          <div data-testid="notes-editor-tags" className="flex flex-wrap gap-1">
            {tags.map((t) => (
              <TagChip key={t} tag={t} data-testid="notes-editor-tag">
                <button
                  type="button"
                  aria-label={`Remove ${t}`}
                  onClick={() => setTags(tags.filter((x) => x !== t))}
                  className="-mr-0.5 rounded text-zinc-400 hover:text-zinc-700 dark:hover:text-zinc-100"
                >
                  <X className="h-3 w-3" />
                </button>
              </TagChip>
            ))}
          </div>
        )}
        <Input
          id="notes-tag-input"
          data-testid="notes-tag-input"
          value={typed}
          onChange={(e) => onTagChange(e.target.value)}
          onKeyDown={onTagKey}
          placeholder="Add a tag, Enter or comma to add"
          autoComplete="off"
          spellCheck={false}
          aria-invalid={tagProblem !== null}
          className="h-8 text-xs"
        />
        {suggestions.length > 0 && (
          <div data-testid="notes-tag-suggestions" className="flex flex-wrap gap-1">
            {suggestions.map((t) => (
              <TagChip key={t} tag={t} onClick={() => commitTyped(t)} title={`Add ${t}`}>
                <span className="text-zinc-400">+</span>
              </TagChip>
            ))}
          </div>
        )}
        {tagProblem && (
          <p data-testid="notes-tag-problem" className="text-xs text-rose-600 dark:text-rose-400">
            {tagProblem}
          </p>
        )}
      </div>

      <div className="space-y-1.5">
        <label
          htmlFor="notes-textarea"
          className="text-xs font-medium text-zinc-700 dark:text-zinc-300"
        >
          Notes
        </label>
        <textarea
          id="notes-textarea"
          ref={textareaRef}
          data-testid="notes-textarea"
          value={notes}
          onChange={(e) => {
            setNotes(e.target.value);
            setError(null);
          }}
          onKeyDown={saveOnModEnter}
          rows={6}
          placeholder="What this machine is for, where things are. The first line shows on its card."
          aria-invalid={notesIssue !== null}
          className="block w-full resize-y rounded-lg border border-zinc-300 bg-white px-3 py-2 text-xs text-zinc-900 shadow-2xs placeholder:text-zinc-400 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-zinc-950 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100 dark:placeholder:text-zinc-500 dark:focus-visible:ring-zinc-300"
        />
        <div className="flex items-start justify-between gap-3 text-[11px]">
          <span
            className={notesIssue ? "text-rose-600 dark:text-rose-400" : "text-zinc-400"}
            data-testid="notes-hint"
          >
            {notesIssue ?? "Don't paste secrets here."}
          </span>
          <span
            data-testid="notes-count"
            className={cn(
              "shrink-0 font-mono",
              count > MAX_NOTES_LENGTH ? "text-rose-600 dark:text-rose-400" : "text-zinc-400",
            )}
          >
            {count}/{MAX_NOTES_LENGTH}
          </span>
        </div>
      </div>

      {error && (
        <p
          role="alert"
          data-testid="notes-error"
          className="text-xs text-rose-600 dark:text-rose-400"
        >
          {error}
        </p>
      )}

      <div className="flex items-center justify-end gap-2">
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={onCancel}
          disabled={saving}
          data-testid="notes-cancel-button"
        >
          Cancel
        </Button>
        <Button
          type="submit"
          size="sm"
          disabled={saving || notesIssue !== null}
          data-testid="notes-save-button"
          title="Save (⌘Enter)"
        >
          {saving ? "Saving…" : "Save"}
        </Button>
      </div>
    </form>
  );
}
