// Package caelis drives an ACP agent with github.com/caelis-labs/acp-go-sdk.
//
// Process lifecycle is the SDK's own: stdio.Start launches the agent in a new
// process group (Setpgid), and Process.Shutdown closes stdin, waits within
// the caller's deadline, then SIGKILLs the process group and waits for it to
// empty. The only harness addition is a wire tap between the SDK connection
// and the pipes, which is why this uses stdio.Start plus
// NewClientSideConnectionWithOptions instead of the one-call StartClient.
package caelis

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	acp "github.com/caelis-labs/acp-go-sdk"
	"github.com/caelis-labs/acp-go-sdk/transport/stdio"

	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/harness"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/proctree"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/wire"
)

// Driver implements harness.Driver.
type Driver struct{}

func (Driver) Name() string { return "caelis" }
func (Driver) Module() string {
	return "github.com/caelis-labs/acp-go-sdk v1.5.0 (schema " + acp.SchemaArtifactVersion + ")"
}

// Start implements harness.Driver.
func (Driver) Start(ctx context.Context, spec harness.AgentSpec, hooks harness.Hooks) (harness.Conn, error) {
	stderr := spec.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	// stdio.Process does not expose the child PID, so the harness tags the
	// child's environment and finds it in /proc (proctree.ChildWithEnv).
	token := proctree.NewToken()
	env := spec.Env
	if env == nil {
		env = os.Environ()
	}
	env = append(append([]string(nil), env...), token)
	proc, err := stdio.Start(ctx, stdio.Command{
		Executable: spec.Executable,
		Args:       spec.Args,
		Dir:        spec.Dir,
		Env:        env,
		Stderr:     stderr,
	})
	if err != nil {
		return nil, err
	}
	tap := wire.NewTap()
	conn, err := acp.NewClientSideConnectionWithOptions(&client{hooks: hooks},
		tap.Writer(proc.Input()), tap.Reader(proc.Output()), acp.ConnectionOptions{})
	if err != nil {
		_ = proc.Close()
		return nil, err
	}
	pid, _ := proctree.ChildWithEnv(token)
	return &cconn{cp: &stdio.ClientProcess{Connection: conn, Process: proc}, tap: tap, pid: pid}, nil
}

type cconn struct {
	cp  *stdio.ClientProcess
	tap *wire.Tap
	pid int
}

func (c *cconn) AgentPID() int  { return c.pid }
func (c *cconn) Tap() *wire.Tap { return c.tap }
func (c *cconn) Lifecycle() string {
	return "SDK stdio.Start (Setpgid) + ClientProcess.Shutdown (close stdin, wait, SIGKILL process group, wait for group empty) / ClientProcess.Close (immediate group SIGKILL)"
}

func (c *cconn) Initialize(ctx context.Context) (harness.InitResult, error) {
	resp, err := c.cp.Connection.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion:    acp.ProtocolVersion(acp.WireProtocolVersion),
		ClientInfo:         &acp.Implementation{Name: "acp-spike-caelis", Version: "0.1.0"},
		ClientCapabilities: acp.ClientCapabilities{}, // no fs, no terminal
	})
	if err != nil {
		return harness.InitResult{}, err
	}
	r := harness.InitResult{ProtocolVersion: int(resp.ProtocolVersion), AuthMethods: []string{}}
	if resp.AgentInfo != nil {
		r.AgentName, r.AgentVersion = resp.AgentInfo.Name, resp.AgentInfo.Version
	}
	for _, m := range resp.AuthMethods {
		r.AuthMethods = append(r.AuthMethods, describeAuth(m))
	}
	r.Decoded, _ = json.Marshal(resp)
	return r, nil
}

func describeAuth(m acp.AuthMethod) string {
	switch {
	case m.Agent != nil:
		return "agent:" + string(m.Agent.Id)
	case m.Terminal != nil:
		return "terminal:" + string(m.Terminal.Id)
	default:
		b, _ := json.Marshal(m)
		return "other:" + string(b)
	}
}

