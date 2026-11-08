"use client";

import { type KeyboardEvent, useEffect, useRef, useState } from "react";
import type { FileEntry, Worker } from "@ro/api-client";
import {
  Copy,
  LoaderCircle,
  Plus,
  RotateCcw,
  TextCursorInput,
  Trash2,
  TriangleAlert,
  X,
  cn,
} from "@ro/ui";

import { writeClipboard } from "@/lib/clipboard";
import { insertText, progressText, slotBlock } from "@/lib/context-slot";
import { formatBytes } from "@/lib/file-browser";
import type { ContextSlot, Upload } from "@/lib/hooks/use-context-slot";

/** How long a newly stored file stays marked. */
const MARK_MS = 6_000;

/** The time left of a mark made at `at`, in ms; 0 once it is over. */
function markLeft(at: number): number {
  return Math.max(0, MARK_MS - (Date.now() - at));
}

/** A held key's auto-repeat must not press Insert again and again. */
const noRepeat = (e: KeyboardEvent) => {
  if (e.repeat) e.preventDefault();
};

/** A name in a tooltip, isolated, as <bdi> isolates it on screen. */
const isolate = (s: string) => `\u2068${s}\u2069`;

const iconButton =
  "inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-zinc-500 transition-colors hover:bg-zinc-200/70 hover:text-zinc-800 disabled:pointer-events-none disabled:opacity-40 dark:text-zinc-400 dark:hover:bg-zinc-700/70 dark:hover:text-zinc-100";

export interface ContextSectionProps {
  worker: Worker;
  /** The selected tab's project folder; the section is not shown without one. */
  folder: string | null;
  slot: ContextSlot;
  /** Puts text in the selected tab's terminal, or null when none is running. */
  onInsert: ((text: string) => void) | null;
  /** Asks to delete a file; the page confirms first. */
  onDelete: (name: string) => void;
}

/**
 * The Context section at the top of the Explorer (D-069, spec §4.6): the
 * files the owner gave the agents of this tab's folder, with + to add more.
 * Insert puts a file's path in the terminal, never with Enter.
 */
