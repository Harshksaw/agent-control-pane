"use client";

import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import { type Account, getMe } from "../auth";

/**
 * The signed-in account: undefined while asking, null once signed out (the
 * page is then on its way to /login, which comes back to `next`).
 */
export function useSignedIn(next: string): Account | null | undefined {
  const router = useRouter();
  const [account, setAccount] = useState<Account | null | undefined>(undefined);
  useEffect(() => {
    let active = true;
    getMe()
      .then((me) => {
        if (!active) return;
        setAccount(me);
        if (me === null) router.push(`/login?next=${encodeURIComponent(next)}`);
      })
      .catch(() => {
        if (!active) return;
        setAccount(null);
        router.push("/login");
      });
    return () => {
      active = false;
    };
    // The page asks once; `next` only matters for the first answer.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [router]);
  return account;
}
