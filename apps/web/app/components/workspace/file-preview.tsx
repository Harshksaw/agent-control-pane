"use client";

import { Suspense, lazy, useEffect, useRef, useState } from "react";
import type { FileContent, FileEntry } from "@ro/api-client";
import { Button, Check, Code, Copy, Eye, LoaderCircle, TriangleAlert, X, cn } from "@ro/ui";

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
import { isMarkdown } from "@/lib/file-links";
import { isTerminalTarget } from "@/lib/workspace-layout";
import { formatFullTime, formatWhenPhrase, parseTime } from "@/lib/time";

type Load =
  | { status: "loading" }
  | { status: "confirm" }
  | { status: "loaded"; content: FileContent }
  | { status: "error"; problem: FilesProblem };

// Rendered Markdown loads only when a .md file is shown.
const MarkdownView = lazy(() => import("./markdown-view"));

/** What the preview needs of a file: a listing entry, or just a path from a link. */
export type PreviewTarget = Pick<FileEntry, "name" | "size" | "modified_at"> & { path: string };

interface FilePreviewProps {
  workerId: string;
  entry: PreviewTarget;
  /** "overlay" covers the terminal (narrow screens); "pane" fills the split pane. */
  variant?: "overlay" | "pane";
  /** The folder the Explorer shows: where a link starting with / begins. */
  root?: string;
  /** A heading to scroll to once a Markdown file is shown. */
  anchor?: string | null;
  /** A link in a Markdown file led to another file. */
  onOpenFile?: (path: string, anchor: string | null) => void;
  onClose: () => void;
  /** The file is gone: its folder should be listed again. */
  onGone: (path: string) => void;
}

const smallButton =
  "inline-flex h-7 shrink-0 items-center gap-1 rounded-md border border-zinc-200 px-2 text-[11px] font-medium text-zinc-600 transition-colors hover:border-blue-400 hover:text-blue-600 disabled:pointer-events-none disabled:opacity-40 dark:border-zinc-700 dark:text-zinc-300 dark:hover:border-blue-500 dark:hover:text-blue-300";

/**
 * A read-only preview of one file (spec §4.6). As an overlay it covers the
 * terminal, which stays mounted and connected; Esc or the close button closes
 * it. As a pane it sits beside the terminal and stays until its tab is closed.
 * Markdown files show rendered, with a switch to the source.
 */
