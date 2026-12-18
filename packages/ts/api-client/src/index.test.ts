import { describe, expect, it } from "vitest";

import { ApiError, createApiClient, type GitInfo } from "./index";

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
      slot: "main",
      agent_type: "claude-code",
      workspace_dir: "/home/u/project",
      status: "running",
      start_request_id: "",
      started_at: "2026-10-11T12:00:00Z",
      ended_at: null,
    };
    const { f, calls } = fakeFetch(200, { sessions: [session] });
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.listWorkerSessions("worker_a/b")).resolves.toEqual([session]);
    expect(calls).toEqual(["/api/v1/workers/worker_a%2Fb/sessions"]);
  });

  it("starts, restarts and ends agents, returning the request", async () => {
    const request = {
      id: "treq_00000000000000000000000000",
      kind: "start",
      agent_type: "codex",
      directory: "~/projects/web",
      session_id: "",
      tmux_name: "",
      state: "pending",
      reason: "",
      detail: "",
      at: "2026-10-18T21:00:00Z",
      requested_by: "owner",
      end_reason: "",
    };
    const seen: { url: string; method: string | undefined; body: unknown }[] = [];
    const f: typeof fetch = async (input, init) => {
      seen.push({
        url: String(input),
        method: init?.method,
        body: init?.body === undefined ? undefined : JSON.parse(String(init.body)),
      });
      return new Response(JSON.stringify({ request }), {
        status: 202,
        headers: { "content-type": "application/json" },
      });
    };
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(
      client.startTerminal("worker_a/b", { agent_type: "codex", directory: "~/projects/web" }),
    ).resolves.toEqual(request);
    await client.restartTerminal("tsess_x", { agent_type: "claude-code" });
    await client.endTerminal("tsess_x");
    expect(seen).toEqual([
      {
        url: "/api/v1/workers/worker_a%2Fb/terminals",
        method: "POST",
        body: { agent_type: "codex", directory: "~/projects/web" },
      },
      {
        url: "/api/v1/sessions/tsess_x/restart",
        method: "POST",
        body: { agent_type: "claude-code" },
      },
      { url: "/api/v1/sessions/tsess_x/end", method: "POST", body: undefined },
    ]);
  });

  it("renames a tab and remembers the worker page's view (D-078)", async () => {
    const seen: { url: string; method: string | undefined; body: unknown }[] = [];
    const session = { id: "tsess_x", title: "Auth refactor" };
    const f: typeof fetch = async (input, init) => {
      seen.push({
        url: String(input),
        method: init?.method,
        body: init?.body === undefined ? undefined : JSON.parse(String(init.body)),
      });
      return init?.method === "PUT"
        ? new Response(null, { status: 204 })
        : new Response(JSON.stringify(session), {
            status: 200,
            headers: { "content-type": "application/json" },
          });
    };
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.renameTerminal("tsess_x", "Auth refactor")).resolves.toEqual(session);
    await client.renameTerminal("tsess_x", null);
    await expect(
      client.setWorkerView("worker_a/b", { tab: "ro-main", panel: "activity" }),
    ).resolves.toBeUndefined();
    expect(seen).toEqual([
      { url: "/api/v1/sessions/tsess_x", method: "PATCH", body: { title: "Auth refactor" } },
      { url: "/api/v1/sessions/tsess_x", method: "PATCH", body: { title: null } },
      {
        url: "/api/v1/workers/worker_a%2Fb/view",
        method: "PUT",
        body: { tab: "ro-main", panel: "activity" },
      },
    ]);
  });

  it("exposes the problem code of a refused start", async () => {
    const problem = { type: "about:blank", title: "Conflict", status: 409, code: "folder_in_use" };
    const { f } = fakeFetch(409, problem, "application/problem+json");
    const err = await createApiClient({ baseUrl: "", fetch: f })
      .startTerminal("worker_x", { agent_type: "codex", directory: "/srv" })
      .catch((e: unknown) => e);
    expect((err as ApiError).problem?.code).toBe("folder_in_use");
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

  it("signs in with a JSON POST and returns the account", async () => {
    const seen: { url: string; init: RequestInit | undefined }[] = [];
    const account = { id: "acct_00000000000000000000000000", email: "owner@example.com" };
    const f: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), init });
      return new Response(JSON.stringify(account), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    };
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(
      client.login({ email: account.email, password: "correct horse battery" }),
    ).resolves.toEqual(account);
    await expect(
      client.setup({ setup_token: "t", email: account.email, password: "correct horse battery" }),
    ).resolves.toEqual(account);
    expect(seen.map((s) => [s.url, s.init?.method])).toEqual([
      ["/api/v1/auth/login", "POST"],
      ["/api/v1/auth/setup", "POST"],
    ]);
    const [first] = seen;
    expect(JSON.parse(String(first?.init?.body))).toEqual({
      email: account.email,
      password: "correct horse battery",
    });
    expect(new Headers(first?.init?.headers).get("content-type")).toBe("application/json");
  });

  it("reads setup state and the signed-in account", async () => {
    const { f, calls } = fakeFetch(200, { needed: true });
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.getSetup()).resolves.toEqual({ needed: true });
    await client.getMe().catch(() => undefined);
    expect(calls).toEqual(["/api/v1/auth/setup", "/api/v1/auth/me"]);
  });

  it("signs out with an empty 204", async () => {
    const methods: (string | undefined)[] = [];
    const f: typeof fetch = async (_input, init) => {
      methods.push(init?.method);
      return new Response(null, { status: 204 });
    };
    await expect(createApiClient({ baseUrl: "", fetch: f }).logout()).resolves.toBeUndefined();
    expect(methods).toEqual(["POST"]);
  });

  it("creates a join code with a POST", async () => {
    const code = {
      code: "K7QM-2XRA",
      expires_at: "2026-10-13T10:15:00Z",
      command: "ro-worker join --server https://ro.example.com --code K7QM-2XRA",
    };
    const seen: { url: string; method: string | undefined }[] = [];
    const f: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), method: init?.method });
      return new Response(JSON.stringify(code), {
        status: 201,
        headers: { "content-type": "application/json" },
      });
    };
    await expect(createApiClient({ baseUrl: "", fetch: f }).createJoinCode()).resolves.toEqual(
      code,
    );
    expect(seen).toEqual([{ url: "/api/v1/join-codes", method: "POST" }]);
  });

  it("revokes a worker with an empty 204 and escapes the id", async () => {
    const seen: { url: string; method: string | undefined }[] = [];
    const f: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), method: init?.method });
      return new Response(null, { status: 204 });
    };
    await expect(
      createApiClient({ baseUrl: "", fetch: f }).revokeWorker("worker_a/b"),
    ).resolves.toBeUndefined();
    expect(seen).toEqual([{ url: "/api/v1/workers/worker_a%2Fb/revoke", method: "POST" }]);
  });

  it("removes a worker with DELETE, and a 409 carries its code", async () => {
    const seen: { url: string; method: string | undefined }[] = [];
    let status = 204;
    const f: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), method: init?.method });
      if (status === 204) return new Response(null, { status });
      const problem = { type: "about:blank", title: "Conflict", status, code: "worker_online" };
      return new Response(JSON.stringify(problem), {
        status,
        headers: { "content-type": "application/problem+json" },
      });
    };
    const api = createApiClient({ baseUrl: "", fetch: f });
    await expect(api.removeWorker("worker_a/b")).resolves.toBeUndefined();
    expect(seen).toEqual([{ url: "/api/v1/workers/worker_a%2Fb", method: "DELETE" }]);
    status = 409;
    const err = await api.removeWorker("worker_x").catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).problem?.code).toBe("worker_online");
  });

  it("patches a worker's name and icon, sending null to clear", async () => {
    const seen: { url: string; method: string | undefined; body: unknown }[] = [];
    const f: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), method: init?.method, body: JSON.parse(String(init?.body)) });
      return new Response(JSON.stringify({ id: "worker_x", display_name: "box" }), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    };
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(
      client.updateWorker("worker_a/b", { name: null, icon: { glyph: "rocket", color: "violet" } }),
    ).resolves.toMatchObject({ display_name: "box" });
    expect(seen).toEqual([
      {
        url: "/api/v1/workers/worker_a%2Fb",
        method: "PATCH",
        body: { name: null, icon: { glyph: "rocket", color: "violet" } },
      },
    ]);
  });

  it("reports 401 as ApiError so the UI can send the user to sign in", async () => {
    const problem = { type: "about:blank", title: "Unauthorized", status: 401 };
    const { f } = fakeFetch(401, problem, "application/problem+json");
    const err = await createApiClient({ baseUrl: "", fetch: f })
      .getMe()
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(401);
  });
});

