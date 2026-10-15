//go:build linux

// Command mockagent is a deterministic ACP v1 agent over stdio, built with
// github.com/caelis-labs/acp-go-sdk. It has no model: the prompt text selects
// a scripted scenario.
//
// Prompt grammar: "scenario:<name> key=value ..."
//
//	reply       chunks=N            stream N agent_message_chunk updates
//	tool                            tool_call + two tool_call_update updates
//	permission  count=N ctx=detached|turn
//	                                N permission requests in one turn; the
//	                                reply reports every outcome. ctx=turn makes
//	                                the request use the prompt context, so the
//	                                SDK withdraws it when session/cancel arrives
//	long-child  pidfile=PATH [ignore-cancel=1]
//	                                start two `sleep 300` children (one in the
//	                                agent's process group, one in its own),
//	                                record their PIDs, and wait. On
//	                                session/cancel kill both and end the turn
//	                                with stopReason cancelled, unless
//	                                ignore-cancel=1, in which case ignore
//	                                cancel, SIGTERM and stdin EOF entirely.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	acp "github.com/caelis-labs/acp-go-sdk"
	"github.com/caelis-labs/acp-go-sdk/transport/stdio"
)

// ChildMarker is set in the environment of every child the mock starts.
const ChildMarker = "ACP_SPIKE_MOCK_CHILD=1"

type agent struct {
	sessions atomic.Uint64
	stubborn atomic.Bool
}

var _ acp.Agent = (*agent)(nil)

func (a *agent) Initialize(_ context.Context, req acp.InitializeRequest) (acp.InitializeResponse, error) {
	log.Printf("initialize: client protocolVersion=%d fs.read=%v fs.write=%v terminal=%v",
		req.ProtocolVersion, req.ClientCapabilities.Fs.ReadTextFile, req.ClientCapabilities.Fs.WriteTextFile, req.ClientCapabilities.Terminal)
	return acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersion(acp.WireProtocolVersion),
		AgentInfo:       &acp.Implementation{Name: "acp-spike-mockagent", Version: "0.1.0"},
		AgentCapabilities: acp.AgentCapabilities{
			LoadSession: false,
		},
		AuthMethods: []acp.AuthMethod{},
	}, nil
}

func (a *agent) NewSession(_ context.Context, req acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	n := a.sessions.Add(1)
	return acp.NewSessionResponse{SessionId: acp.SessionId("mock-session-" + strconv.FormatUint(n, 10))}, nil
}

func (a *agent) Cancel(_ context.Context, req acp.CancelNotification) error {
	// The SDK already cancels the running Prompt's context for this session.
	log.Printf("session/cancel received for %s (stubborn=%v)", req.SessionId, a.stubborn.Load())
	return nil
}

func (a *agent) Prompt(ctx context.Context, req acp.PromptRequest) (acp.PromptResponse, error) {
	text := ""
	for _, b := range req.Prompt {
		if b.Text != nil {
			text += b.Text.Text
		}
	}
	name, args := parse(text)
	conn, ok := acp.AgentSideConnectionFromContext(ctx)
	if !ok {
		return acp.PromptResponse{}, errors.New("no connection in context")
	}
	t := &turn{a: a, conn: conn, sid: req.SessionId}
	switch name {
	case "reply":
		return t.reply(ctx, atoi(args["chunks"], 5))
	case "tool":
		return t.tool(ctx)
	case "permission":
		return t.permission(ctx, atoi(args["count"], 1), args["ctx"] == "turn")
	case "long-child":
		return t.longChild(ctx, args["pidfile"], args["ignore-cancel"] == "1")
	default:
		if err := t.say(ctx, "unknown scenario: "+text); err != nil {
			return acp.PromptResponse{}, err
		}
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}
}

type turn struct {
	a    *agent
	conn *acp.AgentSideConnection
	sid  acp.SessionId
}

