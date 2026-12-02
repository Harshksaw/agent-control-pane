import * as React from "react";

import { cn } from "./utils";

export interface BadgeProps extends React.HTMLAttributes<HTMLDivElement> {
  variant?: "default" | "secondary" | "outline" | "success" | "warning" | "destructive" | "info";
}

const badgeVariants: Record<NonNullable<BadgeProps["variant"]>, string> = {
  default:
    "border-transparent bg-zinc-900 text-zinc-50 hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200",
  secondary:
    "border-transparent bg-zinc-100 text-zinc-900 hover:bg-zinc-200/80 dark:bg-[#222730] dark:text-zinc-100 dark:hover:bg-[#2a303c]",
  outline:
    "border-zinc-300 text-zinc-900 dark:border-[#3b4252] dark:bg-[#222730]/60 dark:text-zinc-200",
  success:
    "border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-700/60 dark:bg-emerald-950/60 dark:text-emerald-300",
  warning:
    "border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-700/60 dark:bg-amber-950/60 dark:text-amber-300",
  destructive:
    "border-red-200 bg-red-50 text-red-800 dark:border-rose-700/60 dark:bg-rose-950/60 dark:text-rose-300",
  info: "border-blue-200 bg-blue-50 text-blue-800 dark:border-blue-700/60 dark:bg-blue-950/60 dark:text-blue-300",
};

export function Badge({ className, variant = "default", ...props }: BadgeProps) {
  return (
    <div
      className={cn(
        "inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium transition-colors focus:outline-none focus:ring-2 focus:ring-zinc-950 focus:ring-offset-2 dark:focus:ring-zinc-300",
        badgeVariants[variant],
        className,
      )}
      {...props}
    />
  );
}

Badge.displayName = "Badge";