describe("sign-up and connect requests (D-029)", () => {
  function recordingFetch(status: number, body?: unknown) {
    const calls: { url: string; method: string; body: string | undefined }[] = [];
    const f: typeof fetch = async (input, init) => {
      calls.push({
        url: String(input),
        method: init?.method ?? "GET",
        body: init?.body as string | undefined,
      });
      return new Response(body === undefined ? null : JSON.stringify(body), {
        status,
        headers: {
          "content-type": status >= 400 ? "application/problem+json" : "application/json",
        },
      });
    };
    return { f, calls };
  }

  it("signs up with a JSON POST", async () => {
    const { f, calls } = recordingFetch(200, { id: "acct_1", email: "a@example.com" });
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(
      client.signup({ email: "a@example.com", password: "long enough pw" }),
    ).resolves.toEqual({
      id: "acct_1",
      email: "a@example.com",
    });
    expect(calls[0]).toMatchObject({ url: "/api/v1/auth/signup", method: "POST" });
    expect(JSON.parse(calls[0]?.body ?? "null")).toEqual({
      email: "a@example.com",
      password: "long enough pw",
    });
  });

  it("reads, approves and denies a connect request by its escaped code", async () => {
    const info = { user_code: "K7QM-2XRA", display_name: "laptop", replaces: null };
    let { f, calls } = recordingFetch(200, info);
    let client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.getConnectRequest("K7QM 2XRA")).resolves.toEqual(info);
    expect(calls[0]).toMatchObject({ url: "/api/v1/connect-requests/K7QM%202XRA", method: "GET" });

    ({ f, calls } = recordingFetch(204));
    client = createApiClient({ baseUrl: "", fetch: f });
    await client.approveConnect("K7QM-2XRA");
    await client.denyConnect("K7QM-2XRA");
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "POST /api/v1/connect-requests/K7QM-2XRA/approve",
      "POST /api/v1/connect-requests/K7QM-2XRA/deny",
    ]);
  });

  it("reports an unknown or expired code as ApiError 404", async () => {
    const { f } = recordingFetch(404, {
      title: "Not Found",
      detail: "connect request is unknown, expired or already decided",
    });
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.getConnectRequest("ZZZZ-ZZZZ")).rejects.toMatchObject({ status: 404 });
  });
});

