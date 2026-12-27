import type { HTMLAttributes } from "react";

import { cn } from "./utils";

export type PanelProps = HTMLAttributes<HTMLDivElement>;

/**
 * The raised surface content sits on: a rounded white box with a hairline
 * border (zinc-900 in dark mode), padded and lightly shadowed. `className`
 * adds to it or overrides the padding and shadow, as `p-5 shadow-none`.
 */
export function Panel({ className, ...rest }: PanelProps) {
  return (
    <div
      {...rest}
      className={cn(
        "rounded-xl border border-zinc-200 bg-white p-4 shadow-2xs sm:p-5 dark:border-zinc-800 dark:bg-zinc-900",
        className,
      )}
    />
  );
}