export function FilePreview({
  workerId,
  entry,
  variant = "overlay",
  root = "/",
  anchor = null,
  onOpenFile,
  onClose,
  onGone,
}: FilePreviewProps) {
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
  const overlay = variant === "overlay";
  useEffect(() => {
    if (overlay) panel.current?.focus();
  }, [overlay]);
  useEffect(() => {
    if (!overlay) return;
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
  }, [onClose, overlay]);

  const [view, setView] = useState<"rendered" | "source">("rendered");
  const markdown = isMarkdown(entry.name);

  const content = load.status === "loaded" ? load.content : null;
  const modifiedMs = parseTime(entry.modified_at);

  return (
    <div
      ref={panel}
      role="region"
      aria-label={`Preview of ${entry.name}`}
      tabIndex={-1}
      data-testid="file-preview"
      data-variant={variant}
      className={cn(
        "flex min-h-0 min-w-0 flex-col overflow-hidden rounded-xl border border-zinc-200 bg-white outline-none dark:border-zinc-700 dark:bg-zinc-950",
        overlay ? "absolute inset-0 z-20 shadow-xl" : "h-full flex-1",
      )}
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
            {Number.isFinite(modifiedMs) && (
              <time
                data-testid="preview-modified"
                dateTime={entry.modified_at ?? undefined}
                title={formatFullTime(modifiedMs)}
                className="shrink-0"
              >
                modified {formatWhenPhrase(modifiedMs)}
              </time>
            )}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {markdown && content && !content.binary && (
            <div
              role="group"
              aria-label="Markdown view"
              className="inline-flex overflow-hidden rounded-md border border-zinc-200 dark:border-zinc-700"
            >
              <ViewButton
                testId="preview-view-rendered"
                label="Rendered"
                icon={<Eye aria-hidden="true" className="h-3 w-3" />}
                active={view === "rendered"}
                onClick={() => setView("rendered")}
              />
              <ViewButton
                testId="preview-view-source"
                label="Source"
                icon={<Code aria-hidden="true" className="h-3 w-3" />}
                active={view === "source"}
                onClick={() => setView("source")}
              />
            </div>
          )}
          <CopyButton testId="preview-copy-path" label="Copy path" text={content?.path ?? path} />
          <CopyButton
            testId="preview-copy-contents"
            label="Copy contents"
            text={content && !content.binary ? (content.text ?? "") : null}
          />
          <button
            type="button"
            data-testid="preview-close"
            aria-label={overlay ? "Close preview" : "Close file"}
            title={overlay ? "Close (Esc)" : "Close"}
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

      {content && (
        <Body
          content={content}
          name={entry.name}
          path={path}
          root={root}
          anchor={anchor}
          rendered={markdown && view === "rendered"}
          onOpenFile={onOpenFile}
        />
      )}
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

function ViewButton({
  testId,
  label,
  icon,
  active,
  onClick,
}: {
  testId: string;
  label: string;
  icon: React.ReactNode;
  active: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      data-testid={testId}
      aria-pressed={active}
      onClick={onClick}
      className={cn(
        "inline-flex h-7 items-center gap-1 px-2 text-[11px] font-medium transition-colors",
        active
          ? "bg-blue-50 text-blue-700 dark:bg-blue-950/50 dark:text-blue-300"
          : "text-zinc-600 hover:bg-zinc-50 dark:text-zinc-300 dark:hover:bg-zinc-900",
      )}
    >
      {icon}
      <span className="hidden sm:inline">{label}</span>
      <span className="sr-only sm:hidden">{label}</span>
    </button>
  );
}

/** Scrolls to the heading with this id inside the container, if there is one. */
function scrollToHeading(container: HTMLElement | null, id: string) {
  if (!container) return;
  const target = Array.from(container.querySelectorAll<HTMLElement>("[id]")).find(
    (el) => el.id === id,
  );
  target?.scrollIntoView({ block: "start" });
}

function Body({
  content,
  name,
  path,
  root,
  anchor,
  rendered,
  onOpenFile,
}: {
  content: FileContent;
  name: string;
  path: string;
  root: string;
  anchor: string | null;
  rendered: boolean;
  onOpenFile: ((path: string, anchor: string | null) => void) | undefined;
}) {
  const scroller = useRef<HTMLDivElement>(null);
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
  if (rendered) {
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
        <div
          ref={scroller}
          data-testid="preview-body"
          className="min-h-0 flex-1 overflow-auto px-4 py-3"
        >
          <Suspense
            fallback={
              <p className="flex items-center gap-2 text-xs text-zinc-500">
                <LoaderCircle aria-hidden="true" className="h-3.5 w-3.5 animate-spin" />
                Rendering…
              </p>
            }
          >
            <MarkdownView
              text={text}
              path={path}
              root={root}
              onOpenFile={(to, at) => onOpenFile?.(to, at)}
              onAnchor={(id) => scrollToHeading(scroller.current, id)}
            />
            <AnchorScroll container={scroller} anchor={anchor} path={path} />
          </Suspense>
        </div>
      </>
    );
  }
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

/** After the rendered file mounts, brings the linked heading into view. */
function AnchorScroll({
  container,
  anchor,
  path,
}: {
  container: React.RefObject<HTMLDivElement | null>;
  anchor: string | null;
  path: string;
}) {
  useEffect(() => {
    if (anchor) scrollToHeading(container.current, anchor);
  }, [container, anchor, path]);
  return null;
}