describe("file browser (D-047)", () => {
  const listing = {
    path: "/home/ro-agent/projects/web",
    root: "/home/ro-agent",
    parent: "/home/ro-agent/projects",
    git: null,
    entries: [],
    truncated: false,
  };

  it("lists the projects root without a path, and a folder with its path encoded", async () => {
    const { f, calls } = fakeFetch(200, listing);
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.listFiles("worker_a/b")).resolves.toEqual(listing);
    await client.listFiles("worker_x", "~/projects/my web&co");
    expect(calls).toEqual([
      "/api/v1/workers/worker_a%2Fb/files",
      "/api/v1/workers/worker_x/files?path=%7E%2Fprojects%2Fmy+web%26co",
    ]);
  });

  it("returns a folder's git info, with has_upstream", async () => {
    const git: GitInfo = {
      repo_root: "/home/ro-agent/projects/web",
      branch: "wip",
      head: "abc1234",
      ahead: 0,
      behind: 0,
      has_upstream: false,
      unavailable: false,
    };
    const { f } = fakeFetch(200, { ...listing, git });
    const got = await createApiClient({ baseUrl: "", fetch: f }).listFiles(
      "worker_x",
      "/home/ro-agent/projects/web",
    );
    expect(got.git).toEqual(git);
    expect(got.git?.has_upstream).toBe(false);
  });

  it("reads a file, sending allow_sensitive=1 only when asked", async () => {
    const file = {
      path: "/srv/.env",
      size: 3,
      binary: false,
      truncated: false,
      sha256: "f1d316d330440dea46d96ad43f6562ff9411c1b84700794dcd584f18146a18f6",
      text: "A=1",
    };
    const { f, calls } = fakeFetch(200, file);
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.readFile("worker_x", "/srv/a b.txt")).resolves.toEqual(file);
    await client.readFile("worker_x", "/srv/.env", { allowSensitive: true });
    await client.readFile("worker_x", "/srv/.env", { allowSensitive: false });
    expect(calls).toEqual([
      "/api/v1/workers/worker_x/files/content?path=%2Fsrv%2Fa+b.txt",
      "/api/v1/workers/worker_x/files/content?path=%2Fsrv%2F.env&allow_sensitive=1",
      "/api/v1/workers/worker_x/files/content?path=%2Fsrv%2F.env",
    ]);
  });

  it("exposes 503 files_stuck when the worker's reads are blocked", async () => {
    const problem = {
      type: "about:blank",
      title: "Service Unavailable",
      status: 503,
      code: "files_stuck",
    };
    const { f } = fakeFetch(503, problem, "application/problem+json");
    const err = await createApiClient({ baseUrl: "", fetch: f })
      .listFiles("worker_x")
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 503, problem: { code: "files_stuck" } });
  });

  it("exposes the problem code of a refused read", async () => {
    const problem = {
      type: "about:blank",
      title: "Conflict",
      status: 409,
      code: "confirm_sensitive",
    };
    const { f } = fakeFetch(409, problem, "application/problem+json");
    const err = await createApiClient({ baseUrl: "", fetch: f })
      .readFile("worker_x", "/srv/.env")
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).problem?.code).toBe("confirm_sensitive");
  });
});

