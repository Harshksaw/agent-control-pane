"use client";

import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { createPortal } from "react-dom";
import { Button, Compass } from "@ro/ui";

import { usePersistedToggle } from "@/lib/hooks/use-persisted-toggle";

export interface TourStep {
  id: string;
  targetSelector: string;
  badge: string;
  title: string;
  description: string;
  tip?: string;
}

export const FLEET_STEPS: TourStep[] = [
  {
    id: "switcher",
    targetSelector: "[data-testid=worker-switcher-button]",
    badge: "NAVIGATION",
    title: "Machine Switcher & Search",
    description:
      "Quickly jump between remote worker machines or return to Fleet Overview. You can press ⌘K or Ctrl+K anywhere to search your entire fleet by name, OS, or ID.",
    tip: "Use ⌘K anywhere in the app for instant switcher navigation.",
  },
  {
    id: "add-worker",
    targetSelector: "[data-testid=header-add-worker-button]",
    badge: "INFRASTRUCTURE",
    title: "Connect Remote Machines",
    description:
      "Connect your cloud VPS, homelab, or local dev machine. Workers run as a lightweight daemon and communicate outbound over authenticated secure websockets.",
    tip: "No public inbound ports or static IPs required.",
  },
  {
    id: "runs",
    targetSelector: "[data-testid=runs-nav-link]",
    badge: "SUPERVISED AUTONOMY",
    title: "Supervised Autonomous Runs",
    description:
      "Launch background autonomous agent tasks in isolated git worktrees. When an agent requests file writes or tool executions, pending approvals surface here in real time.",
    tip: "One-click approval workflow keeps you safely in control.",
  },
  {
    id: "cards",
    targetSelector: "[data-testid=worker-card], [data-testid=fleet-add-worker-button]",
    badge: "HOST TELEMETRY",
    title: "Worker Health & Active Sessions",
    description:
      "Every card shows liveness status, host architecture, IP addresses, custom tags, and active agent sessions (Claude Code, Codex, shell) in real time.",
    tip: "Click any worker card to step into its multi-agent workspace.",
  },
  {
    id: "quotas",
    targetSelector: "[data-testid=usage-summary], [data-testid=worker-card]",
    badge: "SPEND & QUOTAS",
    title: "Token Quotas & Cache Hit Rates",
    description:
      "Monitor prompt cache efficiency, token spend breakdowns, and 5-hour / 7-day quota burnout countdowns so you never hit surprise rate limits.",
    tip: "High prompt cache hits reduce agent latency and save API costs.",
  },
];

export const WORKSPACE_STEPS: TourStep[] = [
  {
    id: "tabs",
    targetSelector: "[data-testid=agent-tab-strip]",
    badge: "AGENT MULTIPLEXING",
    title: "Multi-Agent Tabs",
    description:
      "Run multiple agent sessions side by side: Claude Code, Codex, OpenCode, or plain shell. Each agent runs inside an isolated tmux session that survives network drops.",
    tip: "Click '+' to spawn a new agent in its own project directory.",
  },
  {
    id: "rail",
    targetSelector: "[data-testid=workspace-rail]",
    badge: "CONTEXT & FILES",
    title: "Files, Memory & Context Slot",
    description:
      "Browse repository files, view markdown specs, and populate the .ro-context/ slot so your agents have precise project instructions without cluttering terminal scrollback.",
    tip: "Use the Details tab to view host IPs and daemon version.",
  },
  {
    id: "terminal",
    targetSelector: ".xterm, [data-testid=terminal-container]",
    badge: "RAW STREAM",
    title: "Zero-Loss Terminal Stream",
    description:
      "High-fidelity agent terminal canvas with snapshot reconnects. All output travels as unparsed raw bytes; keystrokes are isolated to prevent accidental shortcut triggers.",
    tip: "Enter Focus Mode to expand the terminal to full screen.",
  },
  {
    id: "controls",
    targetSelector: "[data-testid=worker-controls]",
    badge: "SAFETY & UPDATES",
    title: "Worker Controls & Self-Update",
    description:
      "Safely restart daemons, upgrade worker versions, and configure isolation sandbox levels without having to open an SSH connection.",
    tip: "Workers self-verify release signatures before updating.",
  },
];