func (c *cconn) NewSession(ctx context.Context, cwd string) (harness.SessionResult, error) {
	resp, err := c.cp.Connection.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}})
	if err != nil {
		return harness.SessionResult{}, err
	}
	b, _ := json.Marshal(resp)
	return harness.SessionResult{SessionID: string(resp.SessionId), Decoded: b}, nil
}

func (c *cconn) Prompt(ctx context.Context, sessionID, text string) (harness.PromptResult, error) {
	resp, err := c.cp.Connection.Prompt(ctx, acp.PromptRequest{
		SessionId: acp.SessionId(sessionID),
		Prompt:    []acp.ContentBlock{acp.TextBlock(text)},
	})
	if err != nil {
		return harness.PromptResult{}, err
	}
	b, _ := json.Marshal(resp)
	return harness.PromptResult{StopReason: string(resp.StopReason), Decoded: b}, nil
}

func (c *cconn) Cancel(ctx context.Context, sessionID string) error {
	return c.cp.Connection.Cancel(ctx, acp.CancelNotification{SessionId: acp.SessionId(sessionID)})
}

func (c *cconn) Shutdown(ctx context.Context) error { return c.cp.Shutdown(ctx) }
func (c *cconn) ForceStop() error                   { return c.cp.Close() }

// client implements acp.Client: only the two baseline methods. No optional
// filesystem or terminal interface is implemented, and none is advertised.
type client struct{ hooks harness.Hooks }

var _ acp.Client = (*client)(nil)

func (c *client) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	req := harness.PermissionRequest{SessionID: string(p.SessionId), ToolCallID: string(p.ToolCall.ToolCallId)}
	if p.ToolCall.Title != nil {
		req.Title = *p.ToolCall.Title
	}
	for _, o := range p.Options {
		req.Options = append(req.Options, harness.PermissionOption{ID: string(o.OptionId), Kind: string(o.Kind), Name: o.Name})
	}
	d := c.hooks.OnPermission(ctx, req)
	if d.Cancelled {
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
	}
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(acp.PermissionOptionId(d.OptionID))}, nil
}

func (c *client) SessionUpdate(ctx context.Context, n acp.SessionNotification) error {
	c.hooks.OnUpdate(ctx, convertUpdate(n))
	return nil
}

func convertUpdate(n acp.SessionNotification) harness.Update {
	u := harness.Update{SessionID: string(n.SessionId)}
	x := n.Update
	switch {
	case x.AgentMessageChunk != nil:
		u.Kind = "agent_message_chunk"
		if x.AgentMessageChunk.Content.Text != nil {
			u.Text = x.AgentMessageChunk.Content.Text.Text
		}
	case x.AgentThoughtChunk != nil:
		u.Kind = "agent_thought_chunk"
	case x.UserMessageChunk != nil:
		u.Kind = "user_message_chunk"
	case x.ToolCall != nil:
		u.Kind = "tool_call"
		u.ToolCallID = string(x.ToolCall.ToolCallId)
		u.Status = string(x.ToolCall.Status)
	case x.ToolCallUpdate != nil:
		u.Kind = "tool_call_update"
		u.ToolCallID = string(x.ToolCallUpdate.ToolCallId)
		if x.ToolCallUpdate.Status != nil {
			u.Status = string(*x.ToolCallUpdate.Status)
		}
	case x.Plan != nil:
		u.Kind = "plan"
	case x.AvailableCommandsUpdate != nil:
		u.Kind = "available_commands_update"
		u.Text = fmt.Sprintf("%d commands", len(x.AvailableCommandsUpdate.AvailableCommands))
	case x.CurrentModeUpdate != nil:
		u.Kind = "current_mode_update"
	case x.ConfigOptionUpdate != nil:
		u.Kind = "config_option_update"
	case x.SessionInfoUpdate != nil:
		u.Kind = "session_info_update"
	case x.UsageUpdate != nil:
		u.Kind = "usage_update"
		b, _ := json.Marshal(x.UsageUpdate)
		u.Text = string(b)
	case x.Notice != nil:
		u.Kind = "notice"
	case x.CompactionUpdate != nil, x.CompactionSummaryChunk != nil:
		u.Kind = "compaction"
	default:
		u.Kind = "unknown"
	}
	return u
}
