// The single transport for browser/Node → control-plane calls. UI code calls
// these functions; it never builds URLs or calls fetch itself.
import type { components } from "./schema.gen";

export type SystemStatus = components["schemas"]["SystemStatus"];
export type Worker = components["schemas"]["Worker"];
export type WorkerStatus = components["schemas"]["WorkerStatus"];
export type WorkerIcon = components["schemas"]["WorkerIcon"];
export type WorkerIconGlyph = components["schemas"]["WorkerIconGlyph"];
export type WorkerIconColor = components["schemas"]["WorkerIconColor"];
export type WorkerTag = components["schemas"]["WorkerTag"];
/** A field left out is unchanged; null clears it (D-032, D-034). */
export type WorkerUpdate = components["schemas"]["WorkerUpdate"];
/** The tab and panel the owner last selected on a worker's page (D-078). */
export type WorkerView = components["schemas"]["WorkerView"];
export type WorkerPanel = NonNullable<WorkerView["panel"]>;
export type TerminalSession = components["schemas"]["TerminalSession"];
export type TerminalSessionStatus = components["schemas"]["TerminalSessionStatus"];
export type Problem = components["schemas"]["Problem"];
/** A request to start or end an agent: pending, or refused by the worker (D-035). */
export type TerminalRequest = components["schemas"]["TerminalRequest"];
/** A new agent in a new tab: which agent, in which folder. */
export type TerminalStart = components["schemas"]["TerminalStart"];
/** Change, restart or start again a tab's agent; directory omitted keeps the folder. */
export type TerminalRestart = components["schemas"]["TerminalRestart"];
/** The folders a worker offers for new agents. */
export type Projects = components["schemas"]["Projects"];
/** One folder's entries on a worker, for the file browser (D-047). */
export type DirectoryListing = components["schemas"]["DirectoryListing"];
/**
 * The repository holding a listed folder. Without has_upstream, ahead and
 * behind are 0 and mean nothing: it is not "in sync".
 */
export type GitInfo = components["schemas"]["GitInfo"];
/**
 * One name in a folder; path is null when invalid_name (the real name is not
 * valid UTF-8 or holds a control character).
 */
export type FileEntry = components["schemas"]["FileEntry"];
/** The start of one file, as text (null when binary). */
export type FileContent = components["schemas"]["FileContent"];
/**
 * A file the worker stored in a project's .ro-context/ folder (D-069). sha256
 * is of the bytes sent: nothing read the file back.
 */
export type ContextFile = components["schemas"]["ContextFile"];
/** Which file, in which project folder, for the context slot's routes (D-069). */
export type ContextFileTarget = {
  directory: string;
  name: string;
  /** The owner confirmed adding a file with a sensitive name. */
  allowSensitive?: boolean;
};
/**
 * Where a worker stands on updating (D-056), as the worker reported it.
 * state is unknown for a worker that has not reported or predates update
 * control (supported false).
 */
export type UpdateInfo = components["schemas"]["UpdateInfo"];
export type UsageReaderInfo = components["schemas"]["UsageReaderInfo"];
export type UpdateState = UpdateInfo["state"];
/** The auto-update switch's body (D-057). */
export type AutoUpdateSetting = components["schemas"]["AutoUpdateSetting"];
/** A restart the worker accepted (D-057). */
export type RestartAccepted = components["schemas"]["RestartAccepted"];
/** What End all agents sent, and the tabs it skipped (D-057). */
export type EndAllResult = components["schemas"]["EndAllResult"];
/**
 * A worker's latest AI usage report (D-053): numbers only, read by CodeBurn
 * where it is installed. null on Worker.usage until the worker reports.
 */
export type WorkerUsage = components["schemas"]["WorkerUsage"];
export type AgentUsageToday = components["schemas"]["AgentUsageToday"];
/**
 * What a worker's live connection offers for supervised runs (A9): null on
 * Worker.supervised_runs while it is offline. Without run_user, a real
 * agent needs `sudo ro-worker setup-run-user` on the worker first.
 */
