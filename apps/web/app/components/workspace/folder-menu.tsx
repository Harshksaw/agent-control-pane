"use client";

import { useEffect, useState } from "react";
import { Copy, Ellipsis, Menu, MenuItem, Play, cn } from "@ro/ui";

import { writeClipboard } from "@/lib/clipboard";
import { iconButton } from "./explorer-notice";

/** A folder's actions in the Explorer: start an agent there, or copy its path. */
export function FolderMenu({
  path,
  block,
  label,
  testId,
  onStartHere,
}: {
  path: string;
  block: string | null;
  label: string;
  testId: string;
  onStartHere: (path: string) => void;
}) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(t);
  }, [copied]);
  return (
    <Menu
      label={`${label}: actions`}
      align="end"
      data-testid={`${testId}-content`}
      trigger={(props) => (
        <button
          {...props}
          data-testid={testId}
          aria-label={copied ? "Path copied" : "Folder actions"}
          title={copied ? "Path copied" : "Folder actions"}
          tabIndex={-1}
          className={cn(iconButton, "h-6 w-6")}
        >
          <Ellipsis aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      )}
    >
      <MenuItem
        data-testid="folder-start-here"
        icon={<Play />}
        disabledReason={block}
        onSelect={() => onStartHere(path)}
      >
        Start agent here
      </MenuItem>
      <MenuItem
        data-testid="folder-copy-path"
        icon={<Copy />}
        onSelect={() => {
          writeClipboard(path).then(
            () => setCopied(true),
            () => {},
          );
        }}
      >
        Copy path
      </MenuItem>
    </Menu>
  );
}