describe("context slot (D-069)", () => {
  it("builds the upload's URL, with the folder and name encoded and the base included", () => {
    const client = createApiClient({ baseUrl: "https://ro.example/", fetch: globalThis.fetch });
    expect(
      client.contextUploadUrl("worker_a/b", {
        directory: "~/projects/my web&co",
        name: "a b&c.pdf",
      }),
    ).toBe(
      "https://ro.example/api/v1/workers/worker_a%2Fb/context?directory=%7E%2Fprojects%2Fmy+web%26co&name=a+b%26c.pdf",
    );
    expect(
      client.contextUploadUrl("worker_x", {
        directory: "/srv",
        name: ".env",
        allowSensitive: true,
      }),
    ).toBe(
      "https://ro.example/api/v1/workers/worker_x/context?directory=%2Fsrv&name=.env&allow_sensitive=1",
    );
    expect(
      client.contextUploadUrl("worker_x", {
        directory: "/srv",
        name: ".env",
        allowSensitive: false,
      }),
    ).toBe("https://ro.example/api/v1/workers/worker_x/context?directory=%2Fsrv&name=.env");
  });

  it("removes a file, and exposes the problem code of a refusal", async () => {
    const seen: { url: string; method: string | undefined }[] = [];
    const ok: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), method: init?.method });
      return new Response(null, { status: 204 });
    };
    await expect(
      createApiClient({ baseUrl: "", fetch: ok }).removeContextFile("worker_x", {
        directory: "/srv",
        name: "a b.pdf",
      }),
    ).resolves.toBeUndefined();
    expect(seen).toEqual([
      { url: "/api/v1/workers/worker_x/context?directory=%2Fsrv&name=a+b.pdf", method: "DELETE" },
    ]);

    const problem = { type: "about:blank", title: "Not Found", status: 404, code: "not_found" };
    const { f } = fakeFetch(404, problem, "application/problem+json");
    const err = await createApiClient({ baseUrl: "", fetch: f })
      .removeContextFile("worker_x", { directory: "/srv", name: "gone.pdf" })
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).problem?.code).toBe("not_found");
  });
});