export type WorkerRuns = components["schemas"]["WorkerRuns"];
/** A supervised run: what the owner asked for, with its one execution. */
export type Run = components["schemas"]["Run"];
export type RunState = components["schemas"]["RunState"];
export type RunOutcome = components["schemas"]["RunOutcome"];
export type StopReason = components["schemas"]["StopReason"];
/** The run's isolation and its label (D-049): boundary false is "not a sandbox". */
export type RunIsolation = components["schemas"]["RunIsolation"];
export type Execution = components["schemas"]["Execution"];
/** How many approvals a run asked for, and how many still wait for a person. */
export type ApprovalCounts = components["schemas"]["ApprovalCounts"];
/** What an ended execution's branch changed, recorded when it ended. */
export type DiffSummary = components["schemas"]["DiffSummary"];
/** A file the diff summary lists as left out (over 64 MiB), with its size. */
export type OmittedFile = components["schemas"]["OmittedFile"];
export type ExecutionState = components["schemas"]["ExecutionState"];
export type ApprovalRequest = components["schemas"]["ApprovalRequest"];
/** A pending approval request with its run's id and task, for the inbox across runs. */
export type PendingApproval = components["schemas"]["PendingApproval"];
/** The pending approvals, oldest first, at most 200; has_more when there are others. */
export type PendingApprovalList = components["schemas"]["PendingApprovalList"];
/** A new run on a worker the owner names. */
export type CreateRun = components["schemas"]["CreateRun"];
/** One event of a run's timeline; kind gap carries gap, kind unknown an event of a newer kind. */
export type RunEvent = components["schemas"]["RunEvent"];
export type RunEventKind = components["schemas"]["RunEventKind"];
/** One page of runs, newest first; next_cursor null on the last. */
export type RunList = components["schemas"]["RunList"];
/** One page of a timeline; next_cursor is where to continue, also while the run goes on. */
export type RunEventPage = components["schemas"]["RunEventPage"];
export type ApprovalChoice = components["schemas"]["ApprovalDecision"]["decision"];
/**
 * How a run's diff compares with the summary the run recorded when it ended
 * (A10): changed only with allowChanged, unrecorded when there was nothing to
 * compare with.
 */
export type RunDiffCheck = "matches" | "changed" | "unrecorded";
/**
 * A run's diff, pulled from its worker and never stored (A10). bytes are the
 * unified diff exactly as git wrote it (any bytes, not necessarily UTF-8);
 * text decodes them for display, e.g. react-diff-view's parseDiff. The other
 * fields describe the whole diff, even when truncated (cut at 20 MiB after
 * its last whole file).
 */
export type RunDiff = {
  bytes: Uint8Array;
  text: string;
  check: RunDiffCheck;
  truncated: boolean;
  baseCommit: string;
  headCommit: string;
  sha256: string;
  size: number;
  filesChanged: number;
  linesAdded: number;
  linesDeleted: number;
};
/** A recorded decision; delivered false: the worker was not reached. */
export type ApprovalDecisionAccepted = components["schemas"]["ApprovalDecisionAccepted"];
export type ListRunsQuery = {
  state?: RunState;
  workerId?: string;
  cursor?: string;
  limit?: number;
};
export type Account = components["schemas"]["Account"];
export type JoinCode = components["schemas"]["JoinCode"];
/** needed: first-run setup is open. signup: anyone may sign up (RO_SIGNUP=open). */
export type SetupState = { needed: boolean; signup: boolean };
export type LoginRequest = { email: string; password: string };
export type SignupRequest = { email: string; password: string };
/** A machine waiting for approval in the browser (D-029). */
export type ConnectRequest = components["schemas"]["ConnectInfo"];
export type SetupRequest = { setup_token: string; email: string; password: string };

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly problem: Problem | undefined,
    message: string,
    /** The Retry-After header in seconds, when the answer carries one as a number (429s). */
    readonly retryAfterSeconds: number | undefined = undefined,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

