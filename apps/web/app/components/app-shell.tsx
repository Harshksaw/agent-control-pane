"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { createContext, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { Worker, WorkerUpdate } from "@ro/api-client";
import { Button, Compass, Dialog, DialogTitle, DrawerContent, PanelLeftOpen } from "@ro/ui";

import type { Account } from "@/lib/auth";
import { api } from "@/lib/api";
import { logout } from "@/lib/auth";
import { PRODUCT_NAME } from "@/lib/brand";
import { useMediaQuery } from "@/lib/hooks/use-media-query";
import { usePersistedToggle } from "@/lib/hooks/use-persisted-toggle";
import { useServiceStatus } from "@/lib/hooks/use-service-status";
import { WorkersProvider, useWorkers } from "@/lib/hooks/use-workers";
import {
  SIDEBAR_KEY,
  SIDEBAR_MIN_WIDTH_PX,
  isSidebarShortcut,
  sidebarOpenByDefault,
} from "@/lib/sidebar";
import { fleetCounts } from "@/lib/status";
import { iconOf } from "@/lib/worker-appearance";
import { isTerminalTarget } from "@/lib/workspace-layout";
import { AddWorkerModal } from "../add-worker";
import { OnboardingTour } from "./onboarding-tour";
import { RenameWorkerDialog } from "./rename-worker-dialog";
import { RevokeWorkerDialog } from "./revoke-worker-dialog";
import { RunControlLockup } from "./run-control-icon";
import { ApprovalsInbox } from "./runs/approvals-inbox";
import { RunsNavLink } from "./runs/runs-nav-link";
import { AppSidebar } from "./shell/app-sidebar";
import { CombinedStatusButton, FleetNumbers, ServiceHealthButton } from "./top-bar-status";
import { WorkerAvatar } from "./worker-avatar";

const SIDEBAR_QUERY = `(min-width: ${SIDEBAR_MIN_WIDTH_PX}px)`;
const sidebarDefault = () => sidebarOpenByDefault(window.innerWidth);

const AddWorkerContext = createContext<() => void>(() => {});
export const useAddWorker = () => useContext(AddWorkerContext);

interface AppShellProps {
  account: Account;
  currentWorkerId?: string;
  children: React.ReactNode;
  onWorkerAdded?: () => void;
  /**
   * page: a centred column. workspace: the full width, and the page area
   * fills the height so the terminal can (§11.2). focus: workspace without
   * the top bar.
   */
  layout?: "page" | "workspace" | "focus";
}

/** The signed-in frame. It provides the shared workers poll (useWorkers) to the page inside it. */
export function AppShell(props: AppShellProps) {
  return (
    <WorkersProvider>
      <Shell {...props} />
    </WorkersProvider>
  );
}

