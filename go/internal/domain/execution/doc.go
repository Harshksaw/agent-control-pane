// Package execution will model AgentRuns (one logical run of one agent) and
// Executions (the physical run of work on one worker), plus the Leases that
// grant a worker session ownership of an execution.
//
// A stale worker must not make authoritative changes after ownership moves
// (Invariant 8). The proposed v1 never moves an Execution (a retry is a new
// one), so its id and its worker's credential are enough; a lease generation
// comes if Executions ever move between workers. See
// docs/superpowers/specs/2026-10-15-supervised-runs-design.md. Not modelled
// yet.
package execution
