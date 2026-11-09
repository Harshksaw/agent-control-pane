import {
  ApiError,
  type EndAllResult,
  type TerminalSession,
  type UpdateInfo,
  type Worker,
} from "@ro/api-client";
import { describe, expect, it } from "vitest";

import {
  autoUpdateProblemText,
  autoUpdateSavedText,
  autoUpdateSwitch,
  endAllProblemText,
  endAllQuestion,
  endAllResultText,
  endAllView,
  liveSessions,
  RESTART_BACK_WITHIN_MS,
  restartAccepted,
  restartBaseline,
  restartPhase,
  restartProblemText,
  restartRetryAfterMs,
  restartView,
} from "./worker-controls";

const info = (over: Partial<UpdateInfo> = {}): UpdateInfo => ({
  supported: true,
  state: "up_to_date",
  current_version: "v0.4.0",
  offered_version: "v0.4.0",
  reason: "",
  auto_update: true,
  auto_update_locked: false,
  can_set_auto_update: true,
  can_restart: true,
  reported_at: "2026-10-30T10:00:00Z",
  ...over,
});

const CONNECTED = "2026-10-30T10:00:00Z";

const worker = (over: { [K in keyof Worker]?: Worker[K] | undefined } = {}): Worker =>
  ({
    id: "worker_a",
    display_name: "my-vps",
    status: "online",
    os: "linux",
    worker_version: "v0.4.0",
    last_connected_at: CONNECTED,
    capabilities: {
      agents: ["claude-code"],
      features: ["tmux", "parallel_terminals"],
      cpu_count: 4,
      memory_bytes: 0,
    },
    update: info(),
    ...over,
  }) as unknown as Worker;

const session = (id: string, over: Partial<TerminalSession> = {}): TerminalSession => ({
  id,
  tmux_name: `ro-${id}`,
  slot: "extra",
  agent_type: "claude-code",
  workspace_dir: `/home/u/projects/${id}`,
  status: "running",
  start_request_id: "",
  title: null,
  started_at: "2026-10-30T09:00:00Z",
  ended_at: null,
  ...over,
});

const problem = (status: number, code?: string, detail?: string, retryAfter?: number) =>
  new ApiError(
    status,
    {
      type: "about:blank",
      title: "x",
      status,
      ...(code ? { code } : {}),
      ...(detail !== undefined ? { detail } : {}),
    },
    "x",
    retryAfter,
  );

describe("autoUpdateSwitch", () => {
  it("shows nothing when the control plane reports no update state", () => {
    expect(autoUpdateSwitch(worker({ update: undefined }), false, null)).toBeNull();
  });

  it("is on or off in words, and usable", () => {
    const on = autoUpdateSwitch(worker(), false, null)!;
    expect(on).toMatchObject({ checked: true, text: "On", enabled: true, reason: "", note: "" });
    const off = autoUpdateSwitch(worker({ update: info({ auto_update: false }) }), false, null)!;
    expect(off).toMatchObject({ checked: false, text: "Off", enabled: true, reason: "" });
    expect(off.note).toBe("Update now still works while it is off.");
  });

  it("is locked off, and disabled, when the machine sets RO_AUTO_UPDATE=off", () => {
    const sw = autoUpdateSwitch(
      worker({ update: info({ auto_update: false, auto_update_locked: true }) }),
      false,
      // Even a stale answer cannot draw it on.
      true,
    )!;
    expect(sw.checked).toBe(false);
    expect(sw.text).toBe("Off — set on the machine");
    expect(sw.enabled).toBe(false);
    expect(sw.reason).toContain("RO_AUTO_UPDATE=off");
  });

  it("is disabled with 'update this worker first' for a worker older than the switch", () => {
    const sw = autoUpdateSwitch(
      worker({ update: info({ can_set_auto_update: false }) }),
      false,
      null,
    )!;
    expect(sw.enabled).toBe(false);
    expect(sw.reason).toContain("Update this worker first");
    expect(sw.text).toBe("On");
    const older = autoUpdateSwitch(
      worker({ update: info({ supported: false, state: "unknown", can_set_auto_update: false }) }),
      false,
      null,
    )!;
    expect(older.enabled).toBe(false);
    expect(older.reason).toContain("Update this worker first");
  });

  it("says so while offline", () => {
    const sw = autoUpdateSwitch(worker({ status: "offline", update: null }), false, null)!;
    expect(sw).toMatchObject({ enabled: false, reason: "The worker is offline." });
    expect(sw.text).toBe("Not known while offline");
  });

  it("says Saving… while a change is on its way, and shows the answer until a poll agrees", () => {
    const saving = autoUpdateSwitch(worker(), true, null)!;
    expect(saving.text).toBe("Saving…");
    expect(saving.enabled).toBe(false);
    const answered = autoUpdateSwitch(worker(), false, false)!;
    expect(answered).toMatchObject({ checked: false, text: "Off" });
  });

  it("shows downloading beside the switch, and that turning it off does not stop it (#121 LOW-4)", () => {
    const off = autoUpdateSwitch(
      worker({ update: info({ state: "downloading", auto_update: false }) }),
      false,
      null,
    )!;
    expect(off.downloading).toBe(true);
    expect(off.note).toContain("does not stop it");
    const on = autoUpdateSwitch(worker({ update: info({ state: "downloading" }) }), false, null)!;
    expect(on.downloading).toBe(true);
    expect(on.note).toBe("");
    const locked = autoUpdateSwitch(
      worker({
        update: info({ state: "downloading", auto_update: false, auto_update_locked: true }),
      }),
      false,
      null,
    )!;
    expect(locked.downloading).toBe(true);
    expect(autoUpdateSwitch(worker(), false, null)!.downloading).toBe(false);
  });
});

