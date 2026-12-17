import { describe, expect, it } from "vitest";
import { ApiError, type UsageReaderInfo } from "@ro/api-client";

import { readerInstallProblemText, readerInstallQuestion, readerInstallView } from "./usage-reader";

const reader = (over: Partial<UsageReaderInfo> = {}): UsageReaderInfo => ({
  state: "idle",
  installed_version: "",
  offered_version: "0.9.27",
  npm_available: true,
  reason: "",
  reported_at: "2026-11-22T10:00:00Z",
  ...over,
});

describe("Install CodeBurn (D-088)", () => {
  it("offers nothing without a status, or before the worker reports", () => {
    expect(readerInstallView(null, false, null).kind).toBe("hidden");
    expect(readerInstallView(undefined, false, null).kind).toBe("hidden");
    expect(readerInstallView(reader({ state: "unknown" }), false, null).kind).toBe("hidden");
  });

  it("offers Install, or Update over an older version, and nothing when it is there", () => {
    expect(readerInstallView(reader(), false, null)).toEqual({
      kind: "offer",
      label: "Install CodeBurn 0.9.27",
      version: "0.9.27",
    });
    expect(readerInstallView(reader({ installed_version: "0.9.1" }), false, null)).toMatchObject({
      kind: "offer",
      label: "Update CodeBurn to 0.9.27",
    });
    expect(readerInstallView(reader({ installed_version: "0.9.27" }), false, null).kind).toBe(
      "hidden",
    );
  });

  it("explains a machine without npm instead of offering", () => {
    const v = readerInstallView(reader({ npm_available: false }), false, null);
    expect(v.kind).toBe("no_npm");
  });

  it("follows an install: sending, started, installing, then installed", () => {
    expect(readerInstallView(reader(), true, null).kind).toBe("installing");
    // Taken, and the page still holds the status it was clicked on.
    const clicked = reader();
    expect(readerInstallView(clicked, false, clicked.reported_at).kind).toBe("installing");
    // A newer report is believed: here a worker restart that says idle.
    expect(
      readerInstallView(reader({ reported_at: "2026-11-22T10:05:00Z" }), false, clicked.reported_at)
        .kind,
    ).toBe("offer");
    expect(readerInstallView(reader({ state: "installing" }), false, null).kind).toBe("installing");
    expect(
      readerInstallView(reader({ state: "installed", installed_version: "0.9.27" }), false, null)
        .kind,
    ).toBe("installed");
  });

  it("shows a failure with its reason, and a retry only with npm", () => {
    const failed = reader({ state: "failed", reason: "npm took longer than 3m0s" });
    expect(readerInstallView(failed, false, null)).toEqual({
      kind: "failed",
      text: "The last install failed: npm took longer than 3m0s.",
      label: "Install CodeBurn 0.9.27",
      version: "0.9.27",
    });
    expect(readerInstallView({ ...failed, npm_available: false }, false, null)).toMatchObject({
      kind: "failed",
      label: null,
    });
  });

  it("asks with the exact command", () => {
    const q = readerInstallQuestion("my-vps", "0.9.27");
    expect(q.title).toBe("Install CodeBurn 0.9.27 on my-vps?");
    expect(q.body).toContain(
      "npm install --global --prefix ~/.local --ignore-scripts codeburn@0.9.27",
    );
  });

  it("words the control plane's refusals", () => {
    const refused = new ApiError(
      409,
      {
        type: "about:blank",
        title: "Conflict",
        status: 409,
        code: "refused",
        detail: "an install is already running",
      },
      "x",
    );
    expect(readerInstallProblemText(refused)).toBe(
      "The worker did not install CodeBurn: an install is already running.",
    );
    const offline = new ApiError(
      409,
      {
        type: "about:blank",
        title: "Conflict",
        status: 409,
        code: "worker_offline",
      },
      "x",
    );
    expect(readerInstallProblemText(offline)).toContain("offline");
  });
});
