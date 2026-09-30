import { SystemStatusPanel } from "./system-status";

// Future routes: /projects, /projects/[id], /objectives, /objectives/[id],
// /workers, /workers/[id], /approvals. Not created until they have content.
export default function HomePage() {
  return (
    <main className="mx-auto max-w-md px-4 py-16">
      <h1 className="text-2xl font-semibold tracking-tight">Remote Orchestrator</h1>
      <p className="mt-1 text-sm text-zinc-500">System status</p>
      <SystemStatusPanel />
    </main>
  );
}
