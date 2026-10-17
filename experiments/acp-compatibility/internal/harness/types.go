// Package harness holds the SDK-neutral part of the ACP spike: the scenario
// definitions, the event recorder, the permission broker and the evidence
// types. Each Go SDK supplies a thin Driver (client/coder, client/caelis)
// that translates between its own generated types and these.
package harness

import (
	"context"
	"encoding/json"
	"io"

	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/wire"
)

// AgentSpec says how to launch an agent subprocess.
type AgentSpec struct {
	Executable string
	Args       []string
	Dir        string
	Env        []string // nil means inherit
	Stderr     io.Writer
}

// Driver is implemented once per SDK.
type Driver interface {
	// Name is "coder" or "caelis".
	Name() string
	// Module is the SDK module path and version.
	Module() string
	// Start launches the agent and connects a client to it. Callbacks from
	// the agent go to hooks.
	Start(ctx context.Context, spec AgentSpec, hooks Hooks) (Conn, error)
}

// Hooks receive agent-to-client traffic in SDK-neutral form.
type Hooks interface {
	OnUpdate(ctx context.Context, u Update)
	OnPermission(ctx context.Context, r PermissionRequest) PermissionDecision
}

// Conn is one live client connection to one agent process.
type Conn interface {
	AgentPID() int
	Tap() *wire.Tap
	Initialize(ctx context.Context) (InitResult, error)
	NewSession(ctx context.Context, cwd string) (SessionResult, error)
	Prompt(ctx context.Context, sessionID, text string) (PromptResult, error)
	// Cancel sends the session/cancel notification.
	Cancel(ctx context.Context, sessionID string) error
	// Shutdown is the SDK's (or, for Coder, the harness's emulated) graceful
	// stop: close stdin, wait within ctx, then force.
	Shutdown(ctx context.Context) error
	// ForceStop is the SDK-native immediate stop.
	ForceStop() error
	// Lifecycle describes what Shutdown/ForceStop actually do, for the report.
	Lifecycle() string
}

// Update is one session/update notification.
type Update struct {
	SessionID  string `json:"sessionId"`
	Kind       string `json:"kind"`
	Text       string `json:"text,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
	Status     string `json:"status,omitempty"`
}

// PermissionOption is one choice offered by the agent.
type PermissionOption struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// PermissionRequest is a session/request_permission call.
type PermissionRequest struct {
	SessionID  string             `json:"sessionId"`
	ToolCallID string             `json:"toolCallId"`
	Title      string             `json:"title,omitempty"`
	Options    []PermissionOption `json:"options"`
}

// PermissionDecision is the client's answer. Cancelled wins over OptionID.
type PermissionDecision struct {
	Cancelled bool   `json:"cancelled"`
	OptionID  string `json:"optionId,omitempty"`
}

// InitResult is what initialize negotiated.
type InitResult struct {
	ProtocolVersion int             `json:"protocolVersion"`
	AgentName       string          `json:"agentName,omitempty"`
	AgentVersion    string          `json:"agentVersion,omitempty"`
	AuthMethods     []string        `json:"authMethods"`
	Decoded         json.RawMessage `json:"decoded"` // SDK struct re-marshalled
}

// SessionResult is what session/new returned.
type SessionResult struct {
	SessionID string          `json:"sessionId"`
	Decoded   json.RawMessage `json:"decoded"`
}

// PromptResult is the session/prompt response.
type PromptResult struct {
	StopReason string          `json:"stopReason"`
	Decoded    json.RawMessage `json:"decoded"`
}
