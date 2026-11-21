"use client";

import type { ReactNode } from "react";
import { cn } from "@ro/ui";

const base =
  "inline-flex max-w-full min-w-0 items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[11px] leading-4";
const idle =
  "border-zinc-200 bg-zinc-50 text-zinc-700 dark:border-zinc-700 dark:bg-zinc-800/60 dark:text-zinc-300";
const active =
  "border-blue-600 bg-blue-600 text-white dark:border-blue-500 dark:bg-blue-600 dark:text-white";

interface TagChipProps {
  tag: string;
  /** Selected, as the fleet's current tag filter. */
  active?: boolean;
  /** Makes the chip a button. */
  onClick?: (() => void) | undefined;
  /** After the tag, such as a count or a remove button. */
  children?: ReactNode;
  title?: string | undefined;
  className?: string | undefined;
  "data-testid"?: string;
}

/** A worker's tag (D-034), as plain text: a button when it filters or removes. */
export function TagChip({
  tag,
  active: isActive = false,
  onClick,
  children,
  title,
  className,
  "data-testid": testId,
}: TagChipProps) {
  const cls = cn(base, isActive ? active : idle, className);
  const label = <span className="truncate">{tag}</span>;
  if (onClick) {
    return (
      <button
        type="button"
        data-testid={testId}
        data-tag={tag}
        aria-pressed={isActive}
        title={title}
        onClick={onClick}
        className={cn(
          cls,
          !isActive &&
            "transition-colors hover:border-blue-400 hover:text-blue-700 dark:hover:border-blue-500 dark:hover:text-blue-300",
        )}
      >
        {label}
        {children}
      </button>
    );
  }
  return (
    <span data-testid={testId} data-tag={tag} title={title} className={cls}>
      {label}
      {children}
    </span>
  );
}
