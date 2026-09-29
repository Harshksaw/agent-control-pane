export type StatusTone = "ok" | "down" | "unknown";

const dot: Record<StatusTone, string> = {
  ok: "bg-emerald-500",
  down: "bg-rose-500",
  unknown: "bg-zinc-400",
};

export interface StatusIndicatorProps {
  label: string;
  value: string;
  tone: StatusTone;
}

/** One labelled status row: coloured dot, label, value. */
export function StatusIndicator({ label, value, tone }: StatusIndicatorProps) {
  return (
    <div className="flex items-center justify-between gap-6 py-2">
      <span className="text-zinc-600 dark:text-zinc-400">{label}</span>
      <span className="flex items-center gap-2 font-medium">
        <span aria-hidden className={`inline-block size-2 rounded-full ${dot[tone]}`} />
        {value}
      </span>
    </div>
  );
}
