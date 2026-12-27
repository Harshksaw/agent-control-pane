"use client";

import { type KeyboardEvent, type ReactNode, useRef, useState } from "react";
import type { FileEntry } from "@ro/api-client";

import { type TreeRow, rowKey, treeKey, visibleRows } from "@/lib/file-browser";
import type { FileTree as FileTreeData } from "@/lib/hooks/use-file-tree";
import { FileTreeItem } from "./file-tree-item";

/** The tree (WAI-ARIA tree view): one tab stop, the arrow keys move. */
export function FileTree({
  top,
  tree,
  previewing,
  startBlock,
  onOpenFile,
  onStartHere,
}: {
  top: string;
  tree: FileTreeData;
  previewing: string | null;
  startBlock: (path: string) => string | null;
  /** A file was chosen in the folder listed as `folder` (a key of the cache). */
  onOpenFile: (entry: FileEntry, folder: string) => void;
  onStartHere: (path: string) => void;
}) {
  const rows = visibleRows(top, tree.cache, tree.expanded);
  const [focused, setFocused] = useState<string | null>(null);
  const items = useRef(new Map<string, HTMLLIElement>());
  // The tab stop: the focused row while it is on screen, else the first.
  const tabStop = rows.some((r) => r.key === focused) ? focused : (rows[0]?.key ?? null);

  const moveTo = (key: string) => {
    setFocused(key);
    items.current.get(key)?.focus();
  };

  const act = (row: TreeRow) => {
    setFocused(row.key);
    if (row.action === "folder") {
      if (row.expanded) tree.collapse(row.key);
      else tree.expand(row.key);
    } else if (row.action === "file") {
      onOpenFile(row.entry, row.parentKey ?? top);
    }
  };

  const onKeyDown = (e: KeyboardEvent<HTMLUListElement>) => {
    // Keys in a row's menu are the menu's.
    const target = e.target as HTMLElement;
    if (target.getAttribute("role") !== "treeitem") return;
    if (e.key === "ContextMenu" || (e.shiftKey && e.key === "F10")) {
      // The folder's menu, from the keyboard.
      const trigger = target.querySelector<HTMLButtonElement>(
        ":scope > .tree-row [data-testid=folder-menu]",
      );
      if (trigger) {
        e.preventDefault();
        trigger.click();
      }
      return;
    }
    const result = treeKey(rows, tabStop, e.key);
    if (!result) return;
    e.preventDefault();
    switch (result.kind) {
      case "focus":
        moveTo(result.key);
        break;
      case "expand":
        tree.expand(result.key);
        break;
      case "collapse":
        tree.collapse(result.key);
        break;
      case "open":
        act(result.row);
        break;
    }
  };

  const byKey = new Map(rows.map((r) => [r.key, r]));
  const renderLevel = (folder: string, level: number): ReactNode => {
    const listing = tree.cache[folder]?.listing;
    if (!listing) return null;
    return listing.entries.map((entry, i) => {
      const key = rowKey(folder, entry, i);
      const row = byKey.get(key);
      if (!row || row.level !== level) return null;
      return (
        <FileTreeItem
          key={key}
          row={row}
          state={row.action === "folder" ? tree.cache[key] : undefined}
          selected={previewing !== null && previewing === entry.path}
          tabbable={tabStop === key}
          itemRef={(el) => {
            if (el) items.current.set(key, el);
            else items.current.delete(key);
          }}
          startBlock={startBlock}
          onAct={() => act(row)}
          onFocus={() => setFocused(key)}
          onRetry={() => tree.expand(key)}
          onStartHere={onStartHere}
        >
          {row.expanded && tree.cache[key]?.listing && (
            <ul role="group">{renderLevel(key, level + 1)}</ul>
          )}
        </FileTreeItem>
      );
    });
  };

  return (
    <ul
      role="tree"
      aria-label="Files"
      data-testid="file-tree"
      onKeyDown={onKeyDown}
      className="min-w-0 text-[13px]"
    >
      {renderLevel(top, 1)}
    </ul>
  );
}
