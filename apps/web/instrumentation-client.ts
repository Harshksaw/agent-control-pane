// The browser's error reports (D-070). NEXT_PUBLIC_RO_ERROR_DSN is read
// when the dashboard is built (infra/deploy/install.sh takes it from
// RO_WEB_ERROR_DSN in web.env); without it nothing is sent. A browser DSN is
// public by design: it can only submit reports.
import * as Sentry from "@sentry/nextjs";

import { reportOptions } from "@/lib/error-reports";

const dsn = process.env.NEXT_PUBLIC_RO_ERROR_DSN;

if (dsn) {
  Sentry.init({
    ...reportOptions(dsn),
    // Replay, tracing and user feedback are off: the page shows terminals
    // and files.
    integrations: (defaults) =>
      defaults.filter(
        (i) => !["Replay", "BrowserTracing", "Feedback", "Breadcrumbs"].includes(i.name),
      ),
  });
}