export function ContextSection({ worker, folder, slot, onInsert, onDelete }: ContextSectionProps) {
  const input = useRef<HTMLInputElement>(null);
  const block = slotBlock(worker);
  const blockCode = block?.code ?? null;
  const { refresh } = slot;

  // Listed when shown, when the folder changes, when the worker comes back,
  // and when the window regains focus: an agent may have changed the slot.
  useEffect(() => {
    if (folder === null || blockCode) return;
    const kick = setTimeout(() => void refresh(folder), 0);
    const onFocus = () => void refresh(folder);
    window.addEventListener("focus", onFocus);
    return () => {
      clearTimeout(kick);
      window.removeEventListener("focus", onFocus);
    };
  }, [folder, blockCode, refresh]);

  if (folder === null) return null;
  const list = slot.lists[folder];
  const files = list?.files ?? [];
  const uploads = slot.uploads.filter((u) => u.folder === folder && u.state !== "stored");
  const marked = slot.justStored?.folder === folder ? slot.justStored : null;

  return (
    <div
      data-testid="context-section"
      className="shrink-0 border-b border-zinc-200/80 bg-blue-50/40 dark:border-zinc-800 dark:bg-blue-950/10"
      aria-label="Context"
      role="region"
    >
      <div className="flex items-center gap-2 px-3 pb-2 pt-3">
        <div className="min-w-0 flex-1">
          <h2 className="text-xs font-semibold text-zinc-800 dark:text-zinc-100">Context files</h2>
          <p className="mt-0.5 text-[11px] leading-4 text-zinc-500 dark:text-zinc-400">
            Files for agents in this folder
          </p>
        </div>
        <button
          type="button"
          data-testid="context-add-button"
          aria-label="Add files to this folder's context"
          title={block ? block.text : "Add files for the agents in this folder"}
          disabled={block !== null}
          onKeyDown={noRepeat}
          onClick={() => input.current?.click()}
          className="inline-flex h-8 shrink-0 items-center gap-1 rounded-md bg-blue-600 px-2.5 text-xs font-semibold text-white shadow-sm transition-colors hover:bg-blue-700 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-600 disabled:cursor-not-allowed disabled:opacity-40 dark:bg-blue-500 dark:hover:bg-blue-400"
        >
          <Plus aria-hidden="true" className="h-3.5 w-3.5" />
          Add
        </button>
        <input
          ref={input}
          type="file"
          multiple
          hidden
          data-testid="context-file-input"
          onChange={(e) => {
            const chosen = Array.from(e.target.files ?? []);
            // The same file chosen twice must still fire a change.
            e.target.value = "";
            slot.add(folder, chosen);
          }}
        />
      </div>

      {block ? (
        <p
          data-testid="context-blocked"
          data-code={block.code}
          className="px-3 pb-2 text-xs text-zinc-500 dark:text-zinc-400"
        >
          {block.text}
        </p>
      ) : (
        <div className="max-h-56 overflow-y-auto overflow-x-hidden pb-1.5">
          {list?.status === "error" && list.problem && (
            <p
              data-testid="context-list-error"
              role="status"
              className="mx-2 mb-1 flex items-start gap-1.5 rounded-md bg-amber-50 px-2 py-1.5 text-xs text-amber-900 dark:bg-amber-950/40 dark:text-amber-200"
            >
              <TriangleAlert aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span className="min-w-0 flex-1">{list.problem.text}</span>
              <button
                type="button"
                className="shrink-0 font-semibold underline hover:no-underline"
                onClick={() => void refresh(folder)}
              >
                Try again
              </button>
            </p>
          )}
          {uploads.map((u) => (
            <UploadRow key={u.id} upload={u} slot={slot} />
          ))}
          {files.length > 0 ? (
            <ul data-testid="context-list" aria-label="Context files" className="min-w-0">
              {files.map((f) => (
                <FileRow
                  key={f.path ?? f.name}
                  file={f}
                  mark={marked?.name === f.name ? marked : null}
                  onInsert={onInsert}
                  onDelete={() => onDelete(f.name)}
                />
              ))}
            </ul>
          ) : (
            list?.status !== "loading" &&
            uploads.length === 0 &&
            list?.status !== "error" && (
              <div
                data-testid="context-empty"
                className="mx-3 mb-2 rounded-lg border border-dashed border-blue-200 bg-white/70 px-3 py-3 text-xs leading-5 text-zinc-600 dark:border-blue-900 dark:bg-zinc-900/60 dark:text-zinc-400"
              >
                Add a file, or drop one here or on the terminal. You can also paste a file or
                screenshot into the terminal.
              </div>
            )
          )}
          {list?.status === "loading" && files.length === 0 && uploads.length === 0 && (
            <p className="flex items-center gap-2 px-3 pb-1 text-xs text-zinc-500">
              <LoaderCircle aria-hidden="true" className="h-3.5 w-3.5 animate-spin" />
              Loading…
            </p>
          )}
        </div>
      )}
    </div>
  );
}

function FileRow({
  file,
  mark,
  onInsert,
  onDelete,
}: {
  file: FileEntry;
  /** Set while this row is the file stored last: it is marked for a few seconds. */
  mark: { seq: number; at: number } | null;
  onInsert: ((text: string) => void) | null;
  onDelete: () => void;
}) {
  const lastInsert = useRef(0);
  const [copied, setCopied] = useState(false);
  const [markedSeq, setMarkedSeq] = useState<number | null>(null);
  const canInsert = onInsert !== null;

  // A newly stored file is marked for a few seconds. Nothing moves the focus
  // to its Insert (D-073): five challenge rounds each found a way for a focus
  // moved by itself to turn the owner's next key, meant for their prompt or a
  // dialog, into an Insert. Insert is pressed on purpose: a click, or Tab.
  const markSeq = mark?.seq ?? null;
  const markAt = mark?.at ?? 0;
  useEffect(() => {
    if (markSeq === null) return;
    const left = markLeft(markAt);
    if (left === 0) return;
    const show = setTimeout(() => setMarkedSeq(markSeq), 0);
    const hide = setTimeout(() => setMarkedSeq((s) => (s === markSeq ? null : s)), left);
    return () => {
      clearTimeout(show);
      clearTimeout(hide);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [markSeq]);

  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(t);
  }, [copied]);

  return (
    <li
      data-testid="context-row"
      data-name={file.name}
      data-marked={markedSeq !== null || undefined}
      className={cn(
        "group mx-2 flex min-w-0 items-center gap-1 rounded-md py-1.5 pl-2 pr-1 text-[13px]",
        markedSeq !== null
          ? "bg-blue-50 dark:bg-blue-950/40"
          : "hover:bg-zinc-100 focus-within:bg-zinc-100 dark:hover:bg-zinc-800/70 dark:focus-within:bg-zinc-800/70",
      )}
    >
      <span
        className="min-w-0 flex-1 truncate text-zinc-800 dark:text-zinc-200"
        title={isolate(file.path ?? file.name)}
      >
        <bdi data-testid="context-row-name">{file.name}</bdi>
      </span>
      <span data-testid="context-row-size" className="shrink-0 font-mono text-[11px] text-zinc-400">
        {formatBytes(file.size)}
      </span>
      {/* Shown on hover, on focus and always on touch screens; focusable throughout. */}
      <span
        className={cn(
          "flex shrink-0 items-center opacity-0 transition-opacity group-hover:opacity-100 group-focus-within:opacity-100 pointer-coarse:opacity-100",
          markedSeq !== null && "opacity-100",
        )}
      >
        <button
          type="button"
          data-testid="context-insert"
          // A mouse press never focuses Insert, so a double click or a press
          // dragged off leaves no focus on it for a later key to press: the
          // focus stays in the terminal. Tab still reaches it.
          onMouseDown={(e) => e.preventDefault()}
          onKeyDown={noRepeat}
          aria-label={`Insert the path of ${file.name} in the terminal`}
          title={
            canInsert
              ? "Insert its path in the terminal (no Enter)"
              : "No agent is running in this tab"
          }
          disabled={!canInsert}
          onClick={() => {
            // A double click inserts once.
            const now = Date.now();
            if (now - lastInsert.current < 600) return;
            lastInsert.current = now;
            onInsert?.(insertText(file.name));
          }}
          className={iconButton}
        >
          <TextCursorInput aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          data-testid="context-copy-path"
          aria-label={copied ? "Path copied" : `Copy the full path of ${file.name}`}
          title={copied ? "Path copied" : "Copy its full path"}
          onClick={() => {
            if (!file.path) return;
            writeClipboard(file.path).then(
              () => setCopied(true),
              () => {},
            );
          }}
          className={iconButton}
        >
          <Copy aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          data-testid="context-delete"
          aria-label={`Delete ${file.name}`}
          title="Delete"
          onClick={onDelete}
          className={cn(iconButton, "hover:text-rose-600 dark:hover:text-rose-400")}
        >
          <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      </span>
    </li>
  );
}

