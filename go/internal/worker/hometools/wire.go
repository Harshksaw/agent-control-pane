// Package hometools gives the Home agent its tools (D-046, spec
// docs/superpowers/specs/2026-10-24-home-agent-design.md §4.3-§4.5).
//
// Two copies of ro-worker take part. The daemon listens on the Home socket
// in its state directory (Server) and answers each tool call: the worker's
// projects and agents itself (Tools), and opening or ending an agent through
// the control plane (Commands). `ro-worker mcp`, which the Home agent starts
// as its MCP server, keeps no state: each tool call is one connection to the
// socket (Call), and its answer is the tool's result (ServeMCP).
//
// The socket carries one JSON line each way after the token line: a Request
// and its Response. It is internal to one binary, so it is not part of the
// protobuf contract.
package hometools

import "encoding/json"

// Files in the worker's state directory.
const (
	// SocketFile is the Home socket, 0600 in the 0700 state directory.
	SocketFile = "home.sock"
	// TokenFile holds the current Home token: 32 random bytes, hex, 0600,
	// renewed at each Home start.
	TokenFile = "home-token"
)

// The tools, as the Home agent sees them in the `run_control` server.
const (
	ToolListProjects  = "list_projects"
	ToolListAgents    = "list_agents"
	ToolOpenAgent     = "open_agent"
	ToolEndAgent      = "end_agent"
	ToolRequestStatus = "request_status"
)

// hello is the first line a client sends.
type hello struct {
	Token string `json:"token"`
}

// Request is one tool call on the socket.
type Request struct {
	Tool string          `json:"tool"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Response answers a Request: a Result, or an Error in words for the Home
// agent.
type Response struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Tool arguments.

// OpenArgs are open_agent's arguments.
type OpenArgs struct {
	Folder string `json:"folder" jsonschema:"the project's folder: absolute, or starting with ~/"`
	Agent  string `json:"agent" jsonschema:"the agent to open: claude-code, codex or opencode"`
}

// EndArgs are end_agent's arguments.
type EndArgs struct {
	SessionID string `json:"session_id" jsonschema:"the agent's session id, from list_agents"`
	Reason    string `json:"reason" jsonschema:"why, in a sentence the owner reads before choosing; at most 200 characters"`
}

// StatusArgs are request_status's arguments.
type StatusArgs struct {
	RequestID string `json:"request_id" jsonschema:"the request_id open_agent or end_agent answered"`
}

// Tool results.

// Projects is list_projects' result.
type Projects struct {
	Root      string    `json:"root"`
	Projects  []Project `json:"projects"`
	Truncated bool      `json:"truncated,omitempty" jsonschema:"more folders exist than are listed"`
}

// Project is one folder under the projects root.
type Project struct {
	Path string `json:"path"`
	Git  bool   `json:"git"`
	// The fields below are set for a git repository whose state git could
	// tell.
	GitUnavailable bool    `json:"git_unavailable,omitempty" jsonschema:"git could not safely tell this repository's state"`
	Branch         string  `json:"branch,omitempty"`
	Changes        int     `json:"uncommitted_changes,omitempty" jsonschema:"paths with uncommitted changes, untracked ones included"`
	Ahead          int32   `json:"ahead,omitempty"`
	Behind         int32   `json:"behind,omitempty"`
	HasUpstream    bool    `json:"has_upstream,omitempty"`
	LastCommit     *Commit `json:"last_commit,omitempty"`
	// Agents are the sessions of agents running in the folder or below it.
	Agents []string `json:"agents,omitempty" jsonschema:"session ids of the agents running in this folder or below it"`
}

// Commit is a project's last commit.
type Commit struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
	Time    string `json:"time" jsonschema:"RFC 3339"`
}

// Agents is list_agents' result.
type Agents struct {
	Agents []Agent `json:"agents"`
}

// Agent is one running agent on this worker.
type Agent struct {
	SessionID  string `json:"session_id,omitempty" jsonschema:"empty until Run Control has assigned one"`
	Agent      string `json:"agent"`
	Folder     string `json:"folder"`
	Slot       string `json:"slot" jsonschema:"main, extra or home (this agent)"`
	State      string `json:"state" jsonschema:"starting, running or exited"`
	LastOutput string `json:"last_output,omitempty" jsonschema:"when it last wrote to its terminal, RFC 3339"`
	Started    string `json:"started,omitempty" jsonschema:"RFC 3339"`
}

// Status is the result of open_agent, end_agent and request_status.
type Status struct {
	RequestID string `json:"request_id"`
	State     string `json:"state" jsonschema:"pending, awaiting_owner, done, refused, denied or expired"`
	Reason    string `json:"reason,omitempty" jsonschema:"when refused: a code such as folder_in_use, limit or busy"`
	Detail    string `json:"detail,omitempty"`
	SessionID string `json:"session_id,omitempty" jsonschema:"when done: the session opened or ended"`
}
