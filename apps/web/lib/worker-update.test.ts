import { ApiError, type UpdateInfo, type UpdateState, type Worker } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import { outcomeText, updateProblemText, updateView } from "./worker-update";

const info = (over: Partial<UpdateInfo> = {}): UpdateInfo => ({
  supported: true,
  state: "up_to_date",
  current_version: "v0.3.0",
  offered_version: "v0.4.0",
  reason: "",
  auto_update: true,
  auto_update_locked: false,
  can_set_auto_update: true,
  can_restart: true,
  reported_at: "2026-10-29T21:00:00Z",
  ...over,
});

const worker = (update: UpdateInfo | null | undefined): Worker =>
  ({ id: "worker_a", worker_version: "v0.3.0", status: "online", update }) as unknown as Worker;

const STATES: UpdateState[] = [
  "unknown",
  "up_to_date",
  "pending",
  "waiting_for_run",
  "auto_update_off",
  "not_writable",
  "failed_here",
  "downloading",
  "restarting",
  "dev_build",
  "no_release_key",
  "error",
];

describe("updateView", () => {
  it("shows nothing when the control plane does not report update state", () => {
    expect(updateView(worker(undefined))).toBeNull();
  });

  it("explains an offline worker and offers no actions", () => {
    const v = updateView(worker(null))!;
    expect(v.label).toBe("Offline");
    expect(v.check).toEqual({ enabled: false, reason: "The worker is offline." });
    expect(v.install.enabled).toBe(false);
  });

  it("tells the owner an old worker is updated on its machine, once", () => {
    const v = updateView(
      worker(info({ supported: false, state: "unknown", current_version: "" })),
    )!;
    expect(v.label).toBe("Update on the machine");
    expect(v.summary).toContain("Update it once on its machine");
    expect(v.check.enabled).toBe(false);
    expect(v.install.enabled).toBe(false);
    expect(v.current).toBe("v0.3.0");
  });

  it("has words and a colour for every state the API can send", () => {
    for (const state of STATES) {
      const v = updateView(worker(info({ state })))!;
      expect(v.label, state).not.toBe("");
      expect(v.summary, state).not.toBe("");
    }
  });

  it("lets Update now run only where it can do something", () => {
    const enabled = STATES.filter((state) => updateView(worker(info({ state })))!.install.enabled);
    expect(enabled).toEqual(["pending", "auto_update_off", "error"]);
    for (const state of STATES) {
      const v = updateView(worker(info({ state })))!;
      if (!v.install.enabled) expect(v.install.reason, state).not.toBe("");
    }
  });

  it("reads Update available for auto-update off, with the version", () => {
    const v = updateView(worker(info({ state: "auto_update_off", auto_update: false })))!;
    expect(v.label).toBe("Update available");
    expect(v.summary).toContain("v0.4.0");
    expect(v.summary).toContain("Update now");
    expect(v.autoUpdate).toBe(false);
    expect(v.install).toEqual({ enabled: true, reason: "" });
  });

  it("blocks both buttons while the worker updates, and marks the page busy", () => {
    for (const state of ["downloading", "restarting"] as const) {
      const v = updateView(worker(info({ state })))!;
      expect(v.busy, state).toBe(true);
      expect(v.check.enabled, state).toBe(false);
      expect(v.install.enabled, state).toBe(false);
    }
    expect(updateView(worker(info({ state: "up_to_date" })))!.busy).toBe(false);
  });

  it("passes the worker's reason through and falls back to the worker's own version", () => {
    const v = updateView(
      worker(
        info({
          state: "not_writable",
          reason: "the worker's binary directory is not writable: /usr/local/bin",
          current_version: "",
        }),
      ),
    )!;
    expect(v.reason).toBe("the worker's binary directory is not writable: /usr/local/bin");
    expect(v.current).toBe("v0.3.0");
    expect(v.tone).toBe("warn");
  });

  it("does not repeat a run's reason, which the summary already gives", () => {
    const v = updateView(
      worker(info({ state: "waiting_for_run", reason: "a supervised run is active" })),
    )!;
    expect(v.reason).toBe("");
    expect(v.summary).toContain("supervised run is active");
  });

  it("does not claim the server offers a release when none is offered", () => {
    const v = updateView(worker(info({ state: "up_to_date", offered_version: "" })))!;
    expect(v.summary).toContain("offers no newer release");
  });
});

describe("outcomeText", () => {
  it("says what a check found", () => {
    expect(outcomeText("check", info({ state: "up_to_date" }))).toBe(
      "Checked: up to date (the server offers v0.4.0).",
    );
    expect(outcomeText("check", info({ state: "auto_update_off" }))).toContain("Choose Update now");
  });

  it("says an install started, waits, or did not happen", () => {
    expect(outcomeText("install", info({ state: "downloading" }))).toContain("Updating to v0.4.0");
    expect(outcomeText("install", info({ state: "waiting_for_run" }))).toContain(
      "when the running work ends",
    );
    expect(outcomeText("install", info({ state: "failed_here" }))).toBe(
      "Not updated. See the reason above.",
    );
    expect(outcomeText("check", info({ state: "error" }))).toBe("Checked. See the reason above.");
  });
});

describe("updateProblemText", () => {
  const problem = (status: number, code?: string) =>
    new ApiError(
      status,
      { type: "about:blank", title: "x", status, ...(code ? { code } : {}) },
      "x",
    );

  it("names each refusal the API documents", () => {
    expect(updateProblemText(problem(409, "worker_offline"))).toBe("The worker went offline.");
    expect(updateProblemText(problem(409, "not_supported"))).toContain("older than update control");
    expect(updateProblemText(problem(409, "busy"))).toContain("already waiting");
    expect(updateProblemText(problem(504, "worker_timeout"))).toContain("did not answer");
    expect(updateProblemText(problem(503, "worker_busy"))).toContain("not keeping up");
    expect(updateProblemText(problem(404, "not_found"))).toBe("This worker no longer exists.");
    expect(updateProblemText(problem(401))).toContain("signed out");
  });

  it("does not leak anything for an unexpected failure", () => {
    expect(updateProblemText(new Error("boom with details"))).toBe(
      "The request failed. Try again.",
    );
    expect(updateProblemText(problem(500, "internal"))).toBe("The request failed. Try again.");
  });
});
