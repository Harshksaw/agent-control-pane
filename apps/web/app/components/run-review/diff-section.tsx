"use client";

import "react-diff-view/style/index.css";

import { useMemo, useState } from "react";
import { ApiError, type Run, type RunDiff } from "@ro/api-client";
import { Button, TriangleAlert } from "@ro/ui";
import { Diff, Hunk, parseDiff, type FileData, type RenderGutter } from "react-diff-view";

import { api } from "@/lib/api";
import { formatBytes } from "@/lib/file-browser";
import {
  diffErrorText,
  diffFileHead,
  diffSummaryText,
  foldHead,
  isUtf8,
  omittedWord,
  withGitHeaders,
  type OmittedFile,
} from "@/lib/run-review";

type Load =
  | { kind: "idle" }
  | { kind: "loading" }
  | {
      kind: "failed";
      code: string | undefined;
      text: string;
      omitted: OmittedFile[];
      retry: boolean;
    }
  | { kind: "loaded"; diff: RunDiff; files: FileData[] | null; utf8: boolean };

/** A diff line's sign in the gutter, so added and removed lines never differ by colour alone. */
const renderGutter: RenderGutter = ({ change, side, renderDefault, wrapInAnchor }) => {
  if (side === "old") return wrapInAnchor(renderDefault());
  const sign = change.type === "insert" ? "+" : change.type === "delete" ? "−" : " ";
  const said = change.type === "insert" ? "added" : change.type === "delete" ? "removed" : "";
  return (
    <>
      {renderDefault()}
      <span className="run-diff-sign" data-sign={change.type}>
        <span aria-hidden>{sign}</span>
        {said && <span className="sr-only">{said}</span>}
      </span>
    </>
  );
};

function Counts({ added, deleted }: { added: number; deleted: number }) {
  return (
    <span className="inline-flex gap-2 font-mono text-xs tabular-nums">
      <span className="text-emerald-700 dark:text-emerald-400">
        +{added}
        <span className="sr-only"> lines added</span>
      </span>
      <span className="text-red-700 dark:text-red-400">
        −{deleted}
        <span className="sr-only"> lines removed</span>
      </span>
    </span>
  );
}

function OmittedList({
  files,
  incomplete,
  testId,
}: {
  files: OmittedFile[];
  incomplete?: boolean | undefined;
  testId: string;
}) {
  if (files.length === 0) return null;
  return (
    <div data-testid={testId} className="mt-3 text-sm">
      <p className="text-zinc-600 dark:text-zinc-400">
        Left out of the diff (over 64 MiB), shown as binary:
      </p>
      <ul className="mt-1 space-y-0.5">
        {files.map((f) => (
          <li key={f.path} className="flex flex-wrap gap-x-2 font-mono text-xs">
            <span className="break-all">{f.path}</span>
            <span className="text-zinc-500 dark:text-zinc-400">
              {omittedWord(f)}, {formatBytes(f.bytes)}
            </span>
          </li>
        ))}
      </ul>
      {incomplete && (
        <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
          There may be more than these.
        </p>
      )}
    </div>
  );
}

