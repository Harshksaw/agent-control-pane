// Package execution will model AgentRuns (one logical run of one agent) and
// Executions (the physical run of work on one worker), plus the Leases that
// grant a worker session ownership of an execution.
//
// Leases will carry a monotonically increasing generation (fencing token) so a
// stale worker cannot make authoritative changes after ownership moves
// (Invariant 8). Not modelled yet.
package execution