function Shell({
  account,
  currentWorkerId,
  children,
  onWorkerAdded,
  layout = "page",
}: AppShellProps) {
  const router = useRouter();
  const {
    workers,
    loaded,
    sessionsByWorker,
    refresh: loadWorkers,
    replace: replaceWorker,
  } = useWorkers();
  // The fleet numbers and the service health (§11.1): status in the top bar.
  const counts = useMemo(() => fleetCounts(workers, sessionsByWorker), [workers, sessionsByWorker]);
  const serviceStatus = useServiceStatus(layout !== "focus");
  const [switcherOpen, setSwitcherOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [showAddWorker, setShowAddWorker] = useState(false);
  const [showTour, setShowTour] = useState(false);
  const [signingOut, setSigningOut] = useState(false);
  // The sidebar (§11.1, U13): a column from 1024 px, expanded or collapsed
  // and kept per browser; below that a drawer the top bar's menu button opens.
  const wide = useMediaQuery(SIDEBAR_QUERY);
  const [sidebarOpen, setSidebarOpen] = usePersistedToggle(SIDEBAR_KEY, sidebarDefault);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [renaming, setRenaming] = useState<Worker | null>(null);
  const [revoking, setRevoking] = useState<Worker | null>(null);

  const switcherRef = useRef<HTMLDivElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const accountMenuRef = useRef<HTMLDivElement>(null);

  // Keyboard shortcut: ⌘K or Ctrl-K opens the worker switcher
  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      // Keys typed into the terminal belong to the agent; focus mode has
      // no top bar to open the switcher in.
      if (isTerminalTarget(e.target) || layout === "focus") return;
      if (isSidebarShortcut(e)) {
        e.preventDefault();
        if (wide) setSidebarOpen(!sidebarOpen);
        else setDrawerOpen((open) => !open);
        return;
      }
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setSwitcherOpen((prev) => {
          const next = !prev;
          if (next) {
            setTimeout(() => searchInputRef.current?.focus(), 50);
          }
          return next;
        });
      } else if (e.key === "Escape") {
        setSwitcherOpen(false);
        setAccountMenuOpen(false);
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [layout, wide, sidebarOpen, setSidebarOpen]);

  // Close menus on click outside
  useEffect(() => {
    const handleClickOutside = (e: MouseEvent) => {
      if (switcherRef.current && !switcherRef.current.contains(e.target as Node)) {
        setSwitcherOpen(false);
      }
      if (accountMenuRef.current && !accountMenuRef.current.contains(e.target as Node)) {
        setAccountMenuOpen(false);
      }
    };
    document.addEventListener("mousedown", handleClickOutside);
    return () => document.removeEventListener("mousedown", handleClickOutside);
  }, []);

  const handleSignOut = async () => {
    setSigningOut(true);
    try {
      await logout();
      router.push("/login");
    } catch {
      router.push("/login");
    }
  };

  const currentWorker = workers.find((w) => w.id === currentWorkerId);

  const saveRename = async (update: WorkerUpdate) => {
    if (!renaming) return;
    replaceWorker(await api.updateWorker(renaming.id, update));
    setRenaming(null);
  };

  // A revoked worker's workspace has nothing left to show, so the fleet.
  const confirmRevoke = async () => {
    if (!revoking) return;
    await api.revokeWorker(revoking.id);
    if (revoking.id === currentWorkerId) router.push("/");
    void loadWorkers();
  };

  const sidebarProps = {
    workers,
    sessionsByWorker,
    loaded,
    currentWorkerId,
    onAddWorker: () => {
      setDrawerOpen(false);
      setShowAddWorker(true);
    },
    onRename: (w: Worker) => {
      setDrawerOpen(false);
      setRenaming(w);
    },
    onRevoke: (w: Worker) => {
      setDrawerOpen(false);
      setRevoking(w);
    },
  };

  const filteredWorkers = workers.filter(
    (w) =>
      w.display_name.toLowerCase().includes(searchQuery.toLowerCase()) ||
      w.host_name.toLowerCase().includes(searchQuery.toLowerCase()) ||
      w.id.toLowerCase().includes(searchQuery.toLowerCase()),
  );

  // Workspace layouts have a fixed height, so the terminal fills the screen
  // rather than growing with its own rows; the page area scrolls instead.
  return (
    <div
      className={`bg-[var(--ro-canvas)] text-zinc-900 dark:text-zinc-100 ${
        layout === "page" ? "min-h-screen" : "flex h-dvh flex-col"
      }`}
    >
      {/* Top bar (§11.1), 56 px: where you are, fleet numbers, service health; focus mode hides it */}
      {layout !== "focus" && (
        <header className="sticky top-0 z-40 border-b border-[var(--ro-border)] bg-white/95 backdrop-blur-md dark:bg-[var(--ro-surface)]/95">
          {/* Full width with a 16 px gutter, 24 px from 1024 px (§11.1) */}
          <div className="flex h-14 w-full items-center justify-between gap-2 px-4 lg:px-6">
            {/* Left: Product link & Worker Switcher */}
            <div className="flex items-center gap-2 sm:gap-3 min-w-0">
              <button
                type="button"
                data-testid="sidebar-drawer-button"
                aria-label="Open the sidebar"
                aria-expanded={drawerOpen}
                onClick={() => setDrawerOpen(true)}
                className="-ml-1 flex h-10 w-10 shrink-0 items-center justify-center rounded-lg text-zinc-600 transition-colors hover:bg-zinc-100 hover:text-zinc-900 lg:hidden dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
              >
                <PanelLeftOpen className="h-4 w-4" aria-hidden />
              </button>
              <Link
                href="/"
                aria-label={PRODUCT_NAME}
                className="flex min-h-10 sm:min-h-8 items-center gap-2 font-semibold tracking-tight text-zinc-900 hover:opacity-90 dark:text-zinc-100 transition-opacity shrink-0"
              >
                <RunControlLockup nameClassName="hidden sm:inline" />
              </Link>

              <span className="text-zinc-300 dark:text-zinc-600">/</span>

              {/* Where you are: Fleet, or Fleet / my-vps with the worker in the ⌘K switcher. */}
              {currentWorker && (
                <>
                  <Link
                    href="/"
                    data-testid="breadcrumb-fleet"
                    className="hidden sm:inline text-xs font-semibold text-zinc-600 hover:text-zinc-900 dark:text-zinc-300 dark:hover:text-zinc-100 transition-colors"
                  >
                    Fleet
                  </Link>
                  <span className="hidden sm:inline text-zinc-300 dark:text-zinc-700">/</span>
                </>
              )}

              {/* Worker Switcher Dropdown */}
              <div className="relative min-w-0" ref={switcherRef}>
                <button
                  type="button"
                  onClick={() => {
                    const next = !switcherOpen;
                    setSwitcherOpen(next);
                    if (next) {
                      setTimeout(() => searchInputRef.current?.focus(), 50);
                    }
                  }}
                  className="flex min-h-10 sm:min-h-8 items-center gap-1.5 sm:gap-2 rounded-lg border border-zinc-300 bg-zinc-50 px-2.5 py-1.5 text-xs font-medium text-zinc-800 hover:border-blue-500 hover:bg-white dark:border-[var(--ro-border-strong)] dark:bg-[var(--ro-inset)] dark:text-zinc-100 dark:hover:border-blue-400 dark:hover:bg-[var(--ro-inset-hover)] transition-colors shadow-2xs max-w-full cursor-pointer"
                  aria-haspopup="true"
                  aria-expanded={switcherOpen}
                  data-testid="worker-switcher-button"
                >
                  {currentWorker ? (
                    <>
                      <span
                        className={`h-2 w-2 shrink-0 rounded-full ${
                          currentWorker.status === "online" ? "bg-emerald-500" : "bg-zinc-400"
                        }`}
                      />
                      <WorkerAvatar icon={iconOf(currentWorker)} size="sm" />
                      <span className="max-w-[72px] xs:max-w-[120px] sm:max-w-[200px] truncate">
                        {currentWorker.display_name}
                      </span>
                    </>
                  ) : (
                    <>
                      <span className="text-zinc-800 dark:text-zinc-100 font-semibold">Fleet</span>
                    </>
                  )}
                  <svg
                    aria-hidden="true"
                    className="h-3.5 w-3.5 text-zinc-500 dark:text-zinc-300 shrink-0"
                    fill="none"
                    viewBox="0 0 24 24"
                    stroke="currentColor"
                  >
                    <path
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      strokeWidth={2}
                      d="M19 9l-7 7-7-7"
                    />
                  </svg>
                  <kbd className="hidden rounded bg-zinc-200 px-1.5 py-0.5 text-[10px] font-mono text-zinc-700 dark:bg-[var(--ro-kbd-bg)] dark:text-zinc-200 md:inline-block">
                    ⌘K
                  </kbd>
                </button>

                {/* Worker Switcher Menu */}
                {switcherOpen && (
                  <div
                    data-testid="worker-switcher-menu"
                    className="fixed inset-x-3 top-14 mt-1 sm:absolute sm:inset-x-auto sm:left-0 sm:top-auto sm:mt-2 sm:w-80 rounded-xl border border-zinc-200 bg-white p-2.5 shadow-xl shadow-zinc-950/15 dark:border-[var(--ro-border-strong)] dark:bg-[var(--ro-surface)] z-50"
                  >
                    <div className="mb-2">
                      <input
                        ref={searchInputRef}
                        type="text"
                        placeholder="Search machines…"
                        value={searchQuery}
                        onChange={(e) => setSearchQuery(e.target.value)}
                        className="min-h-10 sm:min-h-8 w-full rounded-lg border border-zinc-300 bg-zinc-50 px-3 py-1.5 text-sm sm:text-xs text-zinc-900 placeholder:text-zinc-500 outline-none focus:border-blue-500 focus:ring-2 focus:ring-blue-500/30 dark:border-[var(--ro-border-strong)] dark:bg-[var(--ro-inset)] dark:text-zinc-100 dark:placeholder:text-zinc-400 transition-colors"
                      />
                    </div>

                    <div className="max-h-64 overflow-y-auto divide-y divide-zinc-100 dark:divide-[var(--ro-border)]">
                      <div className="py-1">
                        <Link
                          href="/"
                          onClick={() => setSwitcherOpen(false)}
                          className={`flex min-h-11 sm:min-h-9 items-center justify-between rounded-lg px-2.5 py-2 sm:py-1.5 text-xs transition-colors ${
                            !currentWorkerId
                              ? "bg-blue-50 font-semibold text-blue-700 dark:bg-blue-950/60 dark:text-blue-300"
                              : "text-zinc-800 hover:bg-zinc-100 dark:text-zinc-200 dark:hover:bg-[var(--ro-inset)]"
                          }`}
                        >
                          <span>Fleet Overview</span>
                          <span className="font-mono text-[11px] text-zinc-600 dark:text-zinc-300">
                            {workers.length} machines
                          </span>
                        </Link>
                      </div>

                      <div className="py-1">
                        {filteredWorkers.length === 0 ? (
                          <p className="px-2.5 py-3 text-center text-xs text-zinc-500 dark:text-zinc-400">
                            {workers.length === 0 ? "No machines joined yet" : "No matches found"}
                          </p>
                        ) : (
                          filteredWorkers.map((w) => (
                            <Link
                              key={w.id}
                              href={`/workers/${encodeURIComponent(w.id)}`}
                              onClick={() => setSwitcherOpen(false)}
                              className={`flex min-h-11 sm:min-h-9 items-center justify-between rounded-lg px-2.5 py-2 sm:py-1.5 text-xs transition-colors ${
                                w.id === currentWorkerId
                                  ? "bg-blue-50 font-semibold text-blue-700 dark:bg-blue-950/60 dark:text-blue-300 border-l-2 border-blue-600 dark:border-blue-400 pl-2"
                                  : "text-zinc-800 hover:bg-zinc-100 dark:text-zinc-100 dark:hover:bg-[var(--ro-inset)]"
                              }`}
                            >
                              <span className="flex items-center gap-2 truncate">
                                <span
                                  className={`h-2 w-2 shrink-0 rounded-full ${
                                    w.status === "online" ? "bg-emerald-500" : "bg-zinc-400"
                                  }`}
                                />
                                <WorkerAvatar icon={iconOf(w)} size="sm" />
                                <span className="truncate">{w.display_name}</span>
                              </span>
                              <span className="shrink-0 font-mono text-[11px] text-zinc-600 dark:text-zinc-300">
                                {w.os}/{w.architecture}
                              </span>
                            </Link>
                          ))
                        )}
                      </div>
                    </div>

                    <div className="mt-1 border-t border-zinc-100 pt-1.5 dark:border-[var(--ro-border)]">
                      <button
                        type="button"
                        onClick={() => {
                          setSwitcherOpen(false);
                          setShowAddWorker(true);
                        }}
                        className="flex min-h-11 sm:min-h-9 w-full items-center text-left rounded-lg px-2.5 py-2 sm:py-1.5 text-xs font-semibold text-blue-600 hover:bg-blue-50 dark:text-blue-400 dark:hover:bg-blue-950/40 transition-colors cursor-pointer"
                      >
                        + Add a machine…
                      </button>
                    </div>
                  </div>
                )}
              </div>

              {/* Supervised runs (Run UI §1), and the approvals inbox beside it (§5, B4). */}
              <RunsNavLink />
              <ApprovalsInbox />
            </div>

            {/* Right: fleet numbers and service health (one combined dot below 1024 px), Tour, Add Worker, account */}
            <div className="flex items-center gap-2 sm:gap-3 shrink-0">
              {loaded && (
                <span className="hidden lg:flex">
                  <FleetNumbers counts={counts} />
                </span>
              )}
              <span className="hidden lg:block">
                <ServiceHealthButton status={serviceStatus} />
              </span>
              <span className="lg:hidden">
                <CombinedStatusButton counts={counts} status={serviceStatus} />
              </span>

              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="nav-tour-button"
                aria-label="Start interactive tour"
                onClick={() => setShowTour(true)}
                className="min-h-10 sm:min-h-8 gap-1.5 px-2.5 text-xs text-zinc-700 hover:text-zinc-950 dark:text-zinc-300 dark:hover:text-zinc-50"
              >
                <Compass className="h-4 w-4 text-blue-500 dark:text-blue-400 shrink-0" />
                <span className="hidden sm:inline">Tour</span>
              </Button>

              <Button
                type="button"
                variant="secondary"
                size="sm"
                data-testid="header-add-worker-button"
                aria-label="Add Worker"
                onClick={() => setShowAddWorker(true)}
                className="hidden lg:inline-flex min-h-10 sm:min-h-8 gap-1 px-2.5 sm:px-3 text-xs font-semibold hover:border-blue-500 hover:text-blue-600 dark:hover:border-blue-400 dark:hover:text-blue-300"
              >
                {/* The spaces keep the text "+ Add Worker" while narrow screens show less. */}
                <span>+</span> <span className="hidden xs:inline">Add</span>{" "}
                <span className="hidden sm:inline">Worker</span>
              </Button>

              {/* Account Menu Popover */}
              <div className="relative" ref={accountMenuRef}>
                <button
                  type="button"
                  data-testid="account-menu-button"
                  onClick={() => setAccountMenuOpen((prev) => !prev)}
                  className="flex min-h-10 sm:min-h-8 items-center gap-1.5 sm:gap-2 rounded-full border border-zinc-300 bg-white py-1 pl-2.5 pr-2 text-xs font-medium text-zinc-800 hover:bg-zinc-50 hover:border-zinc-400 dark:border-[var(--ro-border-strong)] dark:bg-[var(--ro-inset)] dark:text-zinc-100 dark:hover:bg-[var(--ro-inset-hover)] transition-colors cursor-pointer"
                  aria-haspopup="true"
                  aria-expanded={accountMenuOpen}
                  aria-label={`Account: ${account.email}`}
                >
                  <span className="h-2 w-2 shrink-0 rounded-full bg-emerald-500" aria-hidden />
                  {/* Below 640 px the bar has no room for it: the menu names the account. */}
                  <span className="hidden sm:inline sm:max-w-[180px] truncate font-mono text-[11px]">
                    {account.email}
                  </span>
                  <svg
                    aria-hidden="true"
                    className="h-3.5 w-3.5 text-zinc-500 dark:text-zinc-300 shrink-0"
                    fill="none"
                    viewBox="0 0 24 24"
                    stroke="currentColor"
                  >
                    <path
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      strokeWidth={2}
                      d="M19 9l-7 7-7-7"
                    />
                  </svg>
                </button>

                {accountMenuOpen && (
                  <div className="absolute right-0 mt-2 w-[calc(100vw-1.5rem)] max-w-xs sm:w-80 rounded-xl border border-zinc-200 bg-white p-3 shadow-xl shadow-zinc-950/15 dark:border-[var(--ro-border-strong)] dark:bg-[var(--ro-surface)] z-50">
                    <div className="border-b border-zinc-100 pb-2.5 dark:border-[var(--ro-border)]">
                      <p className="text-xs font-medium text-zinc-500 dark:text-zinc-300">
                        Account
                      </p>
                      <p className="font-mono text-xs text-zinc-900 dark:text-zinc-100 truncate mt-0.5">
                        {account.email}
                      </p>
                    </div>

                    <div className="pt-2">
                      <button
                        type="button"
                        data-testid="sign-out-button"
                        onClick={handleSignOut}
                        disabled={signingOut}
                        className="flex min-h-10 sm:min-h-8 w-full items-center text-left rounded-lg px-2.5 py-1.5 text-xs font-medium text-rose-600 hover:bg-rose-50 dark:text-rose-400 dark:hover:bg-rose-950/40 transition-colors disabled:opacity-50 cursor-pointer"
                      >
                        {signingOut ? "Signing out…" : "Sign out"}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            </div>
          </div>
        </header>
      )}

      {/* Sidebar (§11.1, U13) beside the page area; focus mode hides it */}
      <div className={layout === "page" ? "flex" : "flex min-h-0 flex-1"}>
        {layout !== "focus" && (
          <aside
            data-testid="app-sidebar-column"
            className={`hidden shrink-0 border-r border-zinc-200 bg-white/60 lg:block dark:border-zinc-800 dark:bg-zinc-900/40 ${
              sidebarOpen === false ? "w-14" : "w-60"
            } ${layout === "page" ? "sticky top-12 h-[calc(100dvh-3rem)] self-start" : ""}`}
          >
            <AppSidebar
              {...sidebarProps}
              collapsed={sidebarOpen === false}
              onToggleCollapsed={() => setSidebarOpen(sidebarOpen === false)}
            />
          </aside>
        )}

        <AddWorkerContext.Provider value={() => setShowAddWorker(true)}>
          <main
            className={
              layout === "page"
                ? "min-w-0 flex-1 px-4 py-4 sm:py-8 lg:px-6"
                : layout === "workspace"
                  ? "flex min-w-0 min-h-0 flex-1 flex-col overflow-y-auto px-4 py-3 sm:py-4 lg:px-6"
                  : "flex min-w-0 min-h-0 flex-1 flex-col"
            }
          >
            {children}
          </main>
        </AddWorkerContext.Provider>
      </div>

      {/* Below 1024 px the sidebar is a drawer; it closes on Esc and on navigation */}
      <Dialog open={drawerOpen && wide === false} onOpenChange={setDrawerOpen}>
        <DrawerContent data-testid="sidebar-drawer" aria-describedby={undefined}>
          <DialogTitle className="sr-only">Workers</DialogTitle>
          <AppSidebar {...sidebarProps} collapsed={false} onNavigate={() => setDrawerOpen(false)} />
        </DrawerContent>
      </Dialog>

      {renaming && (
        <RenameWorkerDialog
          worker={renaming}
          open
          onOpenChange={(open) => {
            if (!open) setRenaming(null);
          }}
          onSave={saveRename}
        />
      )}
      <RevokeWorkerDialog
        open={revoking !== null}
        onOpenChange={(open) => {
          if (!open) setRevoking(null);
        }}
        onConfirm={confirmRevoke}
      />

      {/* Add Worker Modal */}
      <AddWorkerModal
        isOpen={showAddWorker}
        onClose={() => {
          setShowAddWorker(false);
          void loadWorkers();
          onWorkerAdded?.();
        }}
      />

      {/* Interactive Onboarding Tour */}
      <OnboardingTour
        isOpen={showTour}
        onClose={() => setShowTour(false)}
        isWorkspace={Boolean(currentWorkerId)}
      />
    </div>
  );
}