function DiffFile({ file, omitted }: { file: FileData; omitted: Map<string, OmittedFile> }) {
  const head = diffFileHead(file);
  const left = omitted.get(head.path) ?? omitted.get(file.oldPath);
  return (
    <section
      data-testid="diff-file"
      data-path={head.path}
      className="overflow-hidden rounded-lg border border-zinc-200 dark:border-zinc-800"
    >
      <header className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b border-zinc-200 bg-zinc-50 px-3 py-2 dark:border-zinc-800 dark:bg-zinc-900">
        <h3 className="min-w-0 break-all font-mono text-xs font-medium text-zinc-900 dark:text-zinc-100">
          {head.label}
        </h3>
        <span className="flex items-center gap-2 text-xs text-zinc-500 dark:text-zinc-400">
          {head.word}
          {!head.binary && <Counts added={head.added} deleted={head.deleted} />}
        </span>
      </header>
      {head.binary ? (
        <p
          data-testid="diff-file-binary"
          className="px-3 py-2 text-xs text-zinc-600 dark:text-zinc-400"
        >
          Binary, or over 1 MiB: not shown.
          {left ? ` Left out by the worker: ${formatBytes(left.bytes)}.` : " Size not reported."}
        </p>
      ) : file.hunks.length === 0 ? (
        <p className="px-3 py-2 text-xs text-zinc-600 dark:text-zinc-400">
          {head.mode ? `No line changes: ${head.mode}.` : "No line changes."}
        </p>
      ) : (
        <div className="overflow-x-auto text-xs">
          <Diff
            viewType="unified"
            diffType={file.type}
            hunks={file.hunks}
            renderGutter={renderGutter}
            className="run-diff"
          >
            {(hunks) => hunks.map((h) => <Hunk key={h.content} hunk={h} />)}
          </Diff>
        </div>
      )}
    </section>
  );
}

/** When the diff did not parse: the text itself, each line marked. */
function PlainDiff({ text }: { text: string }) {
  return (
    <pre
      data-testid="diff-plain"
      className="overflow-x-auto rounded-lg border border-zinc-200 p-3 text-xs dark:border-zinc-800"
    >
      {text.split("\n").map((line, i) => (
        <div
          key={i}
          className={
            line.startsWith("+") && !line.startsWith("+++")
              ? "bg-emerald-50 dark:bg-emerald-950/40"
              : line.startsWith("-") && !line.startsWith("---")
                ? "bg-red-50 dark:bg-red-950/40"
                : undefined
          }
        >
          {line || " "}
        </div>
      ))}
    </pre>
  );
}

function Loaded({
  load,
  omitted,
}: {
  load: Extract<Load, { kind: "loaded" }>;
  omitted: Map<string, OmittedFile>;
}) {
  const [showAll, setShowAll] = useState(false);
  const { diff, files } = load;
  const folded = foldHead(files ?? [], showAll);
  return (
    <div data-testid="diff-view" className="mt-4 space-y-3">
      {diff.check === "changed" && (
        <p
          data-testid="diff-changed"
          className="flex items-start gap-2 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-900 dark:border-amber-900/50 dark:bg-amber-950/40 dark:text-amber-200"
        >
          <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0" />
          <span>
            <strong>Changed since the run.</strong> The branch on the worker is no longer what the
            run left; this is the diff as it is now, not the run&apos;s.
          </span>
        </p>
      )}
      {diff.check === "unrecorded" && (
        <p data-testid="diff-unrecorded" className="text-sm text-zinc-600 dark:text-zinc-400">
          The run recorded no fingerprint of its diff, so this cannot be checked against it.
        </p>
      )}
      {diff.truncated && (
        <p data-testid="diff-truncated" className="text-sm text-zinc-600 dark:text-zinc-400">
          Only the start is shown: the whole diff is {formatBytes(diff.size)}, over the 20 MiB cap.
        </p>
      )}
      {!load.utf8 && (
        <p data-testid="diff-not-utf8" className="text-sm text-zinc-600 dark:text-zinc-400">
          Some of it is not UTF-8 text; those bytes show as �.
        </p>
      )}
      {files === null ? (
        <PlainDiff text={diff.text} />
      ) : files.length === 0 ? (
        <p className="text-sm text-zinc-600 dark:text-zinc-400">The diff is empty.</p>
      ) : (
        <>
          {folded.shown.map((f, i) => (
            <DiffFile key={`${f.oldPath}\u0000${f.newPath}\u0000${i}`} file={f} omitted={omitted} />
          ))}
          {folded.hidden > 0 && (
            <Button
              variant="secondary"
              size="sm"
              data-testid="diff-show-all"
              onClick={() => setShowAll(true)}
            >
              Show {folded.hidden} more {folded.hidden === 1 ? "file" : "files"}
            </Button>
          )}
        </>
      )}
    </div>
  );
}

