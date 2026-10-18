/**
 * Sign-in for the dashboard, on top of @ro/api-client (lib/api.ts).
 *
 * The session lives in the HttpOnly ro_session cookie, which the browser
 * sends on its own for same-origin requests; this code never sees it.
 */
import { type Account, ApiError, type ConnectRequest, type SetupState } from "@ro/api-client";

import { api } from "./api";

export type { Account, ConnectRequest };
export type SetupStatus = SetupState;

export interface JoinCodeResponse {
  code: string;
  expires_at: string;
  command: string;
}

/** A refused request, with the server's explanation as the message. */
export class AuthError extends Error {
  constructor(
    message: string,
    public readonly status?: number,
    public readonly detail?: string,
  ) {
    super(message);
    this.name = "AuthError";
  }
}

function toAuthError(err: unknown): unknown {
  if (!(err instanceof ApiError)) return err;
  const detail = err.problem?.detail || err.problem?.title;
  return new AuthError(detail || `Request failed with status ${err.status}`, err.status, detail);
}

async function call<T>(p: Promise<T>): Promise<T> {
  try {
    return await p;
  } catch (err) {
    throw toAuthError(err);
  }
}

/** Whether first-run setup is still open. */
export function checkSetup(init?: RequestInit): Promise<SetupStatus> {
  return call(api.getSetup(init));
}

/** The signed-in account, or null when signed out (401). */
export async function getMe(init?: RequestInit): Promise<Account | null> {
  try {
    return await api.getMe(init);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) return null;
    throw toAuthError(err);
  }
}

/** Creates the first account with the setup token and signs in. */
export async function setup(
  params: { setupToken: string; email: string; password: string },
  init?: RequestInit,
): Promise<void> {
  await call(
    api.setup(
      { setup_token: params.setupToken, email: params.email, password: params.password },
      init,
    ),
  );
}

/**
 * Creates an account and signs in, when sign-up is open (D-029). The server
 * sets the session cookie. 409: the email has an account; 403: sign-up is
 * closed; 429: too many from this address.
 */
export async function signup(
  params: { email: string; password: string },
  init?: RequestInit,
): Promise<void> {
  await call(api.signup(params, init));
}

/** Signs in; the server sets the session cookie. */
export async function login(
  params: { email: string; password: string },
  init?: RequestInit,
): Promise<void> {
  await call(api.login(params, init));
}

/** Signs out. Already signed out (401) counts as done. */
export async function logout(init?: RequestInit): Promise<void> {
  try {
    await api.logout(init);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) return;
    throw toAuthError(err);
  }
}

/**
 * A one-time code, and the command that joins a new machine with it.
 * POST /api/v1/join-codes and the client's createJoinCode arrive with auth
 * Task 7 (#27); until that merges this calls the route directly.
 */
export async function createJoinCode(init?: RequestInit): Promise<JoinCodeResponse> {
  const res = await globalThis.fetch("/api/v1/join-codes", {
    ...init,
    method: "POST",
    headers: { Accept: "application/json", ...init?.headers },
  });
  if (!res.ok) {
    let detail: string | undefined;
    if (res.headers.get("content-type")?.includes("application/problem+json")) {
      const p = (await res.json()) as { title?: string; detail?: string };
      detail = p.detail || p.title;
    }
    throw new AuthError(detail || `Request failed with status ${res.status}`, res.status, detail);
  }
  return (await res.json()) as JoinCodeResponse;
}

/**
 * Where a visitor belongs: "/" when signed in, else "/setup" while first-run
 * setup is open, else "/login".
 */
export async function resolveEntryRoute(): Promise<"/setup" | "/login" | "/"> {
  const me = await getMe().catch(() => null);
  if (me !== null) return "/";
  const s = await checkSetup().catch(() => ({ needed: false }));
  return s.needed ? "/setup" : "/login";
}

/**
 * A machine waiting to be connected (D-029), by the code its terminal shows.
 * A 404 means the code is unknown, expired (15 minutes) or already decided.
 */
export function getConnectRequest(code: string, init?: RequestInit): Promise<ConnectRequest> {
  return call(api.getConnectRequest(code, init));
}

/** Connects the waiting machine to the signed-in account. */
export function approveConnect(code: string, init?: RequestInit): Promise<void> {
  return call(api.approveConnect(code, init));
}

/** Refuses the waiting machine; its install command stops. */
export function denyConnect(code: string, init?: RequestInit): Promise<void> {
  return call(api.denyConnect(code, init));
}
