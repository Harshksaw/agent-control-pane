"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { useEffect, useId, useRef, useState } from "react";
import { ApiError, type Worker } from "@ro/api-client";
import { Button, Input, cn } from "@ro/ui";

import { folderName } from "@/lib/agent-folders";
import { api } from "@/lib/api";
import {
  ADVISORY_POLICY,
  POLICIES,
  RUNS_ON_COMMAND,
  type RunField,
  type RunPolicy,
  SETUP_RUN_USER_COMMAND,
  WALL_CLOCK_DEFAULT_MINUTES,
  WALL_CLOCK_MAX_MINUTES,
  agentOptions,
  buildCreateRun,
  defaultAgent,
  defaultWorker,
  isolationPreview,
  problemField,
  recentFolders,
  workerChoices,
} from "@/lib/run-form";
import { CopyCommand } from "../../components/workspace/supervised-runs-section";

const FIELD_ID: Record<RunField, string> = {
  worker: "run-worker",
  agent: "run-agent",
  repo: "run-repo",
  base: "run-base",
  task: "run-task",
  policy: "run-policy",
  wallClock: "run-wall-clock",
  tokenLimit: "run-token-limit",
  form: "run-start",
};

const label = "block text-sm font-medium text-zinc-900 dark:text-zinc-100";
const hint = "mt-1 text-xs text-zinc-500 dark:text-zinc-400";
const optionRow =
  "flex cursor-pointer items-start gap-2.5 rounded-lg border border-zinc-200 px-3 py-2 text-sm transition-colors has-[:checked]:border-blue-500 has-[:checked]:bg-blue-50/60 has-[:disabled]:cursor-not-allowed has-[:disabled]:opacity-60 dark:border-zinc-800 dark:has-[:checked]:border-blue-500 dark:has-[:checked]:bg-blue-950/30";

function FieldError({ field, message }: { field: RunField; message: string | undefined }) {
  if (!message) return null;
  return (
    <p
      id={`${FIELD_ID[field]}-error`}
      data-testid={`run-error-${field}`}
      className="mt-1.5 text-xs font-medium text-rose-600 dark:text-rose-400"
    >
      {message}
    </p>
  );
}

/**
 * One short form (Run UI design §3): everything but the task has a default.
 * Start run sends POST /api/v1/runs once, since the API has no idempotency
 * key, and opens the run; a refusal is shown under the field it names.
 */