/** §4.3: what it changed. The diff is fetched only when asked for: it lives on the worker. */
export function DiffSection({ run }: { run: Run }) {
  const summary = run.execution?.diff ?? null;
  const ended = run.state === "ended";
  const [load, setLoad] = useState<Load>({ kind: "idle" });
  const omitted = useMemo(
    () => new Map((summary?.omitted ?? []).map((f) => [f.path, f])),
    [summary],
  );

  const fetchDiff = async () => {
    setLoad({ kind: "loading" });
    const get = (allowChanged: boolean) => api.getRunDiff(run.id, { allowChanged });
    try {
      let diff: RunDiff;
      try {
        diff = await get(false);
      } catch (err) {
        // The branch moved since the run ended: fetch it as it is now, marked changed.
        if (err instanceof ApiError && err.problem?.code === "diff_changed") diff = await get(true);
        else throw err;
      }
      let files: FileData[] | null;
      try {
        files = withGitHeaders(parseDiff(diff.text), diff.text);
      } catch {
        files = null;
      }
      setLoad({ kind: "loaded", diff, files, utf8: isUtf8(diff.bytes) });
    } catch (err) {
      const code = err instanceof ApiError ? err.problem?.code : undefined;
      const detail = err instanceof ApiError ? err.problem?.detail : undefined;
      const extra = (err instanceof ApiError ? err.problem : undefined) as
        { omitted?: OmittedFile[] } | undefined;
      setLoad({
        kind: "failed",
        code,
        text: diffErrorText(
          code,
          detail,
          err instanceof ApiError ? err.retryAfterSeconds : undefined,
        ),
        omitted: extra?.omitted ?? [],
        retry: code !== "worker_offline" && code !== "no_diff" && code !== "not_found",
      });
    }
  };

  return (
    <section aria-labelledby="run-changed-h" data-testid="run-changed">
      <h2 id="run-changed-h" className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
        What it changed
      </h2>
      {!ended ? (
        <p className="mt-2 text-sm text-zinc-600 dark:text-zinc-400" data-testid="diff-summary">
          Shown when the run ends.
        </p>
      ) : (
        <>
          <div className="mt-2 flex flex-wrap items-center justify-between gap-3">
            <p data-testid="diff-summary" className="text-sm text-zinc-800 dark:text-zinc-200">
              {summary && summary.sha256 && summary.files_changed > 0 ? (
                <>
                  {summary.files_changed === 1
                    ? "1 file changed"
                    : `${summary.files_changed} files changed`}
                  , <Counts added={summary.lines_added} deleted={summary.lines_deleted} />
                </>
              ) : (
                diffSummaryText(summary)
              )}
            </p>
            {summary && load.kind !== "loaded" && (
              <Button
                variant="secondary"
                size="sm"
                data-testid="diff-show"
                disabled={load.kind === "loading"}
                onClick={fetchDiff}
              >
                {load.kind === "loading"
                  ? "Fetching from the worker…"
                  : load.kind === "failed" && load.retry
                    ? "Try again"
                    : "Show diff"}
              </Button>
            )}
          </div>
          <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
            Only what the agent committed. The diff stays on the worker and is never stored here.
          </p>
          {summary && (
            <OmittedList
              files={summary.omitted ?? []}
              incomplete={summary.omitted_incomplete}
              testId="diff-omitted"
            />
          )}
          {load.kind === "failed" && (
            <div
              role="alert"
              data-testid="diff-error"
              data-code={load.code ?? ""}
              className="mt-3 rounded-lg border border-zinc-200 bg-zinc-50 px-3 py-2 text-sm text-zinc-700 dark:border-zinc-800 dark:bg-zinc-900 dark:text-zinc-300"
            >
              {load.text}
              <OmittedList files={load.omitted} testId="diff-error-omitted" />
            </div>
          )}
          {load.kind === "loaded" && <Loaded load={load} omitted={omitted} />}
        </>
      )}
    </section>
  );
}
