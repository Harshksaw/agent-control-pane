"use client";

import { useEffect, useRef, useState } from "react";
import type { FileContent, FileEntry } from "@ro/api-client";
import { Button, Check, Copy, LoaderCircle, TriangleAlert, X, cn } from "@ro/ui";

import { api } from "@/lib/api";
import { writeClipboard } from "@/lib/clipboard";
import {
  BINARY_FILE_TEXT,
  type FilesProblem,
  SENSITIVE_TEXT,
  TRUNCATED_FILE_TEXT,
  filesProblem,
  formatBytes,
  withBusyRetry,
} from "@/lib/file-browser";
import { languageFor, lineNumbers } from "@/lib/file-language";
import { isTerminalTarget } from "@/lib/workspace-layout";

type Load =
  | { status: "loading" }
  | { status: "confirm" }
  | { status: "loaded"; content: FileContent }
  | { status: "error"; problem: FilesProblem };

interface FilePreviewProps {
  workerId: string;
  /** A file entry with a path. */
  entry: FileEntry & { path: string };
  onClose: () => void;
  /** The file is gone: its folder should be listed again. */
  onGone: (path: string) => void;
}

const smallButton =
  "inline-flex h-7 shrink-0 items-center gap-1 rounded-md border border-zinc-200 px-2 text-[11px] font-medium text-zinc-600 transition-colors hover:border-blue-400 hover:text-blue-600 disabled:pointer-events-none disabled:opacity-40 dark:border-zinc-700 dark:text-zinc-300 dark:hover:border-blue-500 dark:hover:text-blue-300";

/**
 * A read-only preview over the terminal (spec §4.6). The terminal under it
 * stays mounted and connected. Esc or the close button closes it.
 */
export function FilePreview({ workerId, entry, onClose, onGone }: FilePreviewProps) {
  const path = entry.path;
  // Everything here belongs to one path. The caller keys this component by
  // path too, but it does not rely on that: a confirmation for one sensitive
  // file never carries over to another (§4.4), and neither does its state.
  const [confirmedPath, setConfirmedPath] = useState<string | null>(null);
  const allowSensitive = confirmedPath === path;
  const [state, setState] = useState<{ path: string; load: Load }>({
    path,
    load: { status: "loading" },
  });
  const load: Load = state.path === path ? state.load : { status: "loading" };
  const setLoad = (next: Load) => setState({ path, load: next });
  const [attempt, setAttempt] = useState<{ path: string; n: number }>({ path, n: 0 });
  const tries = attempt.path === path ? attempt.n : 0;
  const panel = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let live = true;
    const answer = (next: Load) => live && setState({ path, load: next });
    withBusyRetry(() => api.readFile(workerId, path, { allowSensitive }))
      .then((content) => answer({ status: "loaded", content }))
      .catch((err: unknown) => {
        if (!live) return;
        const problem = filesProblem(err);
        if (problem.code === "confirm_sensitive") {
          answer({ status: "confirm" });
          return;
        }
        if (problem.code === "not_found") onGone(path);
        answer({ status: "error", problem });
      });
    return () => {
      live = false;
    };
  }, [workerId, path, allowSensitive, tries, onGone]);

  // The preview takes the keyboard, so Esc closes it rather than reaching the agent.
  useEffect(() => {
    panel.current?.focus();
  }, []);
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      // Esc typed into the terminal is the agent's; one in a dialog or menu is theirs.
      if (isTerminalTarget(e.target)) return;
      if ((e.target as Element | null)?.closest?.("[role=dialog],[role=menu]")) return;
      e.preventDefault();
      onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  const content = load.status === "loaded" ? load.content : null;
  const modified = entry.modified_at ? new Date(entry.modified_at) : null;

  return (
    <div
      ref={panel}
      role="region"
      aria-label={`Preview of ${entry.name}`}
      tabIndex={-1}
      data-testid="file-preview"
      className="absolute inset-0 z-20 flex min-h-0 min-w-0 flex-col overflow-hidden rounded-xl border border-zinc-200 bg-white shadow-xl outline-none dark:border-zinc-700 dark:bg-zinc-950"
    >
      <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-zinc-200 px-3 py-2 dark:border-zinc-800">
        <div className="min-w-0 flex-1">
          <p
            className="truncate text-sm font-semibold text-zinc-900 dark:text-zinc-100"
            title={entry.name}
          >
            <bdi data-testid="preview-name">{entry.name}</bdi>
          </p>
          <p className="flex min-w-0 flex-wrap items-baseline gap-x-2 font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
            <span className="min-w-0 truncate" title={content?.path ?? path}>
              <bdi data-testid="preview-path">{content?.path ?? path}</bdi>
            </span>
            <span data-testid="preview-size" className="shrink-0">
              {formatBytes(content?.size ?? entry.size)}
            </span>
            {modified && !Number.isNaN(modified.getTime()) && (
              <time
                data-testid="preview-modified"
                dateTime={entry.modified_at ?? undefined}
                className="shrink-0"
              >
                modified {modified.toLocaleString()}
              </time>
            )}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <CopyButton testId="preview-copy-path" label="Copy path" text={content?.path ?? path} />
          <CopyButton
            testId="preview-copy-contents"
            label="Copy contents"
            text={content && !content.binary ? (content.text ?? "") : null}
          />
          <button
            type="button"
            data-testid="preview-close"
            aria-label="Close preview"
            title="Close (Esc)"
            onClick={onClose}
            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-zinc-500 transition-colors hover:bg-zinc-100 hover:text-zinc-800 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>
      </div>

      {load.status === "loading" && (
        <p
          data-testid="preview-loading"
          className="flex items-center gap-2 p-4 text-xs text-zinc-500"
        >
          <LoaderCircle aria-hidden="true" className="h-3.5 w-3.5 animate-spin" />
          Loading…
        </p>
      )}

      {load.status === "confirm" && (
        <div
          data-testid="preview-sensitive"
          role="alert"
          className="m-4 max-w-md space-y-3 text-sm"
        >
          <p className="flex items-start gap-2 font-medium text-zinc-800 dark:text-zinc-100">
            <TriangleAlert aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
            {SENSITIVE_TEXT}
          </p>
          <div className="flex gap-2">
            <Button
              type="button"
              size="sm"
              data-testid="preview-sensitive-show"
              onClick={() => {
                setLoad({ status: "loading" });
                setConfirmedPath(path);
              }}
            >
              Show it
            </Button>
            <Button type="button" size="sm" variant="outline" onClick={onClose}>
              Cancel
            </Button>
          </div>
        </div>
      )}

      {load.status === "error" && (
        <div
          data-testid="preview-error"
          data-code={load.problem.code}
          role="alert"
          className="m-4 max-w-lg rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-200"
        >
          <p data-testid="preview-error-text">{load.problem.text}</p>
          {load.problem.detail && (
            <p className="mt-1 break-words font-mono text-[11px] opacity-80">
              <bdi data-testid="preview-error-detail">{load.problem.detail}</bdi>
            </p>
          )}
          {load.problem.code !== "not_supported" && load.problem.code !== "not_found" && (
            <button
              type="button"
              data-testid="preview-retry"
              className="mt-1.5 font-semibold underline hover:no-underline"
              onClick={() => {
                setLoad({ status: "loading" });
                setAttempt({ path, n: tries + 1 });
              }}
            >
              Try again
            </button>
          )}
        </div>
      )}

      {content && <Body content={content} name={entry.name} />}
    </div>
  );
}

