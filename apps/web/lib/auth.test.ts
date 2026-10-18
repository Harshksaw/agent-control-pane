import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  approveConnect,
  AuthError,
  checkSetup,
  createJoinCode,
  denyConnect,
  getConnectRequest,
  getMe,
  login,
  logout,
  resolveEntryRoute,
  setup,
  signup,
} from "./auth";

// A real Response, with problem+json for errors as the control plane sends.
function respond(status: number, body?: unknown): Response {
  const type = status >= 400 ? "application/problem+json" : "application/json";
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { "content-type": type },
  });
}

describe("auth client (lib/auth.ts)", () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    vi.restoreAllMocks();
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  describe("checkSetup", () => {
    it("returns needed=true when setup is needed", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce(respond(200, { needed: true }));

      const res = await checkSetup();
      expect(res).toEqual({ needed: true });
      expect(globalThis.fetch).toHaveBeenCalledWith(
        "/api/v1/auth/setup",
        expect.objectContaining({
          method: "GET",
        }),
      );
    });

    it("returns needed=false when setup is complete", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce(respond(200, { needed: false }));

      const res = await checkSetup();
      expect(res).toEqual({ needed: false });
    });
  });

  describe("getMe", () => {
    it("returns account when authenticated", async () => {
      globalThis.fetch = vi
        .fn()
        .mockResolvedValueOnce(respond(200, { id: "acct_0192a6b4", email: "alice@example.com" }));

      const me = await getMe();
      expect(me).toEqual({ id: "acct_0192a6b4", email: "alice@example.com" });
    });

    it("returns null on 401 (signed out)", async () => {
      globalThis.fetch = vi
        .fn()
        .mockResolvedValueOnce(respond(401, { title: "Unauthorized", detail: "not signed in" }));

      const me = await getMe();
      expect(me).toBeNull();
    });

    it("throws AuthError on server failure (500)", async () => {
      globalThis.fetch = vi
        .fn()
        .mockResolvedValueOnce(respond(500, { title: "Internal Server Error" }));

      await expect(getMe()).rejects.toThrow(AuthError);
    });
  });

  describe("setup", () => {
    it("sends setup credentials and succeeds", async () => {
      globalThis.fetch = vi
        .fn()
        .mockResolvedValueOnce(respond(200, { id: "acct_01", email: "admin@example.com" }));

      await expect(
        setup({
          setupToken: "7Q4M-XYZ",
          email: "admin@example.com",
          password: "correct-horse-battery-staple",
        }),
      ).resolves.toBeUndefined();

      expect(globalThis.fetch).toHaveBeenCalledWith(
        "/api/v1/auth/setup",
        expect.objectContaining({
          method: "POST",
          headers: expect.objectContaining({ "Content-Type": "application/json" }),
          body: JSON.stringify({
            setup_token: "7Q4M-XYZ",
            email: "admin@example.com",
            password: "correct-horse-battery-staple",
          }),
        }),
      );
    });

    it("throws AuthError on invalid token", async () => {
      globalThis.fetch = vi
        .fn()
        .mockResolvedValueOnce(respond(400, { detail: "invalid setup token" }));

      await expect(
        setup({
          setupToken: "wrong",
          email: "admin@example.com",
          password: "password123456",
        }),
      ).rejects.toThrow("invalid setup token");
    });
  });

  describe("login", () => {
    it("sends email and password", async () => {
      globalThis.fetch = vi
        .fn()
        .mockResolvedValueOnce(respond(200, { id: "acct_01", email: "user@example.com" }));

      await expect(
        login({ email: "user@example.com", password: "secure-password-123" }),
      ).resolves.toBeUndefined();

      expect(globalThis.fetch).toHaveBeenCalledWith(
        "/api/v1/auth/login",
        expect.objectContaining({
          method: "POST",
          body: JSON.stringify({ email: "user@example.com", password: "secure-password-123" }),
        }),
      );
    });

    it("throws friendly error on 401 unauthorized", async () => {
      globalThis.fetch = vi
        .fn()
        .mockResolvedValueOnce(respond(401, { detail: "invalid email or password" }));

      await expect(login({ email: "bad@example.com", password: "wrong" })).rejects.toThrow(
        "invalid email or password",
      );
    });
  });

  describe("logout", () => {
    it("treats an already signed-out session as done", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce(respond(401, { title: "Unauthorized" }));
      await expect(logout()).resolves.toBeUndefined();
    });

    it("calls POST /api/v1/auth/logout", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce(respond(204));

      await expect(logout()).resolves.toBeUndefined();
      expect(globalThis.fetch).toHaveBeenCalledWith(
        "/api/v1/auth/logout",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  describe("createJoinCode", () => {
    it("returns code, expires_at, and command", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce(
        respond(200, {
          code: "K7QM-2XRA",
          expires_at: "2026-10-12T22:30:00Z",
          command: "ro-worker join --server https://example.com --code K7QM-2XRA",
        }),
      );

      const res = await createJoinCode();
      expect(res).toEqual({
        code: "K7QM-2XRA",
        expires_at: "2026-10-12T22:30:00Z",
        command: "ro-worker join --server https://example.com --code K7QM-2XRA",
      });
    });

    it("throws AuthError on 401 (signed out)", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce(respond(401, { title: "Unauthorized" }));

      await expect(createJoinCode()).rejects.toThrow(AuthError);
    });
  });

  describe("resolveEntryRoute", () => {
    it("returns '/' if user is logged in", async () => {
      // Mock getMe returning account
      globalThis.fetch = vi
        .fn()
        .mockResolvedValueOnce(respond(200, { id: "acct_01", email: "user@example.com" }));

      const route = await resolveEntryRoute();
      expect(route).toBe("/");
    });

    it("returns '/setup' if user is signed out and setup is needed", async () => {
      globalThis.fetch = vi
        .fn()
        // getMe -> 401
        .mockResolvedValueOnce(respond(401, { title: "Unauthorized" }))
        // checkSetup -> needed: true
        .mockResolvedValueOnce(respond(200, { needed: true }));

      const route = await resolveEntryRoute();
      expect(route).toBe("/setup");
    });

    it("returns '/login' if user is signed out and setup is complete", async () => {
      globalThis.fetch = vi
        .fn()
        // getMe -> 401
        .mockResolvedValueOnce(respond(401, { title: "Unauthorized" }))
        // checkSetup -> needed: false
        .mockResolvedValueOnce(respond(200, { needed: false }));

      const route = await resolveEntryRoute();
      expect(route).toBe("/login");
    });
  });
});