describe("update control (D-056)", () => {
  const info = {
    supported: true,
    state: "auto_update_off",
    current_version: "v0.3.0",
    offered_version: "v0.4.0",
    reason: "",
    auto_update: false,
    reported_at: "2026-10-29T21:00:00Z",
  };

  it("posts check and install to the worker's update routes, with the id encoded", async () => {
    const seen: { url: string; method: string; body: unknown }[] = [];
    const f: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), method: init?.method ?? "GET", body: init?.body });
      return new Response(JSON.stringify(info), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    };
    const client = createApiClient({ baseUrl: "", fetch: f });
    await expect(client.checkWorkerUpdate("worker_a/b")).resolves.toEqual(info);
    await expect(client.installWorkerUpdate("worker_x")).resolves.toEqual(info);
    expect(seen.map((s) => [s.method, s.url, s.body])).toEqual([
      ["POST", "/api/v1/workers/worker_a%2Fb/update/check", undefined],
      ["POST", "/api/v1/workers/worker_x/update/install", undefined],
    ]);
  });

  it("surfaces the problem code of a refused request", async () => {
    const { f } = fakeFetch(
      409,
      { type: "about:blank", title: "Conflict", status: 409, code: "not_supported" },
      "application/problem+json",
    );
    const err = await createApiClient({ baseUrl: "", fetch: f })
      .installWorkerUpdate("worker_x")
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).problem?.code).toBe("not_supported");
  });
});

describe("worker controls (D-057)", () => {
  function recording(status: number, body: unknown) {
    const seen: { url: string; method: string; body: unknown }[] = [];
    const f: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), method: init?.method ?? "GET", body: init?.body });
      return new Response(JSON.stringify(body), {
        status,
        headers: { "content-type": "application/json" },
      });
    };
    return { seen, client: createApiClient({ baseUrl: "", fetch: f }) };
  }

  it("puts the auto-update setting and resolves with the worker's status", async () => {
    const info = { supported: true, state: "up_to_date", auto_update: false };
    const { seen, client } = recording(200, info);
    await expect(client.setWorkerAutoUpdate("worker_a/b", false)).resolves.toEqual(info);
    await client.setWorkerAutoUpdate("worker_x", true);
    expect(seen.map((s) => [s.method, s.url, s.body])).toEqual([
      ["PUT", "/api/v1/workers/worker_a%2Fb/update/auto", '{"enabled":false}'],
      ["PUT", "/api/v1/workers/worker_x/update/auto", '{"enabled":true}'],
    ]);
  });

  it("posts a CodeBurn install and resolves with its request id", async () => {
    const { seen, client } = recording(202, { request_id: "ureq_2" });
    await expect(client.installUsageReader("worker_x")).resolves.toBe("ureq_2");
    expect(seen.map((s) => [s.method, s.url])).toEqual([
      ["POST", "/api/v1/workers/worker_x/usage/reader/install"],
    ]);
  });

  it("posts a restart and resolves with its request id", async () => {
    const { seen, client } = recording(202, { request_id: "ureq_1" });
    await expect(client.restartWorker("worker_x")).resolves.toBe("ureq_1");
    expect(seen.map((s) => [s.method, s.url])).toEqual([
      ["POST", "/api/v1/workers/worker_x/restart"],
    ]);
  });

  it("posts end all and resolves with what was sent and skipped", async () => {
    const result = {
      ended: ["treq_1"],
      skipped: [{ session_id: "tsess_2", reason: "busy" }],
    };
    const { seen, client } = recording(202, result);
    await expect(client.endAllTerminals("worker_x")).resolves.toEqual(result);
    expect(seen.map((s) => [s.method, s.url])).toEqual([
      ["POST", "/api/v1/workers/worker_x/terminals/end-all"],
    ]);
  });

  it("answers the Home agent's end request and resolves with the request", async () => {
    const request = {
      id: "treq_00000000000000000000000000",
      kind: "end",
      agent_type: "",
      directory: "",
      session_id: "tsess_00000000000000000000000000",
      tmux_name: "ro-abcd",
      state: "pending",
      reason: "",
      detail: "",
      at: "2026-11-01T10:00:00Z",
      requested_by: "home",
      end_reason: "it has finished",
    };
    const { seen, client } = recording(202, { request });
    await expect(client.allowTerminalRequest("treq_a/b")).resolves.toEqual(request);
    await client.denyTerminalRequest("treq_x");
    expect(seen.map((s) => [s.method, s.url])).toEqual([
      ["POST", "/api/v1/terminal-requests/treq_a%2Fb/allow"],
      ["POST", "/api/v1/terminal-requests/treq_x/deny"],
    ]);
  });

  it("starts the Home tab with role home", async () => {
    const { seen, client } = recording(202, { request: {} });
    await client.startTerminal("worker_x", { agent_type: "claude-code", role: "home" });
    expect(seen.map((s) => [s.url, s.body])).toEqual([
      ["/api/v1/workers/worker_x/terminals", '{"agent_type":"claude-code","role":"home"}'],
    ]);
  });

  it("surfaces a refused restart's reason", async () => {
    const { f } = fakeFetch(
      409,
      {
        type: "about:blank",
        title: "Conflict",
        status: 409,
        code: "busy",
        detail: "a run is active",
      },
      "application/problem+json",
    );
    const err = await createApiClient({ baseUrl: "", fetch: f })
      .restartWorker("worker_x")
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).problem?.code).toBe("busy");
    expect((err as ApiError).problem?.detail).toBe("a run is active");
    expect((err as ApiError).retryAfterSeconds).toBeUndefined();
  });

  it("carries a 429's Retry-After in seconds, and ignores one it cannot read", async () => {
    const tooSoon = (retryAfter: string) => {
      const f: typeof fetch = async () =>
        new Response(
          JSON.stringify({ type: "about:blank", title: "x", status: 429, code: "too_soon" }),
          {
            status: 429,
            headers: { "content-type": "application/problem+json", "retry-after": retryAfter },
          },
        );
      return createApiClient({ baseUrl: "", fetch: f })
        .restartWorker("worker_x")
        .then(
          (): ApiError => {
            throw new Error("a 429 resolved");
          },
          (e: unknown) => e as ApiError,
        );
    };
    const err = await tooSoon(" 42 ");
    expect(err.status).toBe(429);
    expect(err.problem?.code).toBe("too_soon");
    expect(err.retryAfterSeconds).toBe(42);
    expect((await tooSoon("Wed, 21 Oct 2026 07:28:00 GMT")).retryAfterSeconds).toBeUndefined();
    expect((await tooSoon("-5")).retryAfterSeconds).toBeUndefined();
  });
});

