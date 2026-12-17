"use client";

import type { Worker, WorkerUsage } from "@ro/api-client";
import { cn } from "@ro/ui";

import { formatAgentLabel } from "@/lib/agents";
import { formatFullTime, parseTime } from "@/lib/time";
import { readerInstallView } from "@/lib/usage-reader";
import {
  ageStamp,
  COST_INCOMPLETE_NOTE,
  costIncomplete,
  formatAgentCost,
  formatCacheHit,
  formatCost,
  formatTokens,
  fleetCost,
  noQuotaText,
  quotaAsOf,
  readerCaption,
  resetText,
  shortLabel,
  totalTokens,
  usageView,
  windowTone,
  type WindowTone,
} from "@/lib/usage";
import { InstallCodeBurn } from "./install-codeburn";

const BAR: Record<WindowTone, string> = {
  ok: "bg-emerald-500",
  warn: "bg-amber-500",
  bad: "bg-red-500",
};
const PCT_TEXT: Record<WindowTone, string> = {
  ok: "text-zinc-600 dark:text-zinc-300",
  warn: "text-amber-700 dark:text-amber-400",
  bad: "font-semibold text-red-600 dark:text-red-400",
};

type Agent = WorkerUsage["agents"][number];

/** One plan window: its short name, a thin bar, and the percent; the reset time on hover. */
function WindowBar({ window: w, testId }: { window: Agent["quota"][number]; testId: string }) {
  const tone = windowTone(w.used_pct);
  const pct = Math.round(w.used_pct);
  const reset = resetText(w.resets_at);
  return (
    <div
      data-testid={testId}
      data-tone={tone}
      title={reset ? `${w.label}: ${pct}% used, ${reset}` : `${w.label}: ${pct}% used`}
      className="flex items-center gap-2"
    >
      <span className="w-9 shrink-0 truncate text-zinc-500 dark:text-zinc-400">
        {shortLabel(w.label)}
      </span>
      <div
        role="progressbar"
        aria-label={`${w.label} used`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={pct}
        className="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-zinc-200 dark:bg-zinc-800"
      >
        <div
          className={cn("h-full rounded-full transition-all duration-300", BAR[tone])}
          style={{ width: `${Math.min(100, w.used_pct)}%` }}
        />
      </div>
      <div className="flex shrink-0 items-center justify-end gap-1.5 tabular-nums">
        <span className={cn("w-9 text-right", PCT_TEXT[tone])}>{pct}%</span>
        {reset && (
          <span
            className="hidden font-mono text-[10px] text-zinc-400 sm:inline"
            title={`${w.label} ${reset}`}
          >
            · {reset.replace(/^resets in /, "")}
          </span>
        )}
      </div>
    </div>
  );
}

/**
 * Whether the command to run by hand is shown: when Install CodeBurn (D-088)
 * has nothing to offer, or cannot run (no npm), and on a worker without it.
 */
function showsCommand(worker: Worker | undefined): boolean {
  const view = readerInstallView(worker?.usage_reader, false, null);
  return (
    view.kind === "hidden" ||
    view.kind === "no_npm" ||
    (view.kind === "failed" && view.label === null)
  );
}

/** What the worker can say when it has no figures. */
function Notice({
  view,
  testId,
  compact,
  worker,
  onChanged,
}: {
  view: Extract<ReturnType<typeof usageView>, { kind: "notice" }>;
  testId: string;
  compact: boolean;
  worker?: Worker;
  onChanged?: (() => void) | undefined;
}) {
  if (compact) {
    return (
      <p
        data-testid={testId}
        className="text-[11px] text-zinc-500 dark:text-zinc-400"
        title={view.body}
      >
        {view.title}
      </p>
    );
  }
  return (
    <div data-testid={testId} className="space-y-2 text-xs">
      <p className="font-medium text-zinc-900 dark:text-zinc-100">{view.title}</p>
      <p className="text-zinc-600 dark:text-zinc-300">{view.body}</p>
      {view.command && worker && (
        <InstallCodeBurn worker={worker} testId={testId} onChanged={onChanged} />
      )}
      {view.command && showsCommand(worker) && (
        <code
          data-testid={`${testId}-command`}
          className="block overflow-x-auto rounded-md bg-zinc-100 px-2.5 py-1.5 font-mono text-[11px] text-zinc-800 dark:bg-zinc-800 dark:text-zinc-100"
        >
          {view.command}
        </code>
      )}
    </div>
  );
}

/** The fleet page's usage on a worker card: one line per agent, and its plan windows. */
export function UsageSummary({ worker }: { worker: Worker }) {
  const view = usageView(worker.usage);
  if (view.kind === "none") return null;
  const testId = `usage-${worker.id}`;
  if (view.kind === "notice") {
    return (
      <div className="mt-2.5 border-t border-zinc-100 pt-2.5 dark:border-zinc-800">
        <Notice view={view} testId={`${testId}-notice`} compact />
      </div>
    );
  }
  const online = worker.status === "online";
  const age = ageStamp(view.usage, online);
  if (view.usage.agents.length === 0) return null;
  return (
    <div
      data-testid={testId}
      className="mt-2.5 space-y-2 border-t border-zinc-100 pt-2.5 font-mono text-[11px] dark:border-zinc-800"
    >
      {view.usage.agents.map((a) => (
        <div key={a.agent_type} data-testid={`${testId}-${a.agent_type}`} className="space-y-1">
          <div className="flex items-baseline justify-between gap-2">
            <span className="truncate font-semibold text-zinc-800 dark:text-zinc-200">
              {formatAgentLabel(a.agent_type)}
            </span>
            <span className="shrink-0 text-zinc-600 dark:text-zinc-300">
              {a.today ? (
                <>
                  <span
                    data-testid={`${testId}-${a.agent_type}-cost`}
                    data-incomplete={costIncomplete(a.today) || undefined}
                    title={costIncomplete(a.today) ? COST_INCOMPLETE_NOTE : undefined}
                  >
                    {formatAgentCost(a.today)}
                    {costIncomplete(a.today) && <span className="sr-only"> (cost incomplete)</span>}
                  </span>
                  <span className="text-zinc-400"> · </span>
                  <span>{formatTokens(totalTokens(a.today))} tokens</span>
                  {a.today.cache_hit_pct > 0 && (
                    <>
                      <span className="text-zinc-400"> · </span>
                      <span
                        data-testid={`${testId}-${a.agent_type}-cache-hit`}
                        className="font-medium text-emerald-700 dark:text-emerald-400"
                        title={`${Math.round(a.today.cache_hit_pct)}% cache hit (${formatTokens(a.today.cache_read_tokens)} tokens read from cache)`}
                      >
                        {formatCacheHit(a.today.cache_hit_pct)}
                      </span>
                    </>
                  )}
                </>
              ) : (
                <span className="text-zinc-400">nothing today</span>
              )}
            </span>
          </div>
          {a.quota.map((w) => (
            <WindowBar
              key={w.label}
              window={w}
              testId={`${testId}-${a.agent_type}-window-${shortLabel(w.label)}`}
            />
          ))}
          {quotaAsOf(a) && (
            <p
              data-testid={`${testId}-${a.agent_type}-as-of`}
              className="text-zinc-400"
              title={`Plan limits from the agent's own files, ${quotaAsOf(a)}: the account's may have moved since`}
            >
              limits {quotaAsOf(a)}
            </p>
          )}
        </div>
      ))}
      {age && (
        <p
          data-testid={`${testId}-age`}
          className="text-zinc-400"
          title={formatFullTime(parseTime(view.usage.collected_at))}
        >
          {age}
        </p>
      )}
    </div>
  );
}

/** The fleet header's "API-equivalent cost today", or nothing when no worker has figures. */
export function FleetCostLine({ workers }: { workers: Worker[] }) {
  const cost = fleetCost(workers);
  if (!cost) return null;
  return (
    <span
      data-testid="usage-fleet-cost"
      className="inline-flex items-center gap-1.5 text-zinc-600 dark:text-zinc-300"
      data-incomplete={cost.incomplete || undefined}
      title={`API-equivalent cost on ${cost.day}, summed over ${cost.workers} ${cost.workers === 1 ? "worker" : "workers"} with usage${cost.incomplete ? "; incomplete, since some calls used a model with no known price" : ""}`}
    >
      <span className="font-semibold text-zinc-950 dark:text-zinc-50">
        {formatCost(cost.usd)}
        {cost.incomplete && (
          <>
            +<span className="sr-only"> (cost incomplete)</span>
          </>
        )}
      </span>
      <span>API-equivalent cost today</span>
    </span>
  );
}

const figure = "font-mono text-zinc-900 dark:text-zinc-100";
const caption = "font-mono text-zinc-400";

/** The worker page's Usage section: every figure of every agent, or the notice. */
export function UsageDetails({
  worker,
  onChanged,
}: {
  worker: Worker;
  /** Called after Install CodeBurn, so the page asks for the worker again soon. */
  onChanged?: (() => void) | undefined;
}) {
  const view = usageView(worker.usage);
  const testId = "usage-details";
  if (view.kind === "none") {
    return (
      <p data-testid={`${testId}-none`} className="text-xs text-zinc-500 dark:text-zinc-400">
        This worker has not reported its usage yet. It does after its first read, a few minutes
        after it connects.
      </p>
    );
  }
  if (view.kind === "notice")
    return (
      <Notice
        view={view}
        testId={`${testId}-notice`}
        compact={false}
        worker={worker}
        onChanged={onChanged}
      />
    );
  const online = worker.status === "online";
  const age = ageStamp(view.usage, online);
  return (
    <div data-testid={testId} className="space-y-4 text-xs">
      {view.usage.agents.length === 0 && (
        <p className="text-zinc-500 dark:text-zinc-400">
          None of this worker&apos;s agents had usage to read.
        </p>
      )}
      {view.usage.agents.map((a) => (
        <section key={a.agent_type} data-testid={`${testId}-${a.agent_type}`} className="space-y-2">
          <div className="flex items-center justify-between gap-3">
            <h4 className="font-semibold text-zinc-900 dark:text-zinc-100">
              {formatAgentLabel(a.agent_type)}
            </h4>
            {a.plan && <span className="font-mono text-zinc-500 dark:text-zinc-400">{a.plan}</span>}
          </div>
          {a.today ? (
            <dl className="grid grid-cols-2 gap-x-6 gap-y-2 sm:grid-cols-4">
              <Figure label="API-equivalent cost" value={formatAgentCost(a.today)} />
              <Figure label="Calls" value={a.today.calls.toLocaleString("en-US")} />
              <Figure label="Sessions" value={a.today.sessions.toLocaleString("en-US")} />
              <Figure label="Cache hit" value={`${Math.round(a.today.cache_hit_pct)}%`} />
              <Figure label="Input tokens" value={formatTokens(a.today.input_tokens)} />
              <Figure label="Output tokens" value={formatTokens(a.today.output_tokens)} />
              <Figure label="Cache read" value={formatTokens(a.today.cache_read_tokens)} />
              <Figure label="Cache write" value={formatTokens(a.today.cache_write_tokens)} />
            </dl>
          ) : (
            <p className="text-zinc-500 dark:text-zinc-400">Nothing read for today.</p>
          )}
          {costIncomplete(a.today) && (
            <p
              data-testid={`${testId}-${a.agent_type}-cost-incomplete`}
              className="text-amber-700 dark:text-amber-400"
            >
              {COST_INCOMPLETE_NOTE}
            </p>
          )}
          {a.quota.length > 0 && (
            <div className="space-y-1.5 font-mono">
              {a.quota.map((w) => (
                <div key={w.label} className="space-y-0.5">
                  <WindowBar
                    window={w}
                    testId={`${testId}-${a.agent_type}-window-${shortLabel(w.label)}`}
                  />
                  {resetText(w.resets_at) && (
                    <p className="pl-11 text-[11px] text-zinc-400">
                      {w.label}: {resetText(w.resets_at)}
                    </p>
                  )}
                </div>
              ))}
              {quotaAsOf(a) && (
                <p
                  data-testid={`${testId}-${a.agent_type}-as-of`}
                  className="text-[11px] text-zinc-500 dark:text-zinc-400"
                  title={a.quota_as_of ? formatFullTime(parseTime(a.quota_as_of)) : undefined}
                >
                  Plan limits {quotaAsOf(a)}, from the agent&apos;s last call on this machine; the
                  account&apos;s may have moved since.
                </p>
              )}
            </div>
          )}
          {a.quota_unavailable && (
            <NoQuota
              usage={view.usage}
              agent={a}
              testId={testId}
              worker={worker}
              onChanged={onChanged}
            />
          )}
        </section>
      ))}
      <p data-testid={`${testId}-age`} className={caption}>
        Read {age || "a moment ago"}
        {view.usage.day ? ` for ${view.usage.day}` : ""}
        {readerCaption(view.usage) ? ` ${readerCaption(view.usage)}` : ""}. The cost is what the
        same calls would cost at the API&apos;s prices, not a bill.
      </p>
    </div>
  );
}

/** Why an agent has no plan windows, with the install command when CodeBurn would give them. */
function NoQuota({
  usage,
  agent,
  testId,
  worker,
  onChanged,
}: {
  usage: WorkerUsage;
  agent: Agent;
  testId: string;
  worker: Worker;
  onChanged?: (() => void) | undefined;
}) {
  const why = noQuotaText(usage, agent);
  const id = `${testId}-${agent.agent_type}-no-quota`;
  return (
    <div data-testid={id} className="space-y-1.5 text-zinc-500 dark:text-zinc-400">
      <p>{why.text}</p>
      {why.command && <InstallCodeBurn worker={worker} testId={id} onChanged={onChanged} />}
      {why.command && showsCommand(worker) && (
        <code
          data-testid={`${id}-command`}
          className="block overflow-x-auto rounded-md bg-zinc-100 px-2.5 py-1.5 font-mono text-[11px] text-zinc-800 dark:bg-zinc-800 dark:text-zinc-100"
        >
          {why.command}
        </code>
      )}
    </div>
  );
}

function Figure({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <dt className={caption}>{label}</dt>
      <dd className={cn("mt-0.5", figure)}>{value}</dd>
    </div>
  );
}
