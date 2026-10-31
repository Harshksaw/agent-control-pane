package hometools

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
)

// instructions is what the MCP server tells the agent about itself, a short
// form of the Home brief (internal/worker/home/brief.md).
const instructions = `Run Control's tools for the Home agent of this machine. list_projects and list_agents read the machine. open_agent opens an agent in a project, and end_agent asks the owner to end one: give a reason they can judge in one line. request_status says what became of either. Do not edit project files yourself: open an agent there instead.`

// NewMCPServer returns the Home agent's MCP server, named agents.HomeServer.
// Each tool call is one call on the Home socket in stateDir (Call); the
// server keeps no state.
func NewMCPServer(stateDir, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: agents.HomeServer, Version: version}, &mcp.ServerOptions{
		Instructions: instructions,
		// No logging capability: the server has nothing to log to the agent.
		Capabilities: &mcp.ServerCapabilities{},
	})
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	no := false
	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolListProjects,
		Description: "Every project under the projects root: its path; for a git repository its branch, uncommitted changes, commits ahead of and behind its upstream, and last commit; and the session ids of agents running in it.",
		Annotations: readOnly,
	}, call[struct{}, Projects](stateDir, ToolListProjects))
	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolListAgents,
		Description: "The agents running on this machine: session id, agent, folder, tab (main, extra, or home for you), state, and when each started and last wrote to its terminal.",
		Annotations: readOnly,
	}, call[struct{}, Agents](stateDir, ToolListAgents))
	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolOpenAgent,
		Description: "Open an agent in a project folder. A new tab appears in the owner's dashboard, with nothing typed into it. Answers pending with a request_id, or refused with a reason such as folder_in_use, limit or not_installed.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &no},
	}, call[OpenArgs, Status](stateDir, ToolOpenAgent))
	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolEndAgent,
		Description: "Ask to end a running agent. The owner decides in the dashboard, so the reason must let them judge in one line. Answers awaiting_owner with a request_id, or refused.",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: &no},
	}, call[EndArgs, Status](stateDir, ToolEndAgent))
	mcp.AddTool(s, &mcp.Tool{
		Name:        ToolRequestStatus,
		Description: "What became of an open_agent or end_agent: pending, awaiting_owner, done (with the session id), refused, denied (the owner kept the agent) or expired (the owner did not answer within 5 minutes; nothing ended).",
		Annotations: readOnly,
	}, call[StatusArgs, Status](stateDir, ToolRequestStatus))
	return s
}

// call makes a tool handler that passes its arguments to the worker and
// its answer back.
func call[In, Out any](stateDir, tool string) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var out Out
		raw, err := Call(ctx, stateDir, tool, in)
		if err != nil {
			return nil, out, err
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, out, err
		}
		return nil, out, nil
	}
}