describe("autoUpdateSavedText and autoUpdateProblemText", () => {
  it("says what the worker now does", () => {
    expect(autoUpdateSavedText(false, info({ current_version: "v0.4.0" }))).toBe(
      "Auto-update is off. The worker stays on v0.4.0 until you choose Update now.",
    );
    expect(autoUpdateSavedText(false, info({ state: "downloading" }))).toContain("goes on");
    expect(autoUpdateSavedText(true, info({ state: "pending", offered_version: "v0.5.0" }))).toBe(
      "Auto-update is on. v0.5.0 is installing now.",
    );
    expect(autoUpdateSavedText(true, info())).toBe("Auto-update is on.");
  });

  it("names each refusal", () => {
    expect(autoUpdateProblemText(problem(409, "locked"))).toContain("RO_AUTO_UPDATE=off");
    expect(autoUpdateProblemText(problem(409, "locked"))).toContain("Nothing was changed");
    expect(autoUpdateProblemText(problem(502, "not_saved"))).toContain("could not save");
    expect(autoUpdateProblemText(problem(409, "busy"))).toContain("waiting for its answer");
    expect(autoUpdateProblemText(problem(409, "not_supported"))).toContain(
      "Update this worker first",
    );
    expect(autoUpdateProblemText(problem(504, "worker_timeout"))).toContain("did not answer");
    expect(autoUpdateProblemText(problem(409, "worker_offline"))).toBe("The worker went offline.");
    expect(autoUpdateProblemText(new Error("secret detail"))).toBe(
      "The request failed. Try again.",
    );
  });
});

