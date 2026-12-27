import type { ReactNode } from "react";

import { cn } from "./utils";

/**
 * `card`: a raised card with a title, a line of text and actions, as for a
 * load that failed. `dashed`: a quiet dashed box with one line, as for a
 * filter that matches nothing.
 */
export type EmptyStateVariant = "card" | "dashed";

const BOX: Record<EmptyStateVariant, string> = {
  card: "rounded-2xl border border-zinc-200 bg-white p-8 text-center shadow-sm dark:border-zinc-800 dark:bg-zinc-900",
  dashed:
    "rounded-xl border border-dashed border-zinc-300 p-8 sm:p-12 text-center text-sm text-zinc-500 dark:border-zinc-700 dark:text-zinc-400",
};

export interface EmptyStateProps {
  variant?: EmptyStateVariant;
  /** The card's heading; a dashed box has none. */
  title?: ReactNode;
  /** The card's line under the title, or the dashed box's text. */
  children?: ReactNode;
  /** Buttons or links under the card's text. */
  actions?: ReactNode;
  className?: string;
  "data-testid"?: string;
}

/** What a screen shows when it has nothing to list, or could not load it. */
export function EmptyState({
  variant = "card",
  title,
  children,
  actions,
  className,
  "data-testid": testId,
}: EmptyStateProps) {
  if (variant === "dashed") {
    return (
      <div data-testid={testId} className={cn(BOX.dashed, className)}>
        {children}
      </div>
    );
  }
  return (
    <div data-testid={testId} className={cn(BOX.card, className)}>
      {title && (
        <h2 className="text-base font-semibold text-zinc-900 dark:text-zinc-100">{title}</h2>
      )}
      {children && <p className="mt-2 text-sm text-zinc-500 dark:text-zinc-400">{children}</p>}
      {actions && <div className="mt-4">{actions}</div>}
    </div>
  );
}
