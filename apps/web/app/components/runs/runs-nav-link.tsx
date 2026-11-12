"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import type { ReactNode } from "react";

/**
 * "Runs" in the header (Run UI design §1), beside the fleet. `approvals` is
 * the slot for the count of approvals waiting for an answer (§5, plan B4):
 * nothing is fetched here, and nothing shows until that badge is passed in.
 */
export function RunsNavLink({ approvals }: { approvals?: ReactNode }) {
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
      {approvals}
    </Link>
  );
}