describe("restart", () => {
  const T0 = 1_000_000;
  const since = restartBaseline(worker());

  it("is usable on an online worker that can restart", () => {
    expect(restartView(worker(), null, T0)).toEqual({
      enabled: true,
      reason: "",
      phase: "idle",
      status: "",
    });
  });

  it("follows an accepted restart until last_connected_at moves on", () => {
    const track = restartAccepted(worker(), since, T0);
    // The old connection is still reported, or the worker is briefly offline.
    expect(restartPhase(track, worker(), T0 + 1000)).toBe("restarting");
    expect(restartPhase(track, worker({ status: "offline", update: null }), T0 + 2000)).toBe(
      "restarting",
    );
    const v = restartView(worker(), track, T0 + 1000);
    expect(v.enabled).toBe(false);
    expect(v.status).toContain("Restarting…");
    expect(v.reason).toBe("");
    // Back: a later connection, online.
    const back = worker({ last_connected_at: "2026-10-30T10:00:03Z" });
    expect(restartPhase(track, back, T0 + 3000)).toBe("back");
    expect(restartView(back, track, T0 + 3000).status).toContain("Restarted");
    // A later connection that is offline again is not back.
    expect(
      restartPhase(
        track,
        worker({ status: "offline", update: null, last_connected_at: "2026-10-30T10:00:03Z" }),
        T0 + 3000,
      ),
    ).toBe("restarting");
  });

  it("does not use this browser's clock against the server's", () => {
    // The browser is an hour ahead: the reconnect is still seen.
    const track = restartAccepted(worker(), since, Date.parse("2026-10-30T11:00:00Z"));
    expect(
      restartPhase(
        track,
        worker({ last_connected_at: "2026-10-30T10:00:02Z" }),
        track.acceptedAtMs!,
      ),
    ).toBe("back");
  });

  it("says not back after 60 s, and still notices a late return", () => {
    const track = restartAccepted(worker(), since, T0);
    expect(restartPhase(track, worker(), T0 + RESTART_BACK_WITHIN_MS - 1)).toBe("restarting");
    expect(restartPhase(track, worker(), T0 + RESTART_BACK_WITHIN_MS)).toBe("late");
    expect(restartView(worker(), track, T0 + RESTART_BACK_WITHIN_MS).status).toBe(
      "Not back after 60 s; it may need a look on the machine.",
    );
    expect(
      restartPhase(track, worker({ last_connected_at: "2026-10-30T10:02:00Z" }), T0 + 120_000),
    ).toBe("back");
  });

  it("ignores a track for another worker", () => {
    const track = restartAccepted(worker({ id: "worker_b" }), since, T0);
    expect(restartPhase(track, worker(), T0 + 1000)).toBe("idle");
    expect(restartView(worker(), track, T0 + 1000).enabled).toBe(true);
  });

  it("waits out the one-a-minute limit after a restart, with the seconds left", () => {
    const track = { ...restartAccepted(worker(), since, T0), acceptedAtMs: null };
    const v = restartView(worker(), track, T0 + 15_000);
    expect(v.enabled).toBe(false);
    expect(v.reason).toBe("It was restarted less than a minute ago. Try again in 45 s.");
    expect(restartView(worker(), track, T0 + 60_000).enabled).toBe(true);
  });

  it("is disabled, with the reason, offline, for older or Windows workers, and while updating", () => {
    expect(restartView(worker({ status: "offline", update: null }), null, T0).reason).toBe(
      "The worker is offline.",
    );
    expect(
      restartView(worker({ update: info({ can_restart: false }) }), null, T0).reason,
    ).toContain("Update this worker first");
    expect(
      restartView(worker({ os: "windows", update: info({ can_restart: false }) }), null, T0).reason,
    ).toContain("On Windows");
    expect(
      restartView(worker({ update: info({ supported: false, state: "unknown" }) }), null, T0)
        .enabled,
    ).toBe(false);
    for (const state of ["downloading", "restarting"] as const) {
      const v = restartView(worker({ update: info({ state }) }), null, T0);
      expect(v.enabled, state).toBe(false);
      expect(v.reason, state).toContain("installing an update");
    }
  });

  it("reads the wait from a 429's Retry-After, else a minute", () => {
    expect(restartRetryAfterMs(problem(429, "too_soon", "", 42))).toBe(42_000);
    expect(restartRetryAfterMs(problem(429, "too_soon"))).toBe(60_000);
    expect(restartRetryAfterMs(problem(409, "busy"))).toBeNull();
    expect(restartRetryAfterMs(new Error("x"))).toBeNull();
  });

  it("names each refusal, with the worker's own reason", () => {
    expect(restartProblemText(problem(409, "busy", "a run is active"))).toBe(
      "The worker did not restart: a run is active. Try again when that is done.",
    );
    expect(restartProblemText(problem(409, "busy", "an update is being installed"))).toContain(
      "an update is being installed",
    );
    expect(restartProblemText(problem(409, "busy"))).toContain("it is busy");
    expect(restartProblemText(problem(429, "too_soon", "", 42))).toBe(
      "It was restarted less than a minute ago. Try again in 42 s.",
    );
    expect(restartProblemText(problem(504, "worker_timeout"))).toContain("within 10 s");
    expect(restartProblemText(problem(409, "worker_offline"))).toContain("offline");
    expect(restartProblemText(problem(409, "not_supported"))).toContain(
      "restart it on the machine",
    );
    expect(restartProblemText(problem(500, "internal"))).toBe("The request failed. Try again.");
  });
});

