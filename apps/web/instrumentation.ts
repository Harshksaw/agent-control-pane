// The dashboard server's error reports (D-070): RO_WEB_ERROR_DSN from
// web.env, read at start. Without it nothing is sent.
import * as Sentry from "@sentry/nextjs";

import { reportOptions } from "@/lib/error-reports";

export async function register() {
  const dsn = process.env.RO_WEB_ERROR_DSN;
  if (!dsn || process.env.NEXT_RUNTIME !== "nodejs") return;
  Sentry.init({
    ...reportOptions(dsn),
    // The request (URL, headers, cookies) is never attached; scrubEvent
    // removes it if anything does.
    integrations: (defaults) =>
      defaults.filter((i) => !["RequestData", "Http", "Console", "ContextLines"].includes(i.name)),
  });
}

// Errors thrown while rendering or in a route handler. The request
// argument is not forwarded beyond what scrubEvent keeps.
export const onRequestError = Sentry.captureRequestError;
