// Package execution models AgentRuns (what the owner asked for: one agent,
// one task, one worker, under limits) and Executions (one physical attempt
// at a run on its worker, the thing with a worktree and processes).
//
// State changes are pure functions that return the new value, or an error
// for an illegal transition; persistence and transport apply them at the
// edge.
//
// An Execution has one possible writer: the worker instance that accepted
// it, on the worker it was dispatched to. After a restart on the same
// machine, a new instance may send one recovery end report: an end it
// verified itself, or the end an earlier instance had recorded, relayed
// unchanged. It is recorded as the recovering instance, and nothing new
// from it is accepted (failure model F4, F12). An end identical to the one
// stored, from any instance of the worker, the recovering one and later
// ones included, is acknowledged and changes nothing (D-064): the worker
// re-sends its end until it hears end_recorded. So v1 needs no Lease or
// lease generation. A retry, when one exists, is a new Execution with its
// own id.
//
// The isolation an execution was dispatched with is chosen once
// (ChooseIsolation) and kept on it, since its dispatch is re-sent on every
// hello and must not change.
//
// Liveness ("last heard") is not modelled here: it lives in the control
// plane's memory and decides only what a page shows. An execution becomes
// lost only after its deadline plus a grace period, and a late report from
// its worker still replaces lost with the true outcome. See
// docs/superpowers/specs/2026-10-15-supervised-runs-design.md §3.
package execution