func (t *turn) update(ctx context.Context, u acp.SessionUpdate) error {
	return t.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: t.sid, Update: u})
}

func (t *turn) say(ctx context.Context, s string) error {
	return t.update(ctx, acp.UpdateAgentMessageText(s))
}

func (t *turn) reply(ctx context.Context, n int) (acp.PromptResponse, error) {
	for i := 0; i < n; i++ {
		if err := t.say(ctx, fmt.Sprintf("chunk-%03d;", i)); err != nil {
			return acp.PromptResponse{}, err
		}
	}
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

func (t *turn) tool(ctx context.Context) (acp.PromptResponse, error) {
	id := acp.ToolCallId("call-tool-1")
	steps := []acp.SessionUpdate{
		acp.StartToolCall(id, "Run mock tool",
			acp.WithStartKind(acp.ToolKindExecute),
			acp.WithStartStatus(acp.ToolCallStatusPending),
			acp.WithStartRawInput(map[string]any{"command": "echo hello"})),
		acp.UpdateToolCall(id, acp.WithUpdateStatus(acp.ToolCallStatusInProgress)),
		acp.UpdateToolCall(id,
			acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
			acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("hello"))}),
			acp.WithUpdateRawOutput(map[string]any{"exitCode": 0})),
	}
	for _, u := range steps {
		if err := t.update(ctx, u); err != nil {
			return acp.PromptResponse{}, err
		}
	}
	if err := t.say(ctx, "tool done"); err != nil {
		return acp.PromptResponse{}, err
	}
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

