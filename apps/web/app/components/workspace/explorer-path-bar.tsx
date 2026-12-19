"use client";

import { useEffect, useRef } from "react";
import type { DirectoryListing } from "@ro/api-client";
import { CornerLeftUp } from "@ro/ui";

import { pathSegments, upTarget } from "@/lib/file-browser";
import { iconButton } from "./explorer-notice";

/** "All projects / projects / shop-api", ↑ one level up, and back to the tab's folder once moved. */
export function PathBar({
  listing,
  back,
  onGo,
  onBack,
}: {
  listing: DirectoryListing;
  /** The tab folder's name, when the tree shows another folder. */
  back: string | null;
  onGo: (path: string) => void;
  onBack: () => void;
}) {
  const segments = pathSegments(listing.path, listing.root);
  const up = upTarget(listing);
  const scroller = useRef<HTMLOListElement>(null);
  // The current folder, at the end, stays in view.
  useEffect(() => {
    const el = scroller.current;
    if (el) el.scrollLeft = el.scrollWidth;
  }, [listing.path]);

  return (
    <nav aria-label="Folder path" className="flex min-w-0 items-center gap-1">
      <button
        type="button"
        data-testid="explorer-up"
        aria-label="Up one folder"
        title="Up one folder"
        disabled={up === null}
        onClick={() => up !== null && onGo(up)}
        className={iconButton}
      >
        <CornerLeftUp aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
      <ol
        ref={scroller}
        data-testid="explorer-path"
        className="flex min-w-0 flex-1 items-center overflow-x-auto whitespace-nowrap font-mono text-[11px] scrollbar-subtle"
      >
        {segments.map((s, i) => {
          const last = i === segments.length - 1;
          return (
            <li key={s.path || "root"} className="flex shrink-0 items-center">
              {i > 0 && <span className="px-0.5 text-zinc-300 dark:text-zinc-600">/</span>}
              {last ? (
                <span
                  aria-current="location"
                  data-testid="explorer-path-segment"
                  className="font-semibold text-zinc-800 dark:text-zinc-100"
                  title={s.path}
                >
                  <bdi>{s.label}</bdi>
                </span>
              ) : (
                <button
                  type="button"
                  data-testid="explorer-path-segment"
                  title={s.path}
                  onClick={() => onGo(s.path)}
                  className="rounded px-0.5 text-zinc-500 hover:text-blue-600 hover:underline dark:text-zinc-400 dark:hover:text-blue-400"
                >
                  <bdi>{s.label}</bdi>
                </button>
              )}
            </li>
          );
        })}
      </ol>
      {back !== null && (
        <button
          type="button"
          data-testid="explorer-back"
          title="Back to this tab's folder"
          onClick={onBack}
          className="flex min-w-0 max-w-[45%] shrink-0 items-center gap-0.5 rounded px-1 font-mono text-[11px] text-blue-600 hover:underline dark:text-blue-400"
        >
          <span aria-hidden="true">↩</span>
          <bdi className="truncate">{back}</bdi>
        </button>
      )}
    </nav>
  );
}
