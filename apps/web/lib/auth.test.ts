import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  AuthError,
  checkSetup,
  createJoinCode,
  getMe,
  login,
  logout,
  resolveEntryRoute,
  setup,
} from "./auth";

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
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ needed: true }),
      });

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
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ needed: false }),
      });

      const res = await checkSetup();
      expect(res).toEqual({ needed: false });
    });
  });

  describe("getMe", () => {
    it("returns account when authenticated", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ id: "acct_0192a6b4", email: "alice@example.com" }),
      });

      const me = await getMe();
      expect(me).toEqual({ id: "acct_0192a6b4", email: "alice@example.com" });
    });

    it("returns null on 401 (signed out)", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: false,
        status: 401,
        json: async () => ({ title: "Unauthorized", detail: "not signed in" }),
      });

      const me = await getMe();
      expect(me).toBeNull();
    });

    it("throws AuthError on server failure (500)", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: false,
        status: 500,
        json: async () => ({ title: "Internal Server Error" }),
      });

      await expect(getMe()).rejects.toThrow(AuthError);
    });
  });

  describe("setup", () => {
    it("sends setup credentials and succeeds on 204/200", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: true,
        status: 204,
      });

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
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: false,
        status: 400,
        json: async () => ({ detail: "invalid setup token" }),
      });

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
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: true,
        status: 204,
      });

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
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: false,
        status: 401,
        json: async () => ({ detail: "invalid email or password" }),
      });

      await expect(login({ email: "bad@example.com", password: "wrong" })).rejects.toThrow(
        "invalid email or password",
      );
    });
  });

  describe("logout", () => {
    it("calls POST /api/v1/auth/logout", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: true,
        status: 204,
      });

      await expect(logout()).resolves.toBeUndefined();
      expect(globalThis.fetch).toHaveBeenCalledWith(
        "/api/v1/auth/logout",
        expect.objectContaining({ method: "POST" }),
      );
    });
  });

  describe("createJoinCode", () => {
    it("returns code, expires_at, and command", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({
          code: "K7QM-2XRA",
          expires_at: "2026-10-12T22:30:00Z",
          command: "ro-worker join --server https://example.com --code K7QM-2XRA",
        }),
      });

      const res = await createJoinCode();
      expect(res).toEqual({
        code: "K7QM-2XRA",
        expires_at: "2026-10-12T22:30:00Z",
        command: "ro-worker join --server https://example.com --code K7QM-2XRA",
      });
    });

    it("throws AuthError on 401 (signed out)", async () => {
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: false,
        status: 401,
        json: async () => ({ title: "Unauthorized" }),
      });

      await expect(createJoinCode()).rejects.toThrow(AuthError);
    });
  });

  describe("resolveEntryRoute", () => {
    it("returns '/' if user is logged in", async () => {
      // Mock getMe returning account
      globalThis.fetch = vi.fn().mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ id: "acct_01", email: "user@example.com" }),
      });

      const route = await resolveEntryRoute();
      expect(route).toBe("/");
    });

    it("returns '/setup' if user is signed out and setup is needed", async () => {
      globalThis.fetch = vi
        .fn()
        // getMe -> 401
        .mockResolvedValueOnce({
          ok: false,
          status: 401,
          json: async () => ({ title: "Unauthorized" }),
        })
        // checkSetup -> needed: true
        .mockResolvedValueOnce({
          ok: true,
          status: 200,
          json: async () => ({ needed: true }),
        });

      const route = await resolveEntryRoute();
      expect(route).toBe("/setup");
    });

    it("returns '/login' if user is signed out and setup is complete", async () => {
      globalThis.fetch = vi
        .fn()
        // getMe -> 401
        .mockResolvedValueOnce({
          ok: false,
          status: 401,
          json: async () => ({ title: "Unauthorized" }),
        })
        // checkSetup -> needed: false
        .mockResolvedValueOnce({
          ok: true,
          status: 200,
          json: async () => ({ needed: false }),
        });

      const route = await resolveEntryRoute();
      expect(route).toBe("/login");
    });
  });
});