func (t *turn) permission(ctx context.Context, count int, useTurnCtx bool) (acp.PromptResponse, error) {
	var outcomes []string
	// Updates after cancellation must still reach the client before the
	// prompt response, so they use a context that outlives the turn's.
	keep := context.WithoutCancel(ctx)
	for i := 0; i < count; i++ {
		id := acp.ToolCallId(fmt.Sprintf("call-perm-%d", i))
		if err := t.update(keep, acp.StartToolCall(id, fmt.Sprintf("Guarded action %d", i),
			acp.WithStartKind(acp.ToolKindExecute), acp.WithStartStatus(acp.ToolCallStatusPending))); err != nil {
			return acp.PromptResponse{}, err
		}
		reqCtx := keep
		if useTurnCtx {
			reqCtx = ctx
		}
		resp, err := t.conn.RequestPermission(reqCtx, acp.RequestPermissionRequest{
			SessionId: t.sid,
			ToolCall:  acp.ToolCallUpdate{ToolCallId: id, Title: acp.Ptr(fmt.Sprintf("Guarded action %d", i))},
			Options: []acp.PermissionOption{
				{OptionId: "allow", Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce},
				{OptionId: "reject", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
			},
		})
		var outcome string
		switch {
		case err != nil:
			outcome = "error(" + err.Error() + ")"
			if ctx.Err() != nil {
				outcome = "cancelled-by-turn"
			}
		case resp.Outcome.Cancelled != nil:
			outcome = "cancelled"
		case resp.Outcome.Selected != nil:
			outcome = "selected:" + string(resp.Outcome.Selected.OptionId)
		default:
			outcome = "empty"
		}
		outcomes = append(outcomes, outcome)
		status := acp.ToolCallStatusFailed
		if outcome == "selected:allow" {
			status = acp.ToolCallStatusCompleted
		}
		if err := t.update(keep, acp.UpdateToolCall(id, acp.WithUpdateStatus(status))); err != nil {
			return acp.PromptResponse{}, err
		}
		if strings.HasPrefix(outcome, "cancelled") || ctx.Err() != nil {
			if err := t.say(keep, "outcomes="+strings.Join(outcomes, ",")); err != nil {
				return acp.PromptResponse{}, err
			}
			return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
		}
	}
	if err := t.say(keep, "outcomes="+strings.Join(outcomes, ",")); err != nil {
		return acp.PromptResponse{}, err
	}
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

func (t *turn) longChild(ctx context.Context, pidfile string, ignoreCancel bool) (acp.PromptResponse, error) {
	if pidfile == "" {
		return acp.PromptResponse{}, errors.New("pidfile is required")
	}
	if ignoreCancel {
		t.a.stubborn.Store(true)
		signal.Ignore(syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	}
	inherit := exec.Command("sleep", "300")
	detached := exec.Command("sleep", "300")
	detached.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Tag the children so leak checks can find exactly these processes.
	tagged := append(os.Environ(), ChildMarker)
	inherit.Env, detached.Env = tagged, tagged
	if err := inherit.Start(); err != nil {
		return acp.PromptResponse{}, err
	}
	if err := detached.Start(); err != nil {
		_ = inherit.Process.Kill()
		_ = inherit.Wait()
		return acp.PromptResponse{}, err
	}
	exited := make(chan struct{}, 2)
	go func() { _ = inherit.Wait(); exited <- struct{}{} }()
	go func() { _ = detached.Wait(); exited <- struct{}{} }()

	tmp := pidfile + ".tmp"
	body := fmt.Sprintf("inherit %d\ndetached %d\n", inherit.Process.Pid, detached.Process.Pid)
	if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
		return acp.PromptResponse{}, err
	}
	if err := os.Rename(tmp, filepath.Clean(pidfile)); err != nil {
		return acp.PromptResponse{}, err
	}

	id := acp.ToolCallId("call-long-child")
	keep := context.WithoutCancel(ctx)
	if err := t.update(keep, acp.StartToolCall(id, "sleep 300",
		acp.WithStartKind(acp.ToolKindExecute),
		acp.WithStartStatus(acp.ToolCallStatusInProgress),
		acp.WithStartRawInput(map[string]any{"command": "sleep 300", "pids": []int{inherit.Process.Pid, detached.Process.Pid}}))); err != nil {
		return acp.PromptResponse{}, err
	}

	if ignoreCancel {
		log.Printf("long-child: ignoring cancel; children %d and %d keep running", inherit.Process.Pid, detached.Process.Pid)
		select {} // never return, never kill the children
	}

	select {
	case <-ctx.Done():
	case <-exited:
		return acp.PromptResponse{}, errors.New("child exited unexpectedly")
	}
	_ = syscall.Kill(-detached.Process.Pid, syscall.SIGKILL)
	_ = inherit.Process.Kill()
	<-exited
	<-exited
	if err := t.update(keep, acp.UpdateToolCall(id,
		acp.WithUpdateStatus(acp.ToolCallStatusFailed),
		acp.WithUpdateRawOutput(map[string]any{"killed": true}))); err != nil {
		return acp.PromptResponse{}, err
	}
	if err := t.say(keep, "long-child: cancelled and children killed"); err != nil {
		return acp.PromptResponse{}, err
	}
	return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
}

func parse(text string) (string, map[string]string) {
	args := map[string]string{}
	name := ""
	for _, f := range strings.Fields(text) {
		if s, ok := strings.CutPrefix(f, "scenario:"); ok {
			name = s
			continue
		}
		if k, v, ok := strings.Cut(f, "="); ok {
			args[k] = v
		}
	}
	return name, args
}

func atoi(s string, def int) int {
	if v, err := strconv.Atoi(s); err == nil {
		return v
	}
	return def
}

func main() {
	log.SetPrefix("mockagent: ")
	log.SetFlags(log.Lmicroseconds)
	a := &agent{}
	conn, err := stdio.NewAgentConnection(a, acp.ConnectionOptions{})
	if err != nil {
		log.Fatal(err)
	}
	err = conn.Wait(context.Background())
	if err != nil && !errors.Is(err, acp.ErrPeerClosed) {
		log.Print(err)
	}
	if a.stubborn.Load() {
		log.Print("stdin closed but stubborn: not exiting")
		select {}
	}
	_ = conn.Close()
}