/** Retry-After as seconds; undefined when absent or an HTTP date. */
function retryAfter(res: Response): number | undefined {
  const v = res.headers.get("retry-after")?.trim();
  return v && /^\d{1,9}$/.test(v) ? Number(v) : undefined;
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
  /**
   * Removes an offline worker: it leaves the fleet and cannot connect; its
   * history is kept, and it comes back if the machine joins again (D-060).
   * ApiError 409 with problem.code worker_online or executions_unended; 404
   * when unknown or already removed.
   */
  removeWorker(id: string, init?: RequestInit): Promise<void>;
  /** Renames the worker, changes its icon, or sets its tags and notes, and returns it as it is now. */
  updateWorker(id: string, update: WorkerUpdate, init?: RequestInit): Promise<Worker>;
  /** Creates an account and signs in, when sign-up is open. Needs no session. */
  signup(req: SignupRequest, init?: RequestInit): Promise<Account>;
  /** A pending connect request by its user code. ApiError 404 when unknown, expired or decided. */
  getConnectRequest(code: string, init?: RequestInit): Promise<ConnectRequest>;
  /** Connects the request's machine to the signed-in account. */
  approveConnect(code: string, init?: RequestInit): Promise<void>;
  /** Refuses the request's machine. */
  denyConnect(code: string, init?: RequestInit): Promise<void>;
  /**
   * Starts another agent on the worker in a new tab. Resolves once the worker
   * has been asked, not once it has started: the session appears in
   * listWorkerSessions, or a refusal in the worker's terminal_requests.
   * ApiError 409/422 carry problem.code (worker_offline, not_supported, busy,
   * limit_reached, folder_in_use, agent_not_installed, invalid_directory).
   * With role "home" it starts the worker's Home tab (D-046) in its projects
   * root, ignoring directory; a second one is 409 home_exists.
   */
  startTerminal(workerId: string, req: TerminalStart, init?: RequestInit): Promise<TerminalRequest>;
  /** Changes, restarts or starts again a tab's agent; the conversation ends, the files stay. */
  restartTerminal(
    sessionId: string,
    req: TerminalRestart,
    init?: RequestInit,
  ): Promise<TerminalRequest>;
  /** Ends a live agent. Its files stay. */
  endTerminal(sessionId: string, init?: RequestInit): Promise<TerminalRequest>;
  /**
   * Names a tab, live or ended (D-078), and returns the session as it is
   * now; null or "" clears it. ApiError 400 with problem.code invalid_title
   * past 60 characters or with control characters.
   */
  renameTerminal(
    sessionId: string,
    title: string | null,
    init?: RequestInit,
  ): Promise<TerminalSession>;
  /** Remembers the tab and panel last selected on the worker's page, for every device (D-078). */
  setWorkerView(workerId: string, view: WorkerView, init?: RequestInit): Promise<void>;
  /**
   * One folder's entries on the worker (D-047); no path lists its projects
   * root. Read-only, relayed, never stored. ApiError carries problem.code:
   * not_found, worker_offline, not_supported, busy, invalid_path,
   * outside_root, not_a_directory, invalid_name, permission_denied,
   * worker_error, files_stuck (503: the worker's reads are blocked in its
   * file system; it needs a restart if they do not end), worker_timeout.
   */
  listFiles(workerId: string, path?: string, init?: RequestInit): Promise<DirectoryListing>;
  /**
   * The start of one file (at most 512 KiB) as text. A sensitive name
   * (.env, keys) is ApiError 409 confirm_sensitive unless allowSensitive,
   * which the owner must confirm first. Other problem codes as listFiles,
   * with not_a_file for anything but a regular file.
   */
  readFile(
    workerId: string,
    path: string,
    options?: { allowSensitive?: boolean },
    init?: RequestInit,
  ): Promise<FileContent>;
  /**
   * The URL to POST a file to, for a project's context slot (D-069). The caller
   * sends it with XMLHttpRequest, since fetch reports no upload progress: the
   * File itself as the body, and a 201 is a ContextFile. A problem's code is one
   * of not_found, worker_offline, not_supported, busy, confirm_sensitive
   * (allowSensitive, which the owner must confirm first), slot_full,
   * length_required, too_large, invalid_path, outside_root, not_a_directory,
   * invalid_name, permission_denied, incomplete_body, worker_error, no_space, or
   * worker_timeout: the file may have been stored, so list the folder rather
   * than offer a plain retry, which would make a second copy. A refused large
   * upload may arrive as a closed connection rather than a status.
   */
  contextUploadUrl(workerId: string, target: ContextFileTarget): string;
  /**
   * Removes a file from a project's context slot. ApiError carries problem.code
   * as contextUploadUrl says, for those that apply.
   */
  removeContextFile(
    workerId: string,
    target: Omit<ContextFileTarget, "allowSensitive">,
    init?: RequestInit,
  ): Promise<void>;
  /**
   * Asks the worker to look for an update now and resolves with its own
   * answer (D-056). It installs only if its auto-update is on. ApiError
   * carries problem.code: not_found, worker_offline, not_supported (a worker
   * older than update control), busy (a request is already waiting),
   * worker_busy (503), worker_timeout (504).
   */
  checkWorkerUpdate(workerId: string, init?: RequestInit): Promise<UpdateInfo>;
  /**
   * As checkWorkerUpdate, and the worker installs a newer offered release
   * even with auto-update off: the owner's consent for this one update. A
   * run in progress, a downgrade, a development build and a release that
   * failed there before still hold it back; the answer's state says which.
   */
  installWorkerUpdate(workerId: string, init?: RequestInit): Promise<UpdateInfo>;
  /**
   * Turns the worker's own auto-update on or off and resolves with its new
   * update status (D-057). Turning it on also makes the worker look at the
   * offered release. ApiError carries problem.code as checkWorkerUpdate, and
   * locked (409: RO_AUTO_UPDATE=off on the machine; nothing changed),
   * not_supported (an older worker; update it first; see
   * UpdateInfo.can_set_auto_update), not_saved (502: the worker could not
   * save the setting).
   */
  setWorkerAutoUpdate(workerId: string, enabled: boolean, init?: RequestInit): Promise<UpdateInfo>;
  /**
   * Asks the worker to restart and resolves with the request id once it has
   * accepted (D-057). Its agents keep running; it is back when its
   * last_connected_at moves on. ApiError carries problem.code: busy (409:
   * the worker refused; problem.detail is its reason, such as "a run is
   * active"), too_soon (429: restarted less than a minute ago;
   * ApiError.retryAfterSeconds says how long to wait),
   * worker_offline, not_supported (see UpdateInfo.can_restart),
   * worker_timeout (504).
   */
  restartWorker(workerId: string, init?: RequestInit): Promise<string>;
  /**
   * Asks the worker to install CodeBurn, which adds Claude Code's plan
   * windows (D-089). Resolves with the request id once the worker has
   * started; the end shows in the worker's usage_reader.state. ApiError
   * carries problem.code: refused (409: problem.detail is the worker's
   * reason, such as npm missing or the version already there),
   * worker_offline, not_supported (usage_reader is null), worker_busy
   * (503), worker_timeout (504).
   */
  installUsageReader(workerId: string, init?: RequestInit): Promise<string>;
  /**
   * Ends every agent on the worker, the main one included (D-057). Resolves
   * once each end is sent, with the requests and the tabs skipped (busy: a
   * request for the tab is still pending). ApiError 409 worker_offline sends
   * nothing.
   */
  endAllTerminals(workerId: string, init?: RequestInit): Promise<EndAllResult>;
  /**
   * Allows the Home agent's request to end an agent (D-046), one in the
   * worker's terminal_requests with state awaiting_owner. Resolves once the
   * end is sent, with the request, now pending. ApiError 409 not_awaiting:
   * it was answered, expired after 5 minutes, or its agent ended first.
   */
  allowTerminalRequest(requestId: string, init?: RequestInit): Promise<TerminalRequest>;
  /** Keeps the agent instead; resolves with the request, now denied. */
  denyTerminalRequest(requestId: string, init?: RequestInit): Promise<TerminalRequest>;
  /**
   * Starts a supervised run on the worker named in req and resolves with it,
   * queued: dispatched, not yet started. Not idempotent: a retry makes a
   * second run. ApiError carries problem.code: not_found (404: no such
   * worker), worker_offline, not_supported (the worker does not take
   * supervised runs: RO_MANAGED_RUNS=on), isolation_unavailable (409: a real
   * agent on a worker without its run user; problem.detail says to run
   * `sudo ro-worker setup-run-user`), invalid_run (422), bad_request.
   */
  createRun(req: CreateRun, init?: RequestInit): Promise<Run>;
  /**
   * One page of the account's runs, newest first, without approvals. Pass
   * the page's next_cursor as query.cursor for the next. ApiError 400
   * invalid_cursor for a cursor that is no run of the caller's.
   */
  listRuns(query?: ListRunsQuery, init?: RequestInit): Promise<RunList>;
  /** One run, with its execution and approvals. ApiError 404 not_found. */
  getRun(id: string, init?: RequestInit): Promise<Run>;
  /**
   * One page of the run's timeline, oldest first, after cursor (from the
   * start without one). next_cursor is where to continue, also on the last
   * page, so a page following a live run keeps passing it; has_more says
   * whether to read again at once.
   */
  listRunEvents(
    id: string,
    options?: { cursor?: string; limit?: number },
    init?: RequestInit,
  ): Promise<RunEventPage>;
  /**
   * The run's diff, pulled through from its worker (A10). ApiError carries
   * problem.code: no_diff (409: not ended, or no workspace), worker_offline
   * (409: the diff stays on the worker; the run's summary still stands),
   * not_supported, diff_gone, diff_changed (409: the branch changed since
   * the run ended, or the worker's git was upgraded; pass allowChanged to
   * see it, marked changed), not_found (404, another account's run too),
   * worker_error (502), busy (503: retry after retryAfterSeconds),
   * worker_timeout (504). Only what the agent committed is in the diff.
   */
  getRunDiff(
    id: string,
    options?: { allowChanged?: boolean },
    init?: RequestInit,
  ): Promise<RunDiff>;
  /**
   * Asks the run to stop and resolves with it, stopping until the worker
   * reports the end. Idempotent: asking again, or for an ended run, changes
   * nothing.
   */
  cancelRun(id: string, init?: RequestInit): Promise<Run>;
  /**
   * Allows (this once) or denies a pending approval request. Resolves once
   * the decision is recorded; the request's outcome changes only when the
   * worker applies it. ApiError 409 not_pending: answered, expired, or its
   * run ended.
   */
  decideApproval(
    approvalId: string,
    decision: ApprovalChoice,
    init?: RequestInit,
  ): Promise<ApprovalDecisionAccepted>;
  /**
   * The account's approval requests still waiting for an answer, across all
   * its runs, oldest first, each with its run's id and task: the ones
   * decideApproval can still answer. At most the oldest 200 (has_more says
   * there are others). A request a person answered stays until its worker
   * applies the answer.
   */
  listPendingApprovals(init?: RequestInit): Promise<PendingApprovalList>;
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
      throw new ApiError(
        res.status,
        problem,
        `${method} ${path}: HTTP ${res.status}`,
        retryAfter(res),
      );
    }
    return res;
  }

  async function get<T>(path: string, init?: RequestInit): Promise<T> {
    return (await (await send("GET", path, undefined, init)).json()) as T;
  }

  async function post<T>(path: string, body: unknown, init?: RequestInit): Promise<T> {
    return (await (await send("POST", path, body, init)).json()) as T;
  }

  function contextPath(workerId: string, target: ContextFileTarget): string {
    const params = new URLSearchParams({ directory: target.directory, name: target.name });
    if (target.allowSensitive) params.set("allow_sensitive", "1");
    return `/api/v1/workers/${encodeURIComponent(workerId)}/context?${params.toString()}`;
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
    removeWorker: async (id, init) => {
      await send("DELETE", `/api/v1/workers/${encodeURIComponent(id)}`, undefined, init);
    },
    updateWorker: async (id, update, init) =>
      (await (
        await send("PATCH", `/api/v1/workers/${encodeURIComponent(id)}`, update, init)
      ).json()) as Worker,
    signup: (req, init) => post<Account>("/api/v1/auth/signup", req, init),
    getConnectRequest: (code, init) =>
      get<ConnectRequest>(`/api/v1/connect-requests/${encodeURIComponent(code)}`, init),
    approveConnect: async (code, init) => {
      await send(
        "POST",
        `/api/v1/connect-requests/${encodeURIComponent(code)}/approve`,
        undefined,
        init,
      );
    },
    denyConnect: async (code, init) => {
      await send(
        "POST",
        `/api/v1/connect-requests/${encodeURIComponent(code)}/deny`,
        undefined,
        init,
      );
    },
    startTerminal: async (workerId, req, init) =>
      (
        await post<{ request: TerminalRequest }>(
          `/api/v1/workers/${encodeURIComponent(workerId)}/terminals`,
          req,
          init,
        )
      ).request,
    restartTerminal: async (sessionId, req, init) =>
      (
        await post<{ request: TerminalRequest }>(
          `/api/v1/sessions/${encodeURIComponent(sessionId)}/restart`,
          req,
          init,
        )
      ).request,
    renameTerminal: async (sessionId, title, init) =>
      (await (
        await send("PATCH", `/api/v1/sessions/${encodeURIComponent(sessionId)}`, { title }, init)
      ).json()) as TerminalSession,
    setWorkerView: async (workerId, view, init) => {
      await send("PUT", `/api/v1/workers/${encodeURIComponent(workerId)}/view`, view, init);
    },
    endTerminal: async (sessionId, init) =>
      (
        await post<{ request: TerminalRequest }>(
          `/api/v1/sessions/${encodeURIComponent(sessionId)}/end`,
          undefined,
          init,
        )
      ).request,
    listFiles: (workerId, path, init) => {
      const query = path ? `?${new URLSearchParams({ path }).toString()}` : "";
      return get<DirectoryListing>(
        `/api/v1/workers/${encodeURIComponent(workerId)}/files${query}`,
        init,
      );
    },
    readFile: (workerId, path, options, init) => {
      const params = new URLSearchParams({ path });
      if (options?.allowSensitive) params.set("allow_sensitive", "1");
      return get<FileContent>(
        `/api/v1/workers/${encodeURIComponent(workerId)}/files/content?${params.toString()}`,
        init,
      );
    },
    contextUploadUrl: (workerId, target) => `${base}${contextPath(workerId, target)}`,
    removeContextFile: async (workerId, target, init) => {
      await send("DELETE", contextPath(workerId, target), undefined, init);
    },
    checkWorkerUpdate: (workerId, init) =>
      post<UpdateInfo>(
        `/api/v1/workers/${encodeURIComponent(workerId)}/update/check`,
        undefined,
        init,
      ),
    installWorkerUpdate: (workerId, init) =>
      post<UpdateInfo>(
        `/api/v1/workers/${encodeURIComponent(workerId)}/update/install`,
        undefined,
        init,
      ),
    setWorkerAutoUpdate: async (workerId, enabled, init) =>
      (await (
        await send(
          "PUT",
          `/api/v1/workers/${encodeURIComponent(workerId)}/update/auto`,
          { enabled } satisfies AutoUpdateSetting,
          init,
        )
      ).json()) as UpdateInfo,
    restartWorker: async (workerId, init) =>
      (
        await post<RestartAccepted>(
          `/api/v1/workers/${encodeURIComponent(workerId)}/restart`,
          undefined,
          init,
        )
      ).request_id,
    installUsageReader: async (workerId, init) =>
      (
        await post<RestartAccepted>(
          `/api/v1/workers/${encodeURIComponent(workerId)}/usage/reader/install`,
          undefined,
          init,
        )
      ).request_id,
    endAllTerminals: (workerId, init) =>
      post<EndAllResult>(
        `/api/v1/workers/${encodeURIComponent(workerId)}/terminals/end-all`,
        undefined,
        init,
      ),
    allowTerminalRequest: async (requestId, init) =>
      (
        await post<{ request: TerminalRequest }>(
          `/api/v1/terminal-requests/${encodeURIComponent(requestId)}/allow`,
          undefined,
          init,
        )
      ).request,
    denyTerminalRequest: async (requestId, init) =>
      (
        await post<{ request: TerminalRequest }>(
          `/api/v1/terminal-requests/${encodeURIComponent(requestId)}/deny`,
          undefined,
          init,
        )
      ).request,
    createRun: (req, init) => post<Run>("/api/v1/runs", req, init),
    listRuns: (query, init) => {
      const params = new URLSearchParams();
      if (query?.state) params.set("state", query.state);
      if (query?.workerId) params.set("worker_id", query.workerId);
      if (query?.cursor) params.set("cursor", query.cursor);
      if (query?.limit !== undefined) params.set("limit", String(query.limit));
      const qs = params.toString();
      return get<RunList>(`/api/v1/runs${qs ? `?${qs}` : ""}`, init);
    },
    getRun: (id, init) => get<Run>(`/api/v1/runs/${encodeURIComponent(id)}`, init),
    listRunEvents: (id, options, init) => {
      const params = new URLSearchParams();
      if (options?.cursor) params.set("cursor", options.cursor);
      if (options?.limit !== undefined) params.set("limit", String(options.limit));
      const qs = params.toString();
      return get<RunEventPage>(
        `/api/v1/runs/${encodeURIComponent(id)}/events${qs ? `?${qs}` : ""}`,
        init,
      );
    },
    getRunDiff: async (id, options, init) => {
      const qs = options?.allowChanged ? "?allow_changed=true" : "";
      const res = await send("GET", `/api/v1/runs/${encodeURIComponent(id)}/diff${qs}`, undefined, {
        ...init,
        headers: { Accept: "text/x-diff, application/problem+json", ...init?.headers },
      });
      const bytes = new Uint8Array(await res.arrayBuffer());
      const header = (name: string) => res.headers.get(name) ?? "";
      const count = (name: string) => Number(header(name)) || 0;
      return {
        bytes,
        text: new TextDecoder().decode(bytes),
        check: header("x-ro-diff-check") as RunDiffCheck,
        truncated: header("x-ro-diff-truncated") === "true",
        baseCommit: header("x-ro-diff-base-commit"),
        headCommit: header("x-ro-diff-head-commit"),
        sha256: header("x-ro-diff-sha256"),
        size: count("x-ro-diff-bytes"),
        filesChanged: count("x-ro-diff-files-changed"),
        linesAdded: count("x-ro-diff-lines-added"),
        linesDeleted: count("x-ro-diff-lines-deleted"),
      };
    },
    cancelRun: (id, init) =>
      post<Run>(`/api/v1/runs/${encodeURIComponent(id)}/cancel`, undefined, init),
    decideApproval: (approvalId, decision, init) =>
      post<ApprovalDecisionAccepted>(
        `/api/v1/approvals/${encodeURIComponent(approvalId)}`,
        { decision },
        init,
      ),
    listPendingApprovals: (init) =>
      get<PendingApprovalList>("/api/v1/approvals?state=pending", init),
  };
}