const subscribeNoop = () => () => {};

interface OnboardingTourProps {
  isOpen: boolean;
  onClose: () => void;
  isWorkspace?: boolean;
}

export function OnboardingTour({ isOpen, onClose, isWorkspace = false }: OnboardingTourProps) {
  const [stepIndex, setStepIndex] = useState(0);
  const [targetRect, setTargetRect] = useState<DOMRect | null>(null);
  const titleId = useId();
  const descId = useId();
  const popoverRef = useRef<HTMLDivElement>(null);

  const isClient = useSyncExternalStore(
    subscribeNoop,
    () => true,
    () => false,
  );

  const steps = useMemo(() => (isWorkspace ? WORKSPACE_STEPS : FLEET_STEPS), [isWorkspace]);
  const currentStep: TourStep = steps[stepIndex] ?? steps[0] ?? FLEET_STEPS[0]!;

  const handleClose = useCallback(() => {
    setStepIndex(0);
    setTargetRect(null);
    onClose();
  }, [onClose]);

  // Track target element bounding rect
  const updateRect = useCallback(() => {
    if (!isOpen || !currentStep) return;
    const el = document.querySelector(currentStep.targetSelector);
    if (el) {
      const rect = el.getBoundingClientRect();
      setTargetRect(rect);
      el.scrollIntoView({ behavior: "smooth", block: "nearest", inline: "nearest" });
    } else {
      setTargetRect(null);
    }
  }, [isOpen, currentStep]);

  useEffect(() => {
    if (!isOpen) return;

    const frameId = requestAnimationFrame(() => {
      updateRect();
    });

    const handleResize = () => updateRect();
    window.addEventListener("resize", handleResize);
    window.addEventListener("scroll", handleResize, true);
    return () => {
      cancelAnimationFrame(frameId);
      window.removeEventListener("resize", handleResize);
      window.removeEventListener("scroll", handleResize, true);
    };
  }, [isOpen, updateRect]);

  // Keyboard navigation
  useEffect(() => {
    if (!isOpen) return;

    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        handleClose();
      } else if (e.key === "ArrowRight") {
        e.preventDefault();
        if (stepIndex < steps.length - 1) {
          setStepIndex((i) => i + 1);
        } else {
          handleClose();
        }
      } else if (e.key === "ArrowLeft") {
        e.preventDefault();
        if (stepIndex > 0) {
          setStepIndex((i) => i - 1);
        }
      }
    };

    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [isOpen, stepIndex, steps.length, handleClose]);

  if (!isOpen || !isClient) return null;

  const isLastStep = stepIndex === steps.length - 1;

  // Calculate popover position relative to target or center screen
  let popoverStyle: React.CSSProperties = {
    position: "fixed",
    top: "50%",
    left: "50%",
    transform: "translate(-50%, -50%)",
  };

  if (targetRect && typeof window !== "undefined") {
    const popoverWidth = Math.min(380, window.innerWidth - 32);
    const spaceBelow = window.innerHeight - targetRect.bottom;
    const spaceAbove = targetRect.top;

    let top: number;
    if (spaceBelow >= 240 || spaceBelow > spaceAbove) {
      top = Math.min(targetRect.bottom + 12, window.innerHeight - 300);
    } else {
      top = Math.max(16, targetRect.top - 240);
    }

    let left = targetRect.left;
    if (left + popoverWidth > window.innerWidth - 16) {
      left = window.innerWidth - popoverWidth - 16;
    }
    left = Math.max(16, left);

    popoverStyle = {
      position: "fixed",
      top: `${top}px`,
      left: `${left}px`,
      width: `${popoverWidth}px`,
      transform: "none",
    };
  }

  const modalContent = (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      aria-describedby={descId}
      className="fixed inset-0 z-50 overflow-hidden"
      data-testid="onboarding-tour-modal"
    >
      {/* Dimmed backdrop */}
      <div
        className="fixed inset-0 bg-zinc-950/60 backdrop-blur-[2px] transition-opacity animate-in fade-in duration-200"
        onClick={handleClose}
        aria-hidden="true"
      />

      {/* Target element spotlight cutout border */}
      {targetRect && (
        <div
          className="fixed pointer-events-none rounded-xl ring-2 ring-blue-500 ring-offset-4 ring-offset-zinc-950 shadow-[0_0_24px_rgba(59,130,246,0.35)] transition-all duration-300 ease-out z-50"
          style={{
            top: `${targetRect.top - 4}px`,
            left: `${targetRect.left - 4}px`,
            width: `${targetRect.width + 8}px`,
            height: `${targetRect.height + 8}px`,
          }}
          aria-hidden="true"
        />
      )}

      {/* Popover Card */}
      <div
        ref={popoverRef}
        style={popoverStyle}
        className="z-50 rounded-2xl border border-zinc-200/90 bg-white p-5 shadow-2xl dark:border-zinc-800 dark:bg-zinc-900 text-zinc-900 dark:text-zinc-100 transition-all duration-200 animate-in zoom-in-95 ease-out"
        data-testid="onboarding-tour-dialog"
      >
        {/* Header: Badge, Step indicator, Close */}
        <div className="flex items-center justify-between gap-2 mb-3">
          <div className="flex items-center gap-2">
            <span className="rounded-md bg-blue-50 px-2 py-0.5 text-[10px] font-semibold tracking-wider text-blue-700 uppercase dark:bg-blue-950/60 dark:text-blue-300 border border-blue-200/60 dark:border-blue-900/40">
              {currentStep.badge}
            </span>
            <span className="font-mono text-xs text-zinc-400 dark:text-zinc-500">
              {stepIndex + 1} of {steps.length}
            </span>
          </div>

          <button
            type="button"
            onClick={handleClose}
            data-testid="tour-close-button"
            aria-label="Close guide"
            className="rounded-lg p-1 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-700 dark:text-zinc-500 dark:hover:bg-zinc-800 dark:hover:text-zinc-200 transition-colors"
          >
            <svg className="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor">
              <path
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth={2}
                d="M6 18L18 6M6 6l12 12"
              />
            </svg>
          </button>
        </div>

        {/* Content */}
        <h3
          id={titleId}
          data-testid="tour-step-title"
          className="text-base font-semibold tracking-tight text-zinc-900 dark:text-zinc-100"
        >
          {currentStep.title}
        </h3>

        <p
          id={descId}
          data-testid="tour-step-content"
          className="mt-2 text-xs leading-relaxed text-zinc-600 dark:text-zinc-400"
        >
          {currentStep.description}
        </p>

        {currentStep.tip && (
          <div className="mt-3 flex items-start gap-2 rounded-lg bg-zinc-50 px-2.5 py-2 text-[11px] text-zinc-600 dark:bg-zinc-800/60 dark:text-zinc-300 border border-zinc-100 dark:border-zinc-800">
            <span className="text-blue-500 font-bold">Tip:</span>
            <span>{currentStep.tip}</span>
          </div>
        )}

        {/* Progress Dots */}
        <div className="mt-4 flex items-center justify-between pt-3 border-t border-zinc-100 dark:border-zinc-800">
          <div className="flex items-center gap-1.5" aria-hidden="true">
            {steps.map((s, idx) => (
              <button
                key={s.id}
                type="button"
                onClick={() => setStepIndex(idx)}
                aria-label={`Go to step ${idx + 1}`}
                className={`h-1.5 rounded-full transition-all ${
                  idx === stepIndex
                    ? "w-5 bg-blue-600 dark:bg-blue-500"
                    : "w-1.5 bg-zinc-200 dark:bg-zinc-700 hover:bg-zinc-400"
                }`}
              />
            ))}
          </div>

          {/* Action buttons */}
          <div className="flex items-center gap-2">
            {stepIndex > 0 && (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="tour-prev-button"
                onClick={() => setStepIndex((i) => i - 1)}
                className="h-8 px-2.5 text-xs text-zinc-600 dark:text-zinc-300"
              >
                Back
              </Button>
            )}

            <Button
              type="button"
              variant="default"
              size="sm"
              data-testid="tour-next-button"
              onClick={() => {
                if (isLastStep) {
                  handleClose();
                } else {
                  setStepIndex((i) => i + 1);
                }
              }}
              className="h-8 gap-1 px-3 text-xs font-semibold bg-blue-600 hover:bg-blue-700 text-white dark:bg-blue-600 dark:hover:bg-blue-500 shadow-sm"
            >
              <span>{isLastStep ? "Finish" : "Next"}</span>
              {!isLastStep && <span>→</span>}
            </Button>
          </div>
        </div>
      </div>
    </div>
  );

  return createPortal(modalContent, document.body);
}

