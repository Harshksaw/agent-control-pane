import type { ErrorEvent } from "@sentry/nextjs";
import { describe, expect, it } from "vitest";

import { mask, reportOptions, scrubEvent } from "./error-reports";

const SECRET = "rols_ABCDEFGHIJKLMNOPQRSTUVWX";

describe("error reports (lib/error-reports.ts)", () => {
  it("masks secrets and cuts query strings", () => {
    expect(mask(`fetch /api/v1/workers/w/files?path=/home/u/private failed ${SECRET}`)).toBe(
      "fetch /api/v1/workers/w/files failed rols_[REDACTED]",
    );
    expect(mask("https://cockpit.example/workers/x#tab=files")).toBe(
      "https://cockpit.example/workers/x",
    );
    expect(mask("x".repeat(3000)).length).toBeLessThanOrEqual(1025);
  });

  it("keeps the error and drops everything about the request and the person", () => {
    const event: ErrorEvent = {
      type: undefined,
      message: `boom ${SECRET}`,
      request: { url: "https://h/workers/x?name=tax.pdf", headers: { cookie: "ro_session=s" } },
      user: { id: "acct_1", ip_address: "1.2.3.4" },
      breadcrumbs: [{ message: "typed in terminal" }],
      extra: { path: "/home/u" },
      transaction: "/workers/worker_abc",
      tags: { url: "https://h/x?path=/home" },
      contexts: {
        os: { name: "Linux" },
        trace: { trace_id: "t", span_id: "s" },
        custom: { files: "a.pdf" },
      },
      exception: {
        values: [
          {
            type: "TypeError",
            value: "cannot read /api/v1/workers/w/files?path=/private",
            stacktrace: {
              frames: [
                {
                  abs_path: "https://h/_next/chunk.js?v=1",
                  context_line: "const secret = 1",
                  vars: { password: "x" },
                  pre_context: ["a"],
                },
              ],
            },
          },
        ],
      },
    };
    const out = scrubEvent(event);
    const all = JSON.stringify(out);
    for (const leak of [
      "tax.pdf",
      "ro_session",
      "acct_1",
      "1.2.3.4",
      "typed in terminal",
      "/home/u",
      "worker_abc",
      "private",
      SECRET,
      "const secret",
      "password",
      'files":"a.pdf',
    ]) {
      expect(all).not.toContain(leak);
    }
    expect(out.exception?.values?.[0]?.type).toBe("TypeError");
    expect(out.exception?.values?.[0]?.value).toBe("cannot read /api/v1/workers/w/files");
    expect(out.exception?.values?.[0]?.stacktrace?.frames?.[0]?.abs_path).toBe(
      "https://h/_next/chunk.js",
    );
    expect(out.contexts).toEqual({ os: { name: "Linux" } });
    expect(out.message).toBe("boom rols_[REDACTED]");
  });

  it("turns off everything that records a session", () => {
    const o = reportOptions("https://k@errors.example/1");
    expect(o.sendDefaultPii).toBe(false);
    expect(o.tracesSampleRate).toBe(0);
    expect(o.maxBreadcrumbs).toBe(0);
    expect(o.beforeBreadcrumb()).toBeNull();
    expect(o.beforeSend).toBe(scrubEvent);
  });
});
