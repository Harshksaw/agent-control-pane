import type { ReactNode } from "react";

import { cn } from "./utils";

export interface TabItem<T extends string> {
  id: T;
  label: ReactNode;
}

export interface TabsProps<T extends string> {
  /** Names the tabs for assistive tech, as "Workspace". */
  label: string;
  items: TabItem<T>[];
  value: T;
  onChange: (id: T) => void;
  /** Each tab's test id is the prefix and its id, as `tab-details`. */
  testIdPrefix?: string;
  className?: string;
}

/**
 * Tabs bound to a value and `onChange`: a row of buttons in an inset track,
 * the current one raised and marked `aria-current="page"`. Scrolls sideways
 * when narrow. Dark mode reads the host's `--ro-*` theme tokens.
 */
export function Tabs<T extends string>({
  label,
  items,
  value,
  onChange,
  testIdPrefix,
  className,
}: TabsProps<T>) {
  return (
    <nav
      aria-label={label}
      className={cn(
        "flex min-w-0 items-center gap-1 overflow-x-auto rounded-lg border border-zinc-200 bg-zinc-100 p-1 text-xs font-medium scrollbar-none sm:text-sm dark:border-[var(--ro-border)] dark:bg-[var(--ro-inset)]",
        className,
      )}
    >
      {items.map((tab) => (
        <button
          key={tab.id}
          type="button"
          aria-current={value === tab.id ? "page" : undefined}
          data-testid={testIdPrefix ? `${testIdPrefix}${tab.id}` : undefined}
          onClick={() => onChange(tab.id)}
          className={cn(
            "min-h-9 sm:min-h-7 shrink-0 whitespace-nowrap rounded-md px-3 py-1 transition-colors cursor-pointer",
            value === tab.id
              ? "bg-white font-semibold text-blue-600 shadow-xs dark:bg-[var(--ro-surface)] dark:text-blue-300"
              : "text-zinc-700 hover:text-zinc-950 dark:text-zinc-300 dark:hover:text-zinc-50",
          )}
        >
          {tab.label}
        </button>
      ))}
    </nav>
  );
}