/**
 * Over the terminal while the Explorer is hidden: the uploads of this tab's
 * folder, and the file stored last with its Insert, so a file dropped on the
 * terminal needs no panel opened.
 */
export function ContextStrip({
  folder,
  slot,
  onInsert,
}: {
  folder: string | null;
  slot: ContextSlot;
  onInsert: ((text: string) => void) | null;
}) {
  const stored = folder !== null && slot.justStored?.folder === folder ? slot.justStored : null;
  const [shownSeq, setShownSeq] = useState<number | null>(null);
  const storedSeq = stored?.seq ?? null;
  const storedAt = stored?.at ?? 0;
  const canInsert = onInsert !== null;
  // Shown for what is left of the mark: hiding the Explorer later brings back
  // no old notice.
  useEffect(() => {
    if (storedSeq === null) return;
    const left = markLeft(storedAt);
    if (left === 0) return;
    const show = setTimeout(() => setShownSeq(storedSeq), 0);
    const hide = setTimeout(() => setShownSeq((s) => (s === storedSeq ? null : s)), left);
    return () => {
      clearTimeout(show);
      clearTimeout(hide);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [storedSeq]);
  // The strip shows only while the Explorer, and so +, is hidden: its Insert
  // never takes the focus either (D-073). It waits for a click.

  if (folder === null) return null;
  // What is on its way, and the latest upload if it failed: older failures
  // were shown already, in the panel or here.
  const mine = slot.uploads.filter((u) => u.folder === folder);
  const last = mine[mine.length - 1];
  const uploads = mine.filter(
    (u) => u.state === "queued" || u.state === "uploading" || (u === last && u.state === "failed"),
  );
  const showStored = stored !== null && shownSeq === stored.seq;
  if (uploads.length === 0 && !showStored) return null;
  return (
    <div
      data-testid="context-strip"
      role="status"
      className="pointer-events-auto absolute bottom-3 right-3 z-10 w-[min(20rem,calc(100%-1.5rem))] space-y-1 rounded-lg border border-zinc-200 bg-white p-2 shadow-lg dark:border-zinc-700 dark:bg-zinc-900"
    >
      {uploads.map((u) => (
        <UploadRow key={u.id} upload={u} slot={slot} compact />
      ))}
      {showStored && stored && (
        <div
          data-testid="context-strip-stored"
          className="flex min-w-0 items-center gap-1.5 text-xs"
        >
          <span className="min-w-0 flex-1 truncate text-zinc-700 dark:text-zinc-200">
            Added <bdi className="font-medium">{stored.name}</bdi> to the context
          </span>
          <button
            type="button"
            data-testid="context-strip-insert"
            onMouseDown={(e) => e.preventDefault()}
            onKeyDown={noRepeat}
            disabled={!canInsert}
            title={
              canInsert
                ? "Insert its path in the terminal (no Enter)"
                : "No agent is running in this tab"
            }
            onClick={() => {
              onInsert?.(insertText(stored.name));
              setShownSeq(null);
            }}
            className="shrink-0 rounded bg-blue-600 px-2 py-0.5 font-semibold text-white hover:bg-blue-500 disabled:opacity-40"
          >
            Insert
          </button>
          <button
            type="button"
            aria-label="Dismiss"
            // It goes away when pressed; focused, it would leave the focus on
            // the page rather than where it was.
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => setShownSeq(null)}
            className="shrink-0 rounded p-0.5 opacity-70 hover:opacity-100"
          >
            <X aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </div>
      )}
    </div>
  );
}

/** A file on its way, or one that did not arrive. */
export function UploadRow({
  upload: u,
  slot,
  compact = false,
}: {
  upload: Upload;
  slot: ContextSlot;
  compact?: boolean;
}) {
  const percent = u.size > 0 ? Math.floor((Math.min(u.loaded, u.size) / u.size) * 100) : 100;
  const active = u.state === "uploading" || u.state === "queued";
  return (
    <div
      data-testid="context-upload"
      data-state={u.state}
      data-name={u.file.name}
      data-code={u.code}
      className={cn(
        "min-w-0 text-xs",
        compact ? "" : "mx-2 mb-1 rounded-md px-2 py-1.5",
        !compact &&
          (u.state === "failed"
            ? "bg-amber-50 text-amber-900 dark:bg-amber-950/40 dark:text-amber-200"
            : "bg-zinc-50 dark:bg-zinc-800/50"),
      )}
    >
      <div className="flex min-w-0 items-center gap-1.5">
        {u.state === "failed" ? (
          <TriangleAlert aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
        ) : (
          active && (
            <LoaderCircle
              aria-hidden="true"
              className="h-3.5 w-3.5 shrink-0 animate-spin text-blue-500"
            />
          )
        )}
        <span className="min-w-0 flex-1 truncate font-medium">
          <bdi>{u.file.name}</bdi>
        </span>
        {u.state === "uploading" && (
          <span
            data-testid="context-upload-percent"
            className="shrink-0 font-mono text-[11px] text-zinc-500"
          >
            {progressText(u.loaded, u.size)}
          </span>
        )}
        {u.state === "queued" && (
          <span className="shrink-0 text-[11px] text-zinc-500">waiting</span>
        )}
        {active && (
          <button
            type="button"
            data-testid="context-upload-cancel"
            // Like Dismiss: it goes away when pressed, so a press keeps the focus.
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => slot.cancel(u.id)}
            className="shrink-0 font-semibold text-zinc-600 underline hover:no-underline dark:text-zinc-300"
          >
            Cancel
          </button>
        )}
        {(u.state === "failed" || u.state === "cancelled") && (
          <button
            type="button"
            data-testid="context-upload-dismiss"
            aria-label="Dismiss"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => slot.dismiss(u.id)}
            className="shrink-0 rounded p-0.5 opacity-70 hover:opacity-100"
          >
            <X aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        )}
      </div>
      {u.state === "uploading" && (
        <div
          role="progressbar"
          data-testid="context-upload-progress"
          aria-label={`Sending ${u.file.name}`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={percent}
          className="mt-1 h-1 overflow-hidden rounded-full bg-zinc-200 dark:bg-zinc-700"
        >
          <div className="h-full bg-blue-500 transition-[width]" style={{ width: `${percent}%` }} />
        </div>
      )}
      {u.state === "cancelled" && <p className="mt-0.5 text-zinc-500">Cancelled.</p>}
      {u.state === "failed" && (
        <>
          <p data-testid="context-upload-text" className="mt-0.5">
            {u.text}
          </p>
          {u.detail && (
            <p className="mt-0.5 break-words font-mono text-[11px] opacity-80">
              <bdi data-testid="context-upload-detail">{u.detail}</bdi>
            </p>
          )}
          {u.retry && (
            <button
              type="button"
              data-testid="context-upload-retry"
              onClick={() => slot.retry(u.id)}
              className="mt-1 inline-flex items-center gap-1 font-semibold underline hover:no-underline"
            >
              <RotateCcw aria-hidden="true" className="h-3 w-3" />
              Try again
            </button>
          )}
        </>
      )}
    </div>
  );
}
