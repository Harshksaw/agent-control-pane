/**
 * Auth client for the Next.js web application.
 *
 * Uses plain fetch against /api/v1/auth/* and /api/v1/join-codes proxied by Next.js.
 * Cookies (ro_session) are managed by the browser with HttpOnly and SameSite=Lax.
 */

export interface Account {
  id: string;
  email: string;
}

export interface SetupStatus {
  needed: boolean;
}

export interface JoinCodeResponse {
  code: string;
  expires_at: string;
  command: string;
}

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

async function parseError(res: Response): Promise<AuthError> {
  let detail: string | undefined;
  try {
    const data = (await res.json()) as { title?: string; detail?: string };
    detail = data.detail || data.title;
  } catch {
    // Non-JSON response
  }
  const message = detail || `Request failed with status ${res.status}`;
  return new AuthError(message, res.status, detail);
}

/** Check if initial first-run setup is required. */
export async function checkSetup(init?: RequestInit): Promise<SetupStatus> {
  const res = await fetch("/api/v1/auth/setup", {
    method: "GET",
    credentials: "same-origin",
    ...init,
  });
  if (!res.ok) {
    throw await parseError(res);
  }
  return (await res.json()) as SetupStatus;
}

/** Fetch currently authenticated account. Returns null if 401 (signed out). */
export async function getMe(init?: RequestInit): Promise<Account | null> {
  const res = await fetch("/api/v1/auth/me", {
    method: "GET",
    credentials: "same-origin",
    ...init,
  });
  if (res.status === 401) {
    return null;
  }
  if (!res.ok) {
    throw await parseError(res);
  }
  return (await res.json()) as Account;
}

/** Complete first-run setup by claiming the initial account. */
export async function setup(
  params: { setupToken: string; email: string; password: string },
  init?: RequestInit,
): Promise<void> {
  const res = await fetch("/api/v1/auth/setup", {
    method: "POST",
    credentials: "same-origin",
    headers: {
      "Content-Type": "application/json",
      ...init?.headers,
    },
    body: JSON.stringify({
      setup_token: params.setupToken,
      email: params.email,
      password: params.password,
    }),
    ...init,
  });
  if (!res.ok) {
    throw await parseError(res);
  }
}

/** Authenticate using email and password. Sets the ro_session cookie. */
export async function login(
  params: { email: string; password: string },
  init?: RequestInit,
): Promise<void> {
  const res = await fetch("/api/v1/auth/login", {
    method: "POST",
    credentials: "same-origin",
    headers: {
      "Content-Type": "application/json",
      ...init?.headers,
    },
    body: JSON.stringify({
      email: params.email,
      password: params.password,
    }),
    ...init,
  });
  if (!res.ok) {
    throw await parseError(res);
  }
}

/** Revoke the current login session and clear the session cookie. */
export async function logout(init?: RequestInit): Promise<void> {
  const res = await fetch("/api/v1/auth/logout", {
    method: "POST",
    credentials: "same-origin",
    ...init,
  });
  if (!res.ok && res.status !== 401) {
    throw await parseError(res);
  }
}

/** Generate a single-use join code to enroll a new worker machine. */
export async function createJoinCode(init?: RequestInit): Promise<JoinCodeResponse> {
  const res = await fetch("/api/v1/join-codes", {
    method: "POST",
    credentials: "same-origin",
    headers: {
      "Content-Type": "application/json",
      ...init?.headers,
    },
    ...init,
  });
  if (!res.ok) {
    throw await parseError(res);
  }
  return (await res.json()) as JoinCodeResponse;
}

/**
 * Determine where an incoming user should be directed:
 * - "/" if authenticated
 * - "/setup" if signed out and first-run setup is required
 * - "/login" if signed out and setup is already completed
 */
export async function resolveEntryRoute(): Promise<"/setup" | "/login" | "/"> {
  const me = await getMe().catch(() => null);
  if (me !== null) {
    return "/";
  }
  const setupStatus = await checkSetup().catch(() => ({ needed: false }));
  if (setupStatus.needed) {
    return "/setup";
  }
  return "/login";
}