describe("end all", () => {
  const sessions = [
    session("tsess_1", { slot: "main", workspace_dir: "/home/u/ro-workspace" }),
    session("tsess_2", { agent_type: "codex", workspace_dir: "/home/u/projects/shop-api" }),
    session("tsess_3", { status: "exited", ended_at: "2026-10-30T09:30:00Z" }),
  ];

  it("counts live tabs, the main one included, as the control plane does", () => {
    expect(liveSessions(sessions).map((s) => s.id)).toEqual(["tsess_1", "tsess_2"]);
    expect(endAllView(worker(), sessions)).toEqual({
      count: 2,
      label: "End all agents (2)",
      enabled: true,
      reason: "",
    });
  });

  it("is disabled with N = 0, offline, or on a worker without parallel terminals", () => {
    expect(endAllView(worker(), [sessions[2]!])).toMatchObject({
      label: "End all agents (0)",
      enabled: false,
      reason: "No agents are running.",
    });
    expect(endAllView(worker({ status: "offline" }), sessions)).toMatchObject({
      enabled: false,
      reason: "The worker is offline.",
    });
    const old = worker({
      capabilities: { agents: [], features: ["tmux"], cpu_count: 1, memory_bytes: 0 },
    });
    expect(endAllView(old, sessions).enabled).toBe(false);
    expect(endAllView(old, sessions).reason).toContain("Update this worker first");
  });

  it("asks with the spec's words", () => {
    expect(endAllQuestion(worker(), 3)).toEqual({
      title: "End 3 agents on my-vps?",
      body: "Their terminals close; the folders are not touched.",
    });
    expect(endAllQuestion(worker(), 1)).toEqual({
      title: "End 1 agent on my-vps?",
      body: "Its terminal closes; the folder is not touched.",
    });
  });

  it("says what was sent and why each tab was skipped", () => {
    const result: EndAllResult = {
      ended: ["treq_1"],
      skipped: [
        { session_id: "tsess_2", reason: "busy" },
        { session_id: "tsess_x", reason: "not_live" },
        { session_id: "tsess_1", reason: "worker_offline" },
        { session_id: "tsess_1", reason: "failed" },
      ],
    };
    const out = endAllResultText(result, sessions);
    expect(out.summary).toBe("Ending 1 agent; 4 skipped.");
    expect(out.skipped).toEqual([
      "Codex in shop-api: skipped, a request for it is still waiting.",
      "A tab: skipped, it had already ended.",
      "Claude Code in ro-workspace: skipped, the worker went away.",
      "Claude Code in ro-workspace: skipped, the request could not be sent.",
    ]);
    expect(endAllResultText({ ended: ["treq_1", "treq_2"], skipped: [] }, sessions).summary).toBe(
      "Ending 2 agents. Their folders stay as they are.",
    );
    expect(
      endAllResultText(
        { ended: [], skipped: [{ session_id: "tsess_2", reason: "busy" }] },
        sessions,
      ).summary,
    ).toBe("Nothing was ended; 1 agent skipped.");
    expect(endAllResultText({ ended: [], skipped: [] }, sessions).summary).toBe(
      "There were no agents to end.",
    );
  });

  it("names a refusal", () => {
    expect(endAllProblemText(problem(409, "worker_offline"))).toBe(
      "The worker is offline; nothing was sent.",
    );
    expect(endAllProblemText(problem(409, "not_supported"))).toContain("Update this worker first");
    expect(endAllProblemText(problem(404, "not_found"))).toBe("This worker no longer exists.");
  });
});
