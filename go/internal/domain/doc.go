// Package domain is the root of the product's domain model.
//
// Rules for everything under domain/:
//   - Pure Go types and rules only. No PostgreSQL, HTTP, WebSocket, protobuf,
//     Docker, Temporal, or agent-vendor imports. golangci-lint (depguard)
//     enforces this.
//   - Domain packages may import each other and internal/platform/{ids,clock}.
//   - Persistence and transport translate to and from these types at the edge.
//
// The conceptual hierarchy is Project > Objective > WorkUnit > AgentRun >
// Execution. See docs/architecture/state-model.md.
package domain