interface OnboardingWelcomeToastProps {
  onStartTour: () => void;
}

export function OnboardingWelcomeToast({ onStartTour }: OnboardingWelcomeToastProps) {
  const [dismissed, setDismissed] = usePersistedToggle("ro_onboarding_dismissed", () => false);
  const [delayedVisible, setDelayedVisible] = useState(false);

  useEffect(() => {
    if (dismissed === false) {
      const timer = setTimeout(() => {
        setDelayedVisible(true);
      }, 1200);
      return () => clearTimeout(timer);
    }
  }, [dismissed]);

  const handleDismiss = () => {
    setDelayedVisible(false);
    setDismissed(true);
  };

  const handleStart = () => {
    setDelayedVisible(false);
    setDismissed(true);
    onStartTour();
  };

  if (dismissed !== false || !delayedVisible) return null;

  return (
    <aside
      aria-label="Welcome walkthrough"
      data-testid="onboarding-welcome-toast"
      className="fixed bottom-4 right-4 z-40 max-w-sm rounded-2xl border border-blue-200/80 bg-white p-4 shadow-xl shadow-blue-500/5 dark:border-blue-900/50 dark:bg-zinc-900 dark:shadow-none animate-in slide-in-from-bottom-5 duration-300"
    >
      <div className="flex items-start gap-3">
        <div className="rounded-xl bg-blue-50 p-2 text-blue-600 dark:bg-blue-950/60 dark:text-blue-400 shrink-0">
          <Compass className="h-5 w-5" />
        </div>

        <div className="flex-1 min-w-0">
          <div className="flex items-center justify-between gap-1">
            <h4 className="text-xs font-semibold text-zinc-900 dark:text-zinc-100">
              New to Control Plane?
            </h4>
            <button
              type="button"
              onClick={handleDismiss}
              data-testid="dismiss-tour-toast-button"
              aria-label="Dismiss guide notification"
              className="rounded p-0.5 text-zinc-400 hover:text-zinc-600 dark:hover:text-zinc-200"
            >
              <svg className="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                <path
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  strokeWidth={2}
                  d="M6 18L18 6M6 6l12 12"
                />
              </svg>
            </button>
          </div>

          <p className="mt-1 text-[11px] leading-relaxed text-zinc-500 dark:text-zinc-400">
            Take a 60-second interactive tour to explore machine telemetry, multi-agent workspaces,
            and quota protection.
          </p>

          <div className="mt-3 flex items-center gap-2">
            <Button
              type="button"
              variant="default"
              size="sm"
              data-testid="start-tour-toast-button"
              onClick={handleStart}
              className="h-7 px-2.5 text-xs font-medium bg-blue-600 hover:bg-blue-700 text-white dark:bg-blue-600 dark:hover:bg-blue-500"
            >
              Take quick tour
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={handleDismiss}
              className="h-7 px-2 text-xs text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200"
            >
              Later
            </Button>
          </div>
        </div>
      </div>
    </aside>
  );
}
