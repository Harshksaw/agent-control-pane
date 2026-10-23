import type { SVGProps } from "react";

import { PRODUCT_NAME } from "@/lib/brand";

// The Run Control mark (D-044): a graphite rounded square, a blue boundary
// left open on the right, a white prompt chevron, and a short control bar
// standing in the opening. app/icon.svg is the canonical drawing; this
// component repeats its shapes so the mark renders inline without a request,
// and run-control-icon.test.ts fails if the two drift apart.
//
// The mark is decorative (aria-hidden): wherever it identifies the product,
// put the name next to it, as RunControlLockup does.

interface RunControlIconProps extends Omit<SVGProps<SVGSVGElement>, "children"> {
  size?: number | string;
}

export function RunControlIcon({ size = 28, ...props }: RunControlIconProps) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 32 32"
      width={size}
      height={size}
      fill="none"
      aria-hidden="true"
      focusable="false"
      {...props}
    >
      <rect width="32" height="32" rx="7" fill="#111827" />
      <path
        d="M26 10V10.5A4.5 4.5 0 0 0 21.5 6H10.5A4.5 4.5 0 0 0 6 10.5V21.5A4.5 4.5 0 0 0 10.5 26H21.5A4.5 4.5 0 0 0 26 21.5V22"
        stroke="#3b82f6"
        strokeWidth="2.5"
        strokeLinecap="round"
      />
      <path
        d="M11 11.5L15.5 16L11 20.5"
        stroke="#ffffff"
        strokeWidth="2.75"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <path d="M26 14V18" stroke="#7dd3fc" strokeWidth="3" strokeLinecap="round" />
    </svg>
  );
}

// The mark with the product name beside it. nameClassName styles the name,
// for example to hide it on narrow screens where the context already says
// which product this is.
export function RunControlLockup({
  size = 28,
  className = "",
  nameClassName = "",
}: {
  size?: number;
  className?: string;
  nameClassName?: string;
}) {
  return (
    <span className={`flex items-center gap-2 ${className}`}>
      <RunControlIcon size={size} className="shrink-0" />
      <span className={`font-bold tracking-tight text-zinc-900 dark:text-zinc-50 ${nameClassName}`}>
        {PRODUCT_NAME}
      </span>
    </span>
  );
}
