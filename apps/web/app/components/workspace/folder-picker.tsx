"use client";

import { useState } from "react";
import type { Projects } from "@ro/api-client";
import { Folder, FolderGit2, Input, Search, TextCursorInput, cn } from "@ro/ui";

import { type FolderChoice, filterFolders, typedPathProblem } from "@/lib/agent-folders";

/** A folder from the worker's list, or one typed in. */
export type FolderValue = { kind: "listed"; path: string } | { kind: "typed"; path: string };

interface FolderPickerProps {
  projects: Projects | null | undefined;
  choices: FolderChoice[];
  value: FolderValue | null;
  onChange: (value: FolderValue) => void;
  /** Show the typed path's problem even before it is edited (after a submit). */
  showProblem: boolean;
}

const row =
  "flex items-start gap-2.5 rounded-lg border px-2.5 py-2 text-left transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-blue-500/60";

/**
 * The folder list from the worker's `projects` (spec §4.2, §4.9): searchable,
 * git repositories first, folders with an agent in them shown but disabled
 * and named, and "Type a path…" for anything else under the projects root.
 */
export function FolderPicker({
  projects,
  choices,
  value,
  onChange,
  showProblem,
}: FolderPickerProps) {
  const [query, setQuery] = useState("");
  const [touched, setTouched] = useState(false);
  const shown = filterFolders(choices, query);
  const typed = value?.kind === "typed";
  const problem = typed ? typedPathProblem(value.path) : null;

  const typeAPath = () => {
    // A path typed into the search box is a good start.
    const q = query.trim();
    onChange({ kind: "typed", path: q.startsWith("/") || q.startsWith("~") ? q : "" });
  };

  return (
    <fieldset className="min-w-0 space-y-2">
      <legend className="text-xs font-medium text-zinc-600 dark:text-zinc-300">Folder</legend>
      {projects && choices.length > 0 && (
        <div className="relative">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-zinc-400"
          />
          <Input
            type="search"
            data-testid="folder-search"
            aria-label="Search folders"
            placeholder="Search folders…"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              // Enter here searches; it never starts the agent, as the folder
              // chosen may be filtered out of view. One free match is chosen.
              if (e.key !== "Enter" || e.nativeEvent.isComposing) return;
              e.preventDefault();
              const [only, ...more] = shown.filter((c) => c.busy === null && !c.current);
              if (only && more.length === 0) onChange({ kind: "listed", path: only.path });
            }}
            className="h-8 pl-8 text-xs"
          />
        </div>
      )}
      <div
        className="max-h-[min(38vh,15rem)] space-y-1 overflow-y-auto pr-0.5"
        data-testid="folder-list"
      >
        {projects === null || projects === undefined ? (
          <p className="px-1 py-2 text-xs text-zinc-500 dark:text-zinc-400">
            This machine has not listed its folders yet. Type a path instead.
          </p>
        ) : (
          <>
            {projects.root && (
              <p
                className="truncate px-1 font-mono text-[11px] text-zinc-400"
                title={projects.root}
              >
                In {projects.root}
              </p>
            )}
            {shown.map((c) => {
              const disabled = c.busy !== null || c.current;
              const checked = value?.kind === "listed" && value.path === c.path;
              const Glyph = c.git ? FolderGit2 : Folder;
              return (
                <label
                  key={c.path}
                  data-testid="folder-option"
                  data-path={c.path}
                  data-disabled={disabled || undefined}
                  title={c.path}
                  className={cn(
                    row,
                    disabled
                      ? "cursor-not-allowed border-transparent bg-zinc-50 text-zinc-400 dark:bg-zinc-900/40 dark:text-zinc-500"
                      : checked
                        ? "cursor-pointer border-blue-500 bg-blue-50/70 dark:border-blue-500/70 dark:bg-blue-950/30"
                        : "cursor-pointer border-zinc-200 hover:border-blue-400 dark:border-zinc-800 dark:hover:border-blue-500/70",
                  )}
                >
                  <input
                    type="radio"
                    name="agent-folder"
                    className="sr-only"
                    value={c.path}
                    checked={checked}
                    disabled={disabled}
                    onChange={() => onChange({ kind: "listed", path: c.path })}
                  />
                  <Glyph
                    aria-hidden="true"
                    className={cn(
                      "mt-0.5 h-4 w-4 shrink-0",
                      disabled
                        ? "text-zinc-300 dark:text-zinc-600"
                        : c.git
                          ? "text-blue-600 dark:text-blue-400"
                          : "text-zinc-400",
                    )}
                  />
                  <span className="min-w-0 flex-1">
                    <span className="flex min-w-0 items-baseline gap-2">
                      <span
                        className={cn(
                          "truncate text-sm font-medium",
                          !disabled && "text-zinc-900 dark:text-zinc-100",
                        )}
                      >
                        {c.name}
                      </span>
                      {c.git && (
                        <span className="shrink-0 text-[10px] font-medium uppercase tracking-wide text-zinc-400">
                          git
                        </span>
                      )}
                    </span>
                    <span className="block truncate font-mono text-[11px] text-zinc-400">
                      {c.shown}
                    </span>
                    {(c.busy || c.current) && (
                      <span
                        data-testid="folder-busy"
                        className="block text-[11px] font-medium text-amber-700 dark:text-amber-400"
                      >
                        {c.current ? "Its current folder" : c.busy}
                      </span>
                    )}
                  </span>
                </label>
              );
            })}
            {shown.length === 0 && choices.length > 0 && (
              <p className="px-1 py-2 text-xs text-zinc-500 dark:text-zinc-400">
                No folder matches “{query.trim()}”.
              </p>
            )}
            {projects.truncated && (
              <p className="px-1 text-[11px] text-zinc-400">
                Only the first 200 folders are listed; type a path for another.
              </p>
            )}
          </>
        )}
        <label
          data-testid="folder-option-typed"
          className={cn(
            row,
            "cursor-pointer",
            typed
              ? "border-blue-500 bg-blue-50/70 dark:border-blue-500/70 dark:bg-blue-950/30"
              : "border-dashed border-zinc-300 hover:border-blue-400 dark:border-zinc-700 dark:hover:border-blue-500/70",
          )}
        >
          <input
            type="radio"
            name="agent-folder"
            className="sr-only"
            checked={typed}
            onChange={typeAPath}
          />
          <TextCursorInput aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-zinc-400" />
          <span className="text-sm font-medium text-zinc-800 dark:text-zinc-200">Type a path…</span>
        </label>
      </div>
      {typed && (
        <div className="space-y-1">
          <Input
            data-testid="typed-path-input"
            aria-label="Folder path"
            aria-invalid={problem !== null && (touched || showProblem)}
            aria-describedby="typed-path-help"
            autoFocus
            autoComplete="off"
            spellCheck={false}
            placeholder="~/projects/my-app"
            value={value.path}
            onChange={(e) => {
              setTouched(true);
              onChange({ kind: "typed", path: e.target.value });
            }}
            className="font-mono text-xs"
          />
          <p
            id="typed-path-help"
            data-testid="typed-path-help"
            className={cn(
              "text-[11px]",
              problem && (touched || showProblem)
                ? "text-rose-600 dark:text-rose-400"
                : "text-zinc-400",
            )}
          >
            {problem && (touched || showProblem)
              ? problem
              : "Absolute, or starting with ~/ (the home of the user running the worker). The machine checks it."}
          </p>
        </div>
      )}
    </fieldset>
  );
}
