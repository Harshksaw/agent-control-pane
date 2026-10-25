// Package approval models the times an agent asked before acting
// (ApprovalRequests) and the typed policy that decides which tool calls are
// allowed, denied or sent to a human.
//
// ACP permission is cooperative: the agent decides when to ask. On the host
// the policy is therefore advisory; it governs what the agent asks about and
// the record shows every answer, but it cannot stop an action that was never
// asked about. Only container isolation enforces anything. The policy is
// pure and compares paths as written; on a host the worker resolves
// symlinks before it classifies, and a link swapped in after that check is
// not seen. See
// docs/superpowers/specs/2026-10-15-supervised-runs-design.md §6.
//
// v1 answers "this once" only. There is no "always" grant, so a request never
// decides a later one.
package approval