function CopyButton({
  testId,
  label,
  text,
}: {
  testId: string;
  label: string;
  text: string | null;
}) {
  const [done, setDone] = useState(false);
  useEffect(() => {
    if (!done) return;
    const t = setTimeout(() => setDone(false), 1500);
    return () => clearTimeout(t);
  }, [done]);
  return (
    <button
      type="button"
      data-testid={testId}
      disabled={text === null}
      onClick={() => {
        if (text === null) return;
        writeClipboard(text).then(
          () => setDone(true),
          () => {},
        );
      }}
      className={smallButton}
    >
      {done ? (
        <Check aria-hidden="true" className="h-3 w-3" />
      ) : (
        <Copy aria-hidden="true" className="h-3 w-3" />
      )}
      <span className="hidden sm:inline">{done ? "Copied" : label}</span>
      <span className="sr-only sm:hidden">{label}</span>
    </button>
  );
}

function Body({ content, name }: { content: FileContent; name: string }) {
  const text = content.binary ? null : (content.text ?? "");
  const [html, setHtml] = useState<{ text: string; html: string } | null>(null);
  const language = languageFor(name);

  // The highlighter loads only now, when a preview has text to colour.
  useEffect(() => {
    if (text === null || language === null || text === "") return;
    let live = true;
    import("./highlight")
      .then(({ highlight }) => highlight(text, language))
      .then((out) => {
        if (live && out !== null) setHtml({ text, html: out });
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [text, language]);

  if (text === null) {
    return (
      <p data-testid="preview-binary" className="m-4 text-sm text-zinc-500 dark:text-zinc-400">
        {BINARY_FILE_TEXT}
      </p>
    );
  }
  const colored = html && html.text === text ? html.html : null;
  return (
    <>
      {content.truncated && (
        <p
          data-testid="preview-truncated"
          className="shrink-0 border-b border-amber-200 bg-amber-50 px-3 py-1 text-[11px] font-medium text-amber-900 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-200"
        >
          {TRUNCATED_FILE_TEXT}
        </p>
      )}
      <div data-testid="preview-body" className="min-h-0 flex-1 overflow-auto">
        <div className="flex min-w-max font-mono text-[12px] leading-[18px]">
          <pre
            aria-hidden="true"
            data-testid="preview-gutter"
            className="sticky left-0 shrink-0 select-none border-r border-zinc-100 bg-zinc-50 px-2 py-2 text-right text-zinc-400 dark:border-zinc-800 dark:bg-zinc-900 dark:text-zinc-600"
          >
            {lineNumbers(text)}
          </pre>
          <pre className={cn("px-3 py-2 text-zinc-800 dark:text-zinc-200", colored && "hljs")}>
            {colored ? (
              // highlight.js escapes every character of the text; it adds only its own spans.
              <code
                data-testid="preview-code"
                data-highlighted="true"
                dangerouslySetInnerHTML={{ __html: colored }}
              />
            ) : (
              <code data-testid="preview-code">{text}</code>
            )}
          </pre>
        </div>
      </div>
    </>
  );
}