describe("connect requests (lib/auth.ts)", () => {
  const originalFetch = globalThis.fetch;

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it("reads a request by its code", async () => {
    const info = { user_code: "K7QM-2XRA", display_name: "laptop", replaces: null };
    globalThis.fetch = vi.fn().mockResolvedValueOnce(respond(200, info));
    await expect(getConnectRequest("K7QM-2XRA")).resolves.toEqual(info);
    expect(globalThis.fetch).toHaveBeenCalledWith(
      "/api/v1/connect-requests/K7QM-2XRA",
      expect.objectContaining({ method: "GET" }),
    );
  });

  it("turns a 404 into an AuthError carrying the server's detail", async () => {
    const detail = "connect request is unknown, expired or already decided";
    globalThis.fetch = vi.fn().mockResolvedValueOnce(respond(404, { title: "Not Found", detail }));
    await expect(getConnectRequest("ZZZZ-ZZZZ")).rejects.toMatchObject({
      name: "AuthError",
      status: 404,
      message: detail,
    });
  });

  it("approves and denies with POSTs", async () => {
    globalThis.fetch = vi
      .fn()
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    await approveConnect("K7QM-2XRA");
    await denyConnect("K7QM-2XRA");
    expect(globalThis.fetch).toHaveBeenNthCalledWith(
      1,
      "/api/v1/connect-requests/K7QM-2XRA/approve",
      expect.objectContaining({ method: "POST" }),
    );
    expect(globalThis.fetch).toHaveBeenNthCalledWith(
      2,
      "/api/v1/connect-requests/K7QM-2XRA/deny",
      expect.objectContaining({ method: "POST" }),
    );
  });
});

describe("signup (lib/auth.ts)", () => {
  const originalFetch = globalThis.fetch;

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it("posts the email and password", async () => {
    globalThis.fetch = vi
      .fn()
      .mockResolvedValueOnce(respond(200, { id: "acct_1", email: "a@example.com" }));
    await signup({ email: "a@example.com", password: "long enough pw" });
    expect(globalThis.fetch).toHaveBeenCalledWith(
      "/api/v1/auth/signup",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ email: "a@example.com", password: "long enough pw" }),
      }),
    );
  });

  it("explains a taken email", async () => {
    const detail = "an account with this email already exists";
    globalThis.fetch = vi.fn().mockResolvedValueOnce(respond(409, { title: "Conflict", detail }));
    await expect(
      signup({ email: "a@example.com", password: "long enough pw" }),
    ).rejects.toMatchObject({ name: "AuthError", status: 409, message: detail });
  });
});
