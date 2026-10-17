// Package supervisor starts, contains and stops the processes of one
// execution, and verifies that they are gone (design §5). Process state is
// disposable; nothing here is authoritative.
//
// The agent is started by our own launcher, never by an SDK, so the worker
// owns its PID. Every process gets RO_EXECUTION_ID in its environment: it
// labels what belongs to an execution, and a process group found after a
// worker restart is only signalled after that tag is confirmed, so a reused
// PGID is never killed.
//
// Containment kinds:
//   - SystemdScope (Linux): one transient user scope per execution, with
//     RuntimeMaxSec as the backstop deadline and TimeoutStopSec as the stop
//     window. A stop is verified once the scope's cgroup is empty.
//   - ProcessGroup: the labelled fallback for hosts without a user systemd
//     manager. A child that leaves the group survives a group kill, so its
//     stops are always reported as unverified, with the leftover PIDs.
//
// ForHost picks between them and says whether managed runs may be offered
// (Capability).
package supervisor
