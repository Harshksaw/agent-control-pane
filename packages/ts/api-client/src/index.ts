// The single transport for browser/Node → control-plane calls. UI code calls
// these functions; it never builds URLs or calls fetch itself.
import type { components } from "./schema.gen";

export type SystemStatus = components["schemas"]["SystemStatus"];
export type Worker = components["schemas"]["Worker"];
export type WorkerStatus = components["schemas"]["WorkerStatus"];
export type TerminalSession = components["schemas"]["TerminalSession"];
export type TerminalSessionStatus = components["schemas"]["TerminalSessionStatus"];
export type Problem = components["schemas"]["Problem"];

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
}

export function createApiClient({
  baseUrl,
  fetch: f = globalThis.fetch,
}: ClientOptions): ApiClient {
  const base = baseUrl.replace(/\/+$/, "");

  async function get<T>(path: string, init?: RequestInit): Promise<T> {
    const res = await f(`${base}${path}`, {
      ...init,
      method: "GET",
      headers: { Accept: "application/json", ...init?.headers },
    });
    if (!res.ok) {
      let problem: Problem | undefined;
      if (res.headers.get("content-type")?.includes("application/problem+json")) {
        problem = (await res.json()) as Problem;
      }
      throw new ApiError(res.status, problem, `GET ${path}: HTTP ${res.status}`);
    }
    return (await res.json()) as T;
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
  };
}