export function NewRunForm() {
  const router = useRouter();
  const asked = useSearchParams().get("worker");
  const ids = useId();

  const [workers, setWorkers] = useState<Worker[] | null>(null);
  const [loadFailed, setLoadFailed] = useState(false);
  const [workerId, setWorkerId] = useState<string | null>(null);
  const [agentType, setAgentType] = useState("");
  const [recent, setRecent] = useState<Record<string, string[]>>({});
  const [repoPath, setRepoPath] = useState("");
  const [baseRef, setBaseRef] = useState("main");
  const [task, setTask] = useState("");
  const [policy, setPolicy] = useState<RunPolicy>("ask");
  const [wallClock, setWallClock] = useState(String(WALL_CLOCK_DEFAULT_MINUTES));
  const [tokenLimit, setTokenLimit] = useState("");
  const [limitsOpen, setLimitsOpen] = useState(false);
  const [errors, setErrors] = useState<Partial<Record<RunField, string | undefined>>>({});
  const [submitting, setSubmitting] = useState(false);

  // Read in callbacks that outlive a render: the chosen worker, whether the
  // owner typed a folder, and a submit already on its way.
  const chosen = useRef<string | null>(null);
  const repoTyped = useRef(false);
  const inFlight = useRef(false);

  const choices = workers ? workerChoices(workers) : [];
  const choice = choices.find((c) => c.id === workerId) ?? null;
  const offer = choice?.offer ?? "unknown";
  const agents = choice ? agentOptions(offer) : [];
  const folders = workerId ? (recent[workerId] ?? []) : [];

  const chooseWorker = (id: string | null, list: Worker[]) => {
    chosen.current = id;
    setWorkerId(id);
    setErrors((e) => ({ ...e, worker: undefined, agent: undefined, form: undefined }));
    const c = workerChoices(list).find((x) => x.id === id);
    setAgentType(c ? defaultAgent(c.offer) : "");
    if (!id) return;
    const known = recent[id];
    if (known) {
      if (!repoTyped.current) setRepoPath(known[0] ?? "");
      return;
    }
    if (!repoTyped.current) setRepoPath("");
    api
      .listWorkerSessions(id)
      .then((sessions) => {
        const dirs = recentFolders(sessions);
        setRecent((r) => ({ ...r, [id]: dirs }));
        if (chosen.current === id && !repoTyped.current) setRepoPath(dirs[0] ?? "");
      })
      .catch(() => setRecent((r) => ({ ...r, [id]: [] })));
  };

  useEffect(() => {
    let active = true;
    api
      .listWorkers()
      .then((list) => {
        if (!active) return;
        setWorkers(list);
        chooseWorker(defaultWorker(workerChoices(list), asked), list);
      })
      .catch(() => active && setLoadFailed(true));
    return () => {
      active = false;
    };
    // Once: the workers as the page opens; ?worker= only chooses the first.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const focusField = (field: RunField) => {
    if (field === "wallClock" || field === "tokenLimit") setLimitsOpen(true);
    requestAnimationFrame(() => {
      const el = document.getElementById(FIELD_ID[field]);
      el?.focus();
      el?.scrollIntoView({ block: "center" });
    });
  };

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (inFlight.current) return;
    const built = buildCreateRun({
      workerId,
      agentType,
      repoPath,
      baseRef,
      task,
      policy,
      wallClockMinutes: wallClock,
      tokenLimit,
    });
    if (!built.ok) {
      setErrors({ [built.field]: built.message });
      focusField(built.field);
      return;
    }
    inFlight.current = true;
    setSubmitting(true);
    setErrors({});
    try {
      const run = await api.createRun(built.req);
      // Stays disabled: the page is on its way to the run.
      router.push(`/runs/${encodeURIComponent(run.id)}`);
    } catch (err) {
      inFlight.current = false;
      setSubmitting(false);
      if (err instanceof ApiError) {
        const field = problemField(err.status, err.problem?.code, err.problem?.detail);
        const message =
          err.problem?.detail ||
          err.problem?.title ||
          `The run could not be started (HTTP ${err.status}).`;
        setErrors({ [field]: message });
        focusField(field);
      } else {
        setErrors({ form: "The control plane could not be reached. Try again." });
      }
    }
  };

  const described = (field: RunField, extra?: string) =>
    [errors[field] ? `${FIELD_ID[field]}-error` : null, extra].filter(Boolean).join(" ") ||
    undefined;

  if (workers === null) {
    return (
      <div className="flex h-40 items-center justify-center text-sm text-zinc-500">
        {loadFailed ? (
          <span data-testid="new-run-load-error">
            Could not load your workers.{" "}
            <button type="button" className="underline" onClick={() => location.reload()}>
              Try again
            </button>
          </span>
        ) : (
          "Loading workers…"
        )}
      </div>
    );
  }

  const anySelectable = choices.some((c) => c.selectable);
  const isolation = isolationPreview(offer, choice?.isolation ?? null);
  // A blank task is said under the field on Start, rather than a silent disabled button.
  const canStart = Boolean(choice?.selectable) && !submitting;

  return (
    <div className="mx-auto max-w-2xl">
      <div className="mb-4 flex items-center justify-between gap-3">
        <h1 className="text-lg font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
          New run
        </h1>
        <Link href="/runs" className="text-xs text-zinc-500 underline hover:text-zinc-800">
          All runs
        </Link>
      </div>

      <form
        onSubmit={submit}
        noValidate
        data-testid="new-run-form"
        className="space-y-5 rounded-xl border border-zinc-200 bg-white p-4 shadow-sm sm:p-6 dark:border-zinc-800 dark:bg-zinc-900"
      >
        {/* Worker */}
        <fieldset aria-describedby={described("worker")}>
          <legend className={label}>Worker</legend>
          {choices.length === 0 ? (
            <p className={hint} data-testid="new-run-no-workers">
              You have no workers yet.{" "}
              <Link href="/" className="underline">
                Add one from the fleet
              </Link>
              .
            </p>
          ) : (
            <div id={FIELD_ID.worker} tabIndex={-1} className="mt-2 space-y-1.5 outline-none">
              {choices.map((c) => (
                <label key={c.id} className={optionRow} data-testid="new-run-worker">
                  <input
                    type="radio"
                    name={`${ids}-worker`}
                    value={c.id}
                    checked={workerId === c.id}
                    disabled={!c.selectable || submitting}
                    onChange={() => chooseWorker(c.id, workers)}
                    className="mt-0.5"
                  />
                  <span className="min-w-0">
                    <span className="block truncate font-medium">{c.name}</span>
                    {c.note && (
                      <span
                        data-testid="new-run-worker-note"
                        className="block text-xs text-zinc-500 dark:text-zinc-400"
                      >
                        {c.note}
                      </span>
                    )}
                  </span>
                </label>
              ))}
            </div>
          )}
          {choices.length > 0 && !anySelectable && (
            <div data-testid="new-run-none-capable" className="mt-3 text-xs">
              <p className="text-zinc-600 dark:text-zinc-400">
                None of your workers takes supervised runs yet. Run this on one:
              </p>
              <CopyCommand command={RUNS_ON_COMMAND} testId="new-run-command" />
            </div>
          )}
          <FieldError field="worker" message={errors.worker} />
        </fieldset>

        {/* Agent */}
        {choice?.selectable && (
          <fieldset aria-describedby={described("agent")}>
            <legend className={label}>Agent</legend>
            <div
              id={FIELD_ID.agent}
              tabIndex={-1}
              className="mt-2 flex flex-wrap gap-1.5 outline-none"
            >
              {agents.map((a) => (
                <label
                  key={a.type}
                  className={cn(optionRow, "py-1.5")}
                  data-testid="new-run-agent"
                  title={a.disabled ?? undefined}
                >
                  <input
                    type="radio"
                    name={`${ids}-agent`}
                    value={a.type}
                    checked={agentType === a.type}
                    disabled={a.disabled !== null || submitting}
                    onChange={() => {
                      setAgentType(a.type);
                      setErrors((e) => ({ ...e, agent: undefined }));
                    }}
                    className="mt-0.5"
                  />
                  <span>{a.label}</span>
                </label>
              ))}
            </div>
            {offer === "no_run_user" && (
              <div className="mt-2 text-xs" data-testid="new-run-agent-fix">
                <p className="text-zinc-600 dark:text-zinc-400">
                  Claude Code and Codex need the worker&apos;s run user. Run this on the worker:
                </p>
                <CopyCommand command={SETUP_RUN_USER_COMMAND} testId="new-run-setup-command" />
              </div>
            )}
            <FieldError field="agent" message={errors.agent} />
          </fieldset>
        )}

        {/* Repository */}
        <div>
          <label htmlFor={FIELD_ID.repo} className={label}>
            Repository
          </label>
          <Input
            id={FIELD_ID.repo}
            value={repoPath}
            onChange={(e) => {
              repoTyped.current = true;
              setRepoPath(e.target.value);
              setErrors((x) => ({ ...x, repo: undefined }));
            }}
            placeholder="/home/you/projects/app"
            autoComplete="off"
            spellCheck={false}
            disabled={submitting}
            aria-invalid={errors.repo ? true : undefined}
            aria-describedby={described("repo", `${FIELD_ID.repo}-hint`)}
            className="mt-1.5 font-mono"
          />
          <p id={`${FIELD_ID.repo}-hint`} className={hint}>
            An absolute path on the worker.
          </p>
          {folders.length > 0 && (
            <div className="mt-2 flex flex-wrap items-center gap-1.5" data-testid="new-run-recent">
              <span className="text-xs text-zinc-500 dark:text-zinc-400">Recent:</span>
              {folders.slice(0, 8).map((dir) => (
                <button
                  key={dir}
                  type="button"
                  title={dir}
                  aria-label={`Use ${dir}`}
                  aria-pressed={repoPath === dir}
                  data-testid="new-run-recent-folder"
                  disabled={submitting}
                  onClick={() => {
                    repoTyped.current = true;
                    setRepoPath(dir);
                    setErrors((x) => ({ ...x, repo: undefined }));
                  }}
                  className={cn(
                    "max-w-[14rem] truncate rounded-md border px-2 py-0.5 font-mono text-xs transition-colors",
                    repoPath === dir
                      ? "border-blue-500 bg-blue-50 text-blue-700 dark:bg-blue-950/40 dark:text-blue-300"
                      : "border-zinc-200 text-zinc-700 hover:border-zinc-400 dark:border-zinc-700 dark:text-zinc-300",
                  )}
                >
                  {folderName(dir)}
                </button>
              ))}
            </div>
          )}
          <FieldError field="repo" message={errors.repo} />
        </div>

        {/* Start from */}
        <div>
          <label htmlFor={FIELD_ID.base} className={label}>
            Start from
          </label>
          <Input
            id={FIELD_ID.base}
            value={baseRef}
            onChange={(e) => {
              setBaseRef(e.target.value);
              setErrors((x) => ({ ...x, base: undefined }));
            }}
            autoComplete="off"
            spellCheck={false}
            disabled={submitting}
            aria-invalid={errors.base ? true : undefined}
            aria-describedby={described("base", `${FIELD_ID.base}-hint`)}
            className="mt-1.5 font-mono"
          />
          <p id={`${FIELD_ID.base}-hint`} className={hint}>
            A branch, tag or commit. The run works on a new branch from here.
          </p>
          <FieldError field="base" message={errors.base} />
        </div>

        {/* Task */}
        <div>
          <label htmlFor={FIELD_ID.task} className={label}>
            Task
          </label>
          <textarea
            id={FIELD_ID.task}
            value={task}
            onChange={(e) => {
              setTask(e.target.value);
              setErrors((x) => ({ ...x, task: undefined }));
            }}
            rows={5}
            required
            disabled={submitting}
            placeholder="What should the agent do? It gets this as its prompt."
            aria-invalid={errors.task ? true : undefined}
            aria-describedby={described("task")}
            className="mt-1.5 block w-full rounded-lg border border-zinc-300 bg-white px-3 py-2 text-sm text-zinc-900 shadow-2xs placeholder:text-zinc-400 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-zinc-950 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100 dark:focus-visible:ring-zinc-300"
          />
          <FieldError field="task" message={errors.task} />
        </div>

        {/* Permission */}
        <fieldset aria-describedby={described("policy")}>
          <legend className={label}>Permission</legend>
          <div id={FIELD_ID.policy} tabIndex={-1} className="mt-2 space-y-1.5 outline-none">
            {POLICIES.map((p) => (
              <label key={p.value} className={optionRow} data-testid="new-run-policy">
                <input
                  type="radio"
                  name={`${ids}-policy`}
                  value={p.value}
                  checked={policy === p.value}
                  disabled={submitting}
                  onChange={() => {
                    setPolicy(p.value);
                    setErrors((x) => ({ ...x, policy: undefined }));
                  }}
                  className="mt-0.5"
                />
                <span>
                  <span className="block font-medium">{p.label}</span>
                  <span className="block text-xs text-zinc-500 dark:text-zinc-400">
                    {p.description}
                  </span>
                </span>
              </label>
            ))}
          </div>
          {offer === "no_run_user" && (
            <p
              data-testid="new-run-advisory"
              className="mt-2 text-xs text-amber-700 dark:text-amber-400"
            >
              {ADVISORY_POLICY}
            </p>
          )}
          <FieldError field="policy" message={errors.policy} />
        </fieldset>

        {/* Limits, folded */}
        <details
          open={limitsOpen}
          onToggle={(e) => setLimitsOpen(e.currentTarget.open)}
          className="rounded-lg border border-zinc-200 px-3 py-2 dark:border-zinc-800"
        >
          <summary
            data-testid="new-run-limits"
            className="cursor-pointer text-sm font-medium text-zinc-900 dark:text-zinc-100"
          >
            Limits{" "}
            <span className="font-normal text-zinc-500 dark:text-zinc-400">
              · {wallClock.trim() || WALL_CLOCK_DEFAULT_MINUTES} min
              {tokenLimit.trim() && tokenLimit.trim() !== "0"
                ? `, ${tokenLimit.trim()} tokens`
                : ", no token limit"}
            </span>
          </summary>
          <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor={FIELD_ID.wallClock} className={label}>
                Wall clock (minutes)
              </label>
              <Input
                id={FIELD_ID.wallClock}
                type="number"
                inputMode="numeric"
                min={1}
                max={WALL_CLOCK_MAX_MINUTES}
                value={wallClock}
                onChange={(e) => {
                  setWallClock(e.target.value);
                  setErrors((x) => ({ ...x, wallClock: undefined }));
                }}
                disabled={submitting}
                aria-invalid={errors.wallClock ? true : undefined}
                aria-describedby={described("wallClock", `${FIELD_ID.wallClock}-hint`)}
                className="mt-1.5"
              />
              <p id={`${FIELD_ID.wallClock}-hint`} className={hint}>
                1 to {WALL_CLOCK_MAX_MINUTES}. The run is stopped when it is up.
              </p>
              <FieldError field="wallClock" message={errors.wallClock} />
            </div>
            <div>
              <label htmlFor={FIELD_ID.tokenLimit} className={label}>
                Token limit
              </label>
              <Input
                id={FIELD_ID.tokenLimit}
                type="number"
                inputMode="numeric"
                min={0}
                value={tokenLimit}
                placeholder="None"
                onChange={(e) => {
                  setTokenLimit(e.target.value);
                  setErrors((x) => ({ ...x, tokenLimit: undefined }));
                }}
                disabled={submitting}
                aria-invalid={errors.tokenLimit ? true : undefined}
                aria-describedby={described("tokenLimit", `${FIELD_ID.tokenLimit}-hint`)}
                className="mt-1.5"
              />
              <p id={`${FIELD_ID.tokenLimit}-hint`} className={hint}>
                Checked as the agent reports usage, so it can go over by a turn.
              </p>
              <FieldError field="tokenLimit" message={errors.tokenLimit} />
            </div>
          </div>
        </details>

        {/* Isolation, then Start run */}
        <div className="border-t border-zinc-100 pt-4 dark:border-zinc-800">
          {isolation && (
            <p
              data-testid="new-run-isolation"
              className="mb-3 text-xs text-zinc-600 dark:text-zinc-400"
            >
              {isolation}
            </p>
          )}
          <FieldError field="form" message={errors.form} />
          <div className="mt-2 flex items-center justify-end gap-2">
            <Button
              id={FIELD_ID.form}
              type="submit"
              data-testid="new-run-start"
              disabled={!canStart}
              aria-describedby={described("form")}
            >
              {submitting ? "Starting…" : "Start run"}
            </Button>
          </div>
        </div>
      </form>
    </div>
  );
}
