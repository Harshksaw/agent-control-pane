import { describe, expect, it } from "vitest";

import { ApiError, createApiClient } from "./index";

function fakeFetch(status: number, body: unknown, contentType = "application/json") {
  const calls: string[] = [];
  const f: typeof fetch = async (input) => {
    calls.push(String(input));
    return new Response(JSON.stringify(body), { status, headers: { "content-type": contentType } });
  };
  return { f, calls };
}

describe("api client", () => {
  it("fetches system status from the versioned route", async () => {
    const status = {
      control_plane: { status: "ok" },
      database: { status: "ok" },
      context_engine: { status: "unavailable" },
      workers: { total: 1, online: 1 },
    };
    const { f, calls } = fakeFetch(200, status);
    const client = createApiClient({ baseUrl: "http://cp.test/", fetch: f });
    await expect(client.getSystemStatus()).resolves.toEqual(status);
    expect(calls).toEqual(["http://cp.test/api/v1/system/status"]);
  });

  it("unwraps the workers list and escapes ids", async () => {
    const { f, calls } = fakeFetch(200, { workers: [] });
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.listWorkers()).resolves.toEqual([]);
    await client.getWorker("worker_a/b").catch(() => undefined);
    expect(calls).toEqual(["/api/v1/workers", "/api/v1/workers/worker_a%2Fb"]);
  });

  it("lists a worker's terminal sessions", async () => {
    const session = {
      id: "tsess_00000000000000000000000000",
      tmux_name: "ro-main",
      agent_type: "claude-code",
      status: "running",
      started_at: "2026-10-11T12:00:00Z",
      ended_at: null,
    };
    const { f, calls } = fakeFetch(200, { sessions: [session] });
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.listWorkerSessions("worker_a/b")).resolves.toEqual([session]);
    expect(calls).toEqual(["/api/v1/workers/worker_a%2Fb/sessions"]);
  });

  it("raises ApiError with problem details", async () => {
    const problem = { type: "about:blank", title: "Not Found", status: 404 };
    const { f } = fakeFetch(404, problem, "application/problem+json");
    const err = await createApiClient({ baseUrl: "", fetch: f })
      .getWorker("worker_x")
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(404);
    expect((err as ApiError).problem?.title).toBe("Not Found");
  });
});
