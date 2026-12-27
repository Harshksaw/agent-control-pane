import { createContext, useContext, type HTMLAttributes, type ReactNode } from "react";

import { cn } from "./utils";

/**
 * `grid`: a label over its value, one column, two from `sm`. `rows`: the
 * label on the left and its value on the right, one pair a line.
 */
export type KeyValueLayout = "grid" | "rows";

const LayoutContext = createContext<KeyValueLayout>("grid");

const LIST: Record<KeyValueLayout, string> = {
  grid: "grid grid-cols-1 gap-x-6 gap-y-3 text-xs sm:grid-cols-2 sm:gap-y-4",
  rows: "space-y-2",
};
const PAIR: Record<KeyValueLayout, string | undefined> = {
  grid: undefined,
  rows: "flex justify-between gap-3",
};
const LABEL: Record<KeyValueLayout, string> = {
  grid: "font-mono text-zinc-400",
  rows: "text-zinc-500 dark:text-zinc-400",
};
const VALUE: Record<KeyValueLayout, string | undefined> = {
  grid: "mt-1",
  rows: undefined,
};
const DEFAULT_TONE = "text-zinc-900 dark:text-zinc-100";

export interface KeyValueListProps {
  layout?: KeyValueLayout;
  className?: string;
  children: ReactNode;
}

/** Facts as label and value pairs: a `<dl>` of `KeyValue`s. */
export function KeyValueList({ layout = "grid", className, children }: KeyValueListProps) {
  return (
    <LayoutContext.Provider value={layout}>
      <dl className={cn(LIST[layout], className)}>{children}</dl>
    </LayoutContext.Provider>
  );
}

export interface KeyValueProps extends Omit<HTMLAttributes<HTMLElement>, "children"> {
  label: ReactNode;
  children: ReactNode;
  /**
   * The value's colour, in place of the default near-black (light) and
   * near-white (dark); "" for none, as for content that brings its own.
   */
  tone?: string;
}

/** One fact. Extra props, `className` included, go to the value. */
export function KeyValue({
  label,
  children,
  tone = DEFAULT_TONE,
  className,
  ...rest
}: KeyValueProps) {
  const layout = useContext(LayoutContext);
  return (
    <div className={PAIR[layout]}>
      <dt className={LABEL[layout]}>{label}</dt>
      <dd {...rest} className={cn(VALUE[layout], className, tone)}>
        {children}
      </dd>
    </div>
  );
}
