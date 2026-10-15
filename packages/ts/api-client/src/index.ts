// The single transport for browser/Node → control-plane calls. UI code calls
// these functions; it never builds URLs or calls fetch itself.
import type { components } from "./schema.gen";

export type SystemStatus = components["schemas"]["SystemStatus"];
export type Worker = components["schemas"]["Worker"];
export type WorkerStatus = components["schemas"]["WorkerStatus"];
export type TerminalSession = components["schemas"]["TerminalSession"];
export type TerminalSessionStatus = components["schemas"]["TerminalSessionStatus"];
export type Problem = components["schemas"]["Problem"];
export type Account = components["schemas"]["Account"];
export type JoinCode = components["schemas"]["JoinCode"];
export type SetupState = { needed: boolean };
export type LoginRequest = { email: string; password: string };
export type SetupRequest = { setup_token: string; email: string; password: string };

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly problem: Problem | undefined,
    message: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

export interface ClientOptions {
  /** Control plane base URL. Empty string means same origin. */
  baseUrl: string;
  fetch?: typeof globalThis.fetch;
}

export interface ApiClient {
  getSystemStatus(init?: RequestInit): Promise<SystemStatus>;
  listWorkers(init?: RequestInit): Promise<Worker[]>;
  getWorker(id: string, init?: RequestInit): Promise<Worker>;
  /** A worker's terminal sessions, live and ended, newest first. */
  listWorkerSessions(workerId: string, init?: RequestInit): Promise<TerminalSession[]>;
  /** Whether first-run setup is still open. Needs no session. */
  getSetup(init?: RequestInit): Promise<SetupState>;
  /** Creates the first account and signs in; the server sets the session cookie. */
  setup(req: SetupRequest, init?: RequestInit): Promise<Account>;
  /** Signs in; the server sets the session cookie. A wrong email or password is ApiError 401. */
  login(req: LoginRequest, init?: RequestInit): Promise<Account>;
  /** Signs out and clears the session cookie. */
  logout(init?: RequestInit): Promise<void>;
  /** The signed-in account. ApiError 401 means signed out. */
  getMe(init?: RequestInit): Promise<Account>;
  /** A one-time code, valid 15 minutes, and the command that joins a new machine with it. */
  createJoinCode(init?: RequestInit): Promise<JoinCode>;
  /** Revokes the worker's credential and disconnects it; it must join again. */
  revokeWorker(id: string, init?: RequestInit): Promise<void>;
}

export function createApiClient({
  baseUrl,
  fetch: f = globalThis.fetch,
}: ClientOptions): ApiClient {
  const base = baseUrl.replace(/\/+$/, "");

  // The session travels in an HttpOnly cookie that the browser sends on its
  // own for same-origin requests; this code never sees or stores it.
  async function send(
    method: string,
    path: string,
    body: unknown,
    init?: RequestInit,
  ): Promise<Response> {
    const headers: Record<string, string> = { Accept: "application/json" };
    if (body !== undefined) headers["Content-Type"] = "application/json";
    const res = await f(`${base}${path}`, {
      ...init,
      method,
      headers: { ...headers, ...init?.headers },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    if (!res.ok) {
      let problem: Problem | undefined;
      if (res.headers.get("content-type")?.includes("application/problem+json")) {
        problem = (await res.json()) as Problem;
      }
      throw new ApiError(res.status, problem, `${method} ${path}: HTTP ${res.status}`);
    }
    return res;
  }

  async function get<T>(path: string, init?: RequestInit): Promise<T> {
    return (await (await send("GET", path, undefined, init)).json()) as T;
  }

  async function post<T>(path: string, body: unknown, init?: RequestInit): Promise<T> {
    return (await (await send("POST", path, body, init)).json()) as T;
  }

  return {
    getSystemStatus: (init) => get<SystemStatus>("/api/v1/system/status", init),
    listWorkers: async (init) =>
      (await get<{ workers: Worker[] }>("/api/v1/workers", init)).workers,
    getWorker: (id, init) => get<Worker>(`/api/v1/workers/${encodeURIComponent(id)}`, init),
    listWorkerSessions: async (workerId, init) =>
      (
        await get<{ sessions: TerminalSession[] }>(
          `/api/v1/workers/${encodeURIComponent(workerId)}/sessions`,
          init,
        )
      ).sessions,
    getSetup: (init) => get<SetupState>("/api/v1/auth/setup", init),
    setup: (req, init) => post<Account>("/api/v1/auth/setup", req, init),
    login: (req, init) => post<Account>("/api/v1/auth/login", req, init),
    logout: async (init) => {
      await send("POST", "/api/v1/auth/logout", undefined, init);
    },
    getMe: (init) => get<Account>("/api/v1/auth/me", init),
    createJoinCode: (init) => post<JoinCode>("/api/v1/join-codes", undefined, init),
    revokeWorker: async (id, init) => {
      await send("POST", `/api/v1/workers/${encodeURIComponent(id)}/revoke`, undefined, init);
    },
  };
}
