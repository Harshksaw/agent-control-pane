/**
 * Where to go after signing in or up, from a ?next= parameter. Only a path on
 * this site is followed: anything else, such as an absolute URL, a
 * protocol-relative //host, or a backslash some browsers read as a slash,
 * falls back to "/", so a crafted link cannot send someone elsewhere.
 */
export function safeNext(next: string | null | undefined): string {
  if (!next || !next.startsWith("/") || next.startsWith("//") || next.includes("\\")) {
    return "/";
  }
  // Control characters (a tab or newline inside "/\t/evil.example") are
  // dropped by URL parsers; refuse rather than guess.
  for (let i = 0; i < next.length; i++) {
    if (next.charCodeAt(i) < 0x20 || next.charCodeAt(i) === 0x7f) return "/";
  }
  return next;
}

/** The ?next= value of the current page, made safe. Browser only. */
export function nextFromLocation(): string {
  return safeNext(new URLSearchParams(window.location.search).get("next"));
}

/** A link to path that carries ?next=, or path alone when next is "/". */
export function withNext(path: string, next: string): string {
  return next === "/" ? path : `${path}?next=${encodeURIComponent(next)}`;
}
