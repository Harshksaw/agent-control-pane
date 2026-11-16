// The dashboard's one way of showing a time (spec §11.4.3): relative under
// an hour ("4s ago", "23 min ago"), the time today ("14:55"), "Yesterday
// 15:05", then the date ("16 Oct 15:05", with the year when it is not this
// year). Always a 24-hour clock; dates follow the browser's locale. The full
// timestamp goes in a `title` tooltip (formatFullTime).

const MINUTE_MS = 60_000;
const HOUR_MS = 60 * MINUTE_MS;

function valid(ms: number): boolean {
  return Number.isFinite(ms);
}

/** "14:55", or "14:55:07" with seconds. */
export function formatClock(ms: number, opts: { seconds?: boolean; locale?: string } = {}): string {
  if (!valid(ms)) return "";
  return new Intl.DateTimeFormat(opts.locale, {
    hour: "2-digit",
    minute: "2-digit",
    ...(opts.seconds ? { second: "2-digit" } : {}),
    hourCycle: "h23",
  }).format(ms);
}

function sameDay(a: Date, b: Date): boolean {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  );
}

/** How long ago: "just now", "4s ago", "23 min ago", "2h ago", "3d ago". */
export function formatTimeAgo(ms: number, now = Date.now()): string {
  const diffSec = Math.max(0, Math.floor((now - ms) / 1000));
  if (diffSec < 5) return "just now";
  if (diffSec < 60) return `${diffSec}s ago`;
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin} min ago`;
  const diffHours = Math.floor(diffMin / 60);
  if (diffHours < 24) return `${diffHours}h ago`;
  return `${Math.floor(diffHours / 24)}d ago`;
}

type When =
  | { kind: "ago"; ago: string }
  | { kind: "today"; clock: string }
  | { kind: "yesterday"; clock: string }
  | { kind: "date"; date: string; clock: string };

function when(ms: number, now: number, locale: string | undefined): When {
  if (now - ms < HOUR_MS) return { kind: "ago", ago: formatTimeAgo(ms, now) };
  const at = new Date(ms);
  const today = new Date(now);
  const clock = formatClock(ms, locale === undefined ? {} : { locale });
  if (sameDay(at, today)) return { kind: "today", clock };
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  if (sameDay(at, yesterday)) return { kind: "yesterday", clock };
  const date = new Intl.DateTimeFormat(locale, {
    day: "numeric",
    month: "short",
    ...(at.getFullYear() === today.getFullYear() ? {} : { year: "numeric" }),
  }).format(at);
  return { kind: "date", date, clock };
}

/**
 * When something happened, for lists: relative under an hour, then "14:55",
 * "Yesterday 15:05", "16 Oct 15:05", "16 Oct 2025 15:05". A time ahead of
 * `now` (another machine's clock) counts as now.
 */
export function formatWhen(ms: number, now = Date.now(), locale?: string): string {
  if (!valid(ms)) return "";
  const w = when(ms, now, locale);
  switch (w.kind) {
    case "ago":
      return w.ago;
    case "today":
      return w.clock;
    case "yesterday":
      return `Yesterday ${w.clock}`;
    case "date":
      return `${w.date} ${w.clock}`;
  }
}

/**
 * The same, to follow a verb: "exited 4 min ago", "exited at 14:55",
 * "exited yesterday at 15:05", "exited on 16 Oct at 15:05".
 */
export function formatWhenPhrase(ms: number, now = Date.now(), locale?: string): string {
  if (!valid(ms)) return "";
  const w = when(ms, now, locale);
  switch (w.kind) {
    case "ago":
      return w.ago;
    case "today":
      return `at ${w.clock}`;
    case "yesterday":
      return `yesterday at ${w.clock}`;
    case "date":
      return `on ${w.date} at ${w.clock}`;
  }
}

/** The full timestamp, for a tooltip: the date and a 24-hour time with seconds. */
export function formatFullTime(ms: number, locale?: string): string {
  if (!valid(ms)) return "";
  return new Intl.DateTimeFormat(locale, {
    dateStyle: "medium",
    timeStyle: "medium",
    hourCycle: "h23",
  }).format(ms);
}

/** An API timestamp in milliseconds; NaN when missing or unreadable. */
export function parseTime(iso: string | null | undefined): number {
  return iso ? Date.parse(iso) : Number.NaN;
}
