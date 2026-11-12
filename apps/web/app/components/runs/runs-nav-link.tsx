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
      className={`inline-flex shrink-0 items-center gap-1.5 rounded-lg px-2 py-1.5 text-xs font-medium transition-colors ${
        current
          ? "bg-blue-50 text-blue-700 dark:bg-blue-950/50 dark:text-blue-300"
          : "text-zinc-600 hover:bg-zinc-100 hover:text-zinc-900 dark:text-zinc-300 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
      }`}
    >
      <span>Runs</span>
    </Link>
  );
}