describe("supervised runs (A9)", () => {
  function recording(status: number, body: unknown, contentType = "application/json") {
    const seen: { url: string; method: string; body: unknown }[] = [];
    const f: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), method: init?.method ?? "GET", body: init?.body });
      return new Response(JSON.stringify(body), {
        status,
        headers: { "content-type": contentType },
      });
    };
    return { seen, client: createApiClient({ baseUrl: "", fetch: f }) };
  }

  const req = {
    worker_id: "worker_x",
    agent_type: "claude-code",
    repo_path: "/srv/repo",
    base_ref: "main",
    task: "fix it",
  };

  it("creates a run with a JSON POST and resolves with it", async () => {
    const run = { id: "arun_x", state: "queued" };
    const { seen, client } = recording(201, run);
    await expect(client.createRun(req)).resolves.toEqual(run);
    expect(seen).toEqual([{ url: "/api/v1/runs", method: "POST", body: JSON.stringify(req) }]);
  });

  it("lists runs with only the filters given, and reads one run", async () => {
    const { seen, client } = recording(200, { runs: [], next_cursor: null });
    await client.listRuns();
    await client.listRuns({ state: "running", workerId: "worker_x", cursor: "arun_a", limit: 20 });
    await client.getRun("arun_a/b");
    expect(seen.map((s) => s.url)).toEqual([
      "/api/v1/runs",
      "/api/v1/runs?state=running&worker_id=worker_x&cursor=arun_a&limit=20",
      "/api/v1/runs/arun_a%2Fb",
    ]);
  });

  it("pages a run's events with a cursor", async () => {
    const page = { events: [], next_cursor: "evt_b", has_more: false };
    const { seen, client } = recording(200, page);
    await expect(client.listRunEvents("arun_a")).resolves.toEqual(page);
    await client.listRunEvents("arun_a", { cursor: "evt_b", limit: 100 });
    expect(seen.map((s) => s.url)).toEqual([
      "/api/v1/runs/arun_a/events",
      "/api/v1/runs/arun_a/events?cursor=evt_b&limit=100",
    ]);
  });

  it("cancels a run and decides an approval with POSTs", async () => {
    const { seen, client } = recording(202, { id: "arun_a", state: "stopping" });
    await client.cancelRun("arun_a");
    await client.decideApproval("appr_a/b", "allow_once");
    expect(seen.map((s) => [s.method, s.url, s.body])).toEqual([
      ["POST", "/api/v1/runs/arun_a/cancel", undefined],
      ["POST", "/api/v1/approvals/appr_a%2Fb", JSON.stringify({ decision: "allow_once" })],
    ]);
  });

  it("lists the pending approvals across runs with a GET", async () => {
    const list = {
      approvals: [
        {
          id: "appr_a",
          execution_id: "exec_a",
          title: "rm -rf build",
          kind: "delete",
          paths: ["build"],
          asked_at: "2026-11-10T09:00:00Z",
          expires_at: "2026-11-10T09:30:00Z",
          outcome: null,
          decided_by: null,
          decided_at: null,
          run_id: "arun_a",
          run_task: "fix it",
        },
      ],
      has_more: false,
    };
    const { seen, client } = recording(200, list);
    await expect(client.listPendingApprovals()).resolves.toEqual(list);
    expect(seen).toEqual([
      { url: "/api/v1/approvals?state=pending", method: "GET", body: undefined },
    ]);
  });

  it("rejects a bad pending-approvals query with the problem's code", async () => {
    const { client } = recording(
      400,
      { code: "bad_request", detail: "state must be pending" },
      "application/problem+json",
    );
    await expect(client.listPendingApprovals()).rejects.toMatchObject({
      status: 400,
      problem: { code: "bad_request" },
    });
  });

  it("reads a run's diff as bytes and text, with its summary headers", async () => {
    const diff = "diff --git a/x b/x\n+caf\u00e9\n";
    const seen: { url: string; accept: string | null }[] = [];
    const f: typeof fetch = async (input, init) => {
      seen.push({ url: String(input), accept: new Headers(init?.headers).get("accept") });
      return new Response(new TextEncoder().encode(diff), {
        status: 200,
        headers: {
          "content-type": "text/x-diff",
          "x-ro-diff-check": "changed",
          "x-ro-diff-truncated": "false",
          "x-ro-diff-base-commit": "abc",
          "x-ro-diff-head-commit": "def",
          "x-ro-diff-sha256": "00ff",
          "x-ro-diff-bytes": "27",
          "x-ro-diff-files-changed": "1",
          "x-ro-diff-lines-added": "1",
          "x-ro-diff-lines-deleted": "0",
        },
      });
    };
    const client = createApiClient({ baseUrl: "", fetch: f });
    const got = await client.getRunDiff("arun_a/b", { allowChanged: true });
    expect(got.text).toBe(diff);
    expect(got.bytes.length).toBe(new TextEncoder().encode(diff).length);
    expect({ ...got, bytes: undefined, text: undefined }).toEqual({
      bytes: undefined,
      text: undefined,
      check: "changed",
      truncated: false,
      baseCommit: "abc",
      headCommit: "def",
      sha256: "00ff",
      size: 27,
      filesChanged: 1,
      linesAdded: 1,
      linesDeleted: 0,
    });
    await client.getRunDiff("arun_a");
    expect(seen).toEqual([
      {
        url: "/api/v1/runs/arun_a%2Fb/diff?allow_changed=true",
        accept: "text/x-diff, application/problem+json",
      },
      { url: "/api/v1/runs/arun_a/diff", accept: "text/x-diff, application/problem+json" },
    ]);
  });

  it("surfaces a changed diff as a problem", async () => {
    const { client } = recording(
      409,
      {
        type: "about:blank",
        title: "Conflict",
        status: 409,
        code: "diff_changed",
        detail: "moved",
      },
      "application/problem+json",
    );
    const err = await client.getRunDiff("arun_a").catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).problem?.code).toBe("diff_changed");
  });

  it("surfaces the problem code of a refused create", async () => {
    const { client } = recording(
      409,
      {
        type: "about:blank",
        title: "Conflict",
        status: 409,
        code: "isolation_unavailable",
        detail: "run `sudo ro-worker setup-run-user` on it",
      },
      "application/problem+json",
    );
    const err = await client.createRun(req).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(409);
    expect((err as ApiError).problem?.code).toBe("isolation_unavailable");
  });
});
