"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

/**
 * "Runs" in the header (Run UI design §1), beside the fleet. The approvals
 * inbox (§5) is its own button beside it (`approvals-inbox.tsx`): a button
 * cannot sit inside a link.
 */
export function RunsNavLink() {
  const pathname = usePathname();
  const current = pathname === "/runs" || pathname.startsWith("/runs/");
  return (
    <Link
      href="/runs"
      data-testid="header-runs-link"
      aria-current={current ? "page" : undefined}
      className={`inline-flex min-h-10 sm:min-h-8 shrink-0 items-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs font-medium transition-colors ${
        current
          ? "bg-blue-50 text-blue-700 dark:bg-blue-950/60 dark:text-blue-300"
          : "text-zinc-700 hover:bg-zinc-100 hover:text-zinc-950 dark:text-zinc-200 dark:hover:bg-[var(--ro-inset)] dark:hover:text-zinc-50"
      }`}
    >
      <span>Runs</span>
    </Link>
  );
}
