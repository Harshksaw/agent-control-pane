// Error reports from the dashboard (D-070): browser and server errors to a
// Sentry-protocol endpoint, Better Stack's error tracking in production.
//
// Only the error leaves: its type, message and stack, with secrets masked and
// query strings cut, because the dashboard's URLs carry folder paths and file
// names (?path=, ?directory=, ?name=). No request, user, breadcrumbs,
// session replay, tracing, source lines or local variables. The same rules
// as the control plane's reports (go/internal/platform/observability).

import type { ErrorEvent } from "@sentry/nextjs";

// The bearer secrets the control plane issues; mirrors logging.secretToken.
const SECRET = /\b(rols|rowk|rocp)_[A-Za-z0-9_-]{16,}/g;
// A query string or fragment inside any text: everything from ? or # up to
// a space or quote.
const QUERY = /[?#][^\s"'`)<>]*/g;
const MAX = 1024;

/** mask removes secrets and query strings from text, and cuts it to 1 KiB. */
export function mask(text: string): string {
  let out = text.replace(SECRET, "$1_[REDACTED]").replace(QUERY, "");
  if (out.length > MAX) out = `${out.slice(0, MAX)}…`;
  return out;
}

// Contexts the SDK may attach that describe the runtime, not the person.
const KEPT_CONTEXTS = new Set(["os", "browser", "runtime", "device", "app"]);

/** scrubEvent is the last check on every report: whatever an SDK path
 * attached, only the error and the runtime it happened in leave. */
export function scrubEvent(event: ErrorEvent): ErrorEvent {
  delete event.request;
  delete event.user;
  delete event.breadcrumbs;
  delete event.extra;
  delete event.transaction;
  delete event.server_name;
  delete event.modules;
  delete event.sdkProcessingMetadata;
  event.tags = {};
  if (event.contexts) {
    for (const key of Object.keys(event.contexts)) {
      if (!KEPT_CONTEXTS.has(key)) delete event.contexts[key];
    }
  }
  if (typeof event.message === "string") event.message = mask(event.message);
  if (event.logentry?.message) event.logentry = { message: mask(event.logentry.message) };
  for (const ex of event.exception?.values ?? []) {
    if (ex.value) ex.value = mask(ex.value);
    for (const frame of ex.stacktrace?.frames ?? []) {
      if (frame.abs_path) frame.abs_path = mask(frame.abs_path);
      if (frame.filename) frame.filename = mask(frame.filename);
      delete frame.vars;
      delete frame.pre_context;
      delete frame.context_line;
      delete frame.post_context;
    }
  }
  return event;
}

/** reportOptions are the init options both runtimes share. */
export function reportOptions(dsn: string) {
  return {
    dsn,
    environment: process.env.NODE_ENV,
    sendDefaultPii: false,
    // No tracing: a transaction's name is a URL.
    tracesSampleRate: 0,
    maxBreadcrumbs: 0,
    beforeBreadcrumb: () => null,
    beforeSend: scrubEvent,
    // A storm in one tab must not use up the month's quota.
    maxValueLength: MAX,
  };
}
