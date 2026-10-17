// Package coder drives an ACP agent with github.com/coder/acp-go-sdk.
//
// The Coder SDK has no subprocess support: NewClientSideConnection takes an
// io.Writer and io.Reader and nothing else. Process lifecycle here is
// therefore harness code, written the way the SDK's own example client does
// it (plain exec.Cmd, no process group, Process.Kill to stop), so the matrix
// measures what a straightforward Coder integration gets.
package coder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"

	acp "github.com/coder/acp-go-sdk"

	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/harness"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/wire"
)

// Driver implements harness.Driver.
type Driver struct{}

func (Driver) Name() string   { return "coder" }
func (Driver) Module() string { return "github.com/coder/acp-go-sdk v0.13.5" }

// Start implements harness.Driver.
func (Driver) Start(ctx context.Context, spec harness.AgentSpec, hooks harness.Hooks) (harness.Conn, error) {
	cmd := exec.Command(spec.Executable, spec.Args...)
	cmd.Dir = spec.Dir
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	cmd.Stderr = spec.Stderr
	if cmd.Stderr == nil {
		cmd.Stderr = io.Discard
	}
	// Explicit os.Pipe pairs rather than StdoutPipe: exec.Cmd.Wait closes a
	// StdoutPipe as soon as the child exits, which can race the SDK's reader.
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout = inR, outW
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{inR, inW, outR, outW} {
			_ = f.Close()
		}
		return nil, err
	}
	_ = inR.Close()
	_ = outW.Close()

	tap := wire.NewTap()
	stdin := tap.Writer(inW)
	stdout := tap.Reader(outR)
	conn := acp.NewClientSideConnection(&client{hooks: hooks}, stdin, stdout)
	conn.SetLogger(discardLogger())

	c := &cconn{cmd: cmd, conn: conn, stdin: stdin, stdout: stdout, tap: tap, exited: make(chan struct{})}
	go func() {
		c.waitErr = cmd.Wait()
		close(c.exited)
	}()
	return c, nil
}

type cconn struct {
	cmd     *exec.Cmd
	conn    *acp.ClientSideConnection
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	tap     *wire.Tap
	exited  chan struct{}
	waitErr error

	closeOnce sync.Once
}

func (c *cconn) AgentPID() int  { return c.cmd.Process.Pid }
func (c *cconn) Tap() *wire.Tap { return c.tap }
func (c *cconn) Lifecycle() string {
	return "harness exec.Cmd (no process group, as in the SDK example) + Shutdown emulated as close stdin, wait, Process.Kill (direct child only)"
}

func (c *cconn) Initialize(ctx context.Context) (harness.InitResult, error) {
	resp, err := c.conn.Initialize(ctx, acp.InitializeRequest{
		ProtocolVersion:    acp.ProtocolVersionNumber,
		ClientInfo:         &acp.Implementation{Name: "acp-spike-coder", Version: "0.1.0"},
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
		return "agent:" + m.Agent.Id
	case m.Terminal != nil:
		return "terminal:" + m.Terminal.Id
	case m.EnvVar != nil:
		return "env_var:" + m.EnvVar.Id
	default:
		b, _ := json.Marshal(m)
		return "other:" + string(b)
	}
}

func (c *cconn) NewSession(ctx context.Context, cwd string) (harness.SessionResult, error) {
	resp, err := c.conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}})
	if err != nil {
		return harness.SessionResult{}, err
	}
	b, _ := json.Marshal(resp)
	return harness.SessionResult{SessionID: string(resp.SessionId), Decoded: b}, nil
}

func (c *cconn) Prompt(ctx context.Context, sessionID, text string) (harness.PromptResult, error) {
	resp, err := c.conn.Prompt(ctx, acp.PromptRequest{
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
	return c.conn.Cancel(ctx, acp.CancelNotification{SessionId: acp.SessionId(sessionID)})
}

// Shutdown: close stdin, wait for exit within ctx, then SIGKILL the direct
// child. The SDK offers nothing here; this is the obvious integration.
func (c *cconn) Shutdown(ctx context.Context) error {
	c.closeStdin()
	select {
	case <-c.exited:
	case <-ctx.Done():
		_ = c.cmd.Process.Kill()
		<-c.exited
		c.closeStdout()
		return fmt.Errorf("coder: graceful exit timed out, killed pid %d: %w", c.cmd.Process.Pid, context.Cause(ctx))
	}
	c.closeStdout()
	var ee *exec.ExitError
	if errors.As(c.waitErr, &ee) {
		return nil // non-zero exit after stdin close is still a stop
	}
	return c.waitErr
}

// ForceStop: Process.Kill, which signals only the direct child.
func (c *cconn) ForceStop() error {
	c.closeStdin()
	err := c.cmd.Process.Kill()
	<-c.exited
	c.closeStdout()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func (c *cconn) closeStdin() { c.closeOnce.Do(func() { _ = c.stdin.Close() }) }

// closeStdout releases our read end once the child is gone. Descendants that
// inherited the agent's stdout would otherwise keep the SDK reader blocked.
func (c *cconn) closeStdout() { _ = c.stdout.Close() }

// client implements acp.Client. The Coder interface requires the filesystem
// and terminal methods even though this client advertises neither; they
// return method-not-found.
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

func (c *client) ReadTextFile(context.Context, acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, acp.NewMethodNotFound(acp.ClientMethodFsReadTextFile)
}

func (c *client) WriteTextFile(context.Context, acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, acp.NewMethodNotFound(acp.ClientMethodFsWriteTextFile)
}

func (c *client) CreateTerminal(context.Context, acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalCreate)
}

func (c *client) KillTerminal(context.Context, acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalKill)
}

func (c *client) TerminalOutput(context.Context, acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalOutput)
}

func (c *client) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalRelease)
}

func (c *client) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, acp.NewMethodNotFound(acp.ClientMethodTerminalWaitForExit)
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
	case x.Plan != nil, x.PlanUpdate != nil, x.PlanRemoved != nil:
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
	default:
		u.Kind = "unknown"
	}
	return u
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
