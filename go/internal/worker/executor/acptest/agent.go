//go:build unix

// Package acptest is a deterministic ACP agent for the executor's tests. It
// has no model: the prompt text picks a scripted scenario. It started life as
// the ACP compatibility spike's mock agent
// (experiments/acp-compatibility/mockagent, #40) and is kept here so the
// worker module does not depend on the experiments module.
//
// A test binary becomes the agent by calling MaybeRunAgent first thing in
// TestMain; the executor then launches os.Args[0] with AgentEnv set. That
// keeps the agent in the same build as the test, race detector included,
// without a separate `go build`.
//
// Prompt grammar: "scenario:<name> key=value ..."
//
//	reply       chunks=N            stream N agent_message_chunk updates
//	tool                            tool_call, two tool_call_update updates,
//	                                then a message
//	flood       count=N             one tool call with N in_progress updates,
//	                                then completed and a message
//	usage                           one usage_update, then a message
//	permission  count=N [kind=K] [kinds=K1,K2,...] [paths=P,...] [offer=once|always]
//	                                N permission requests in one turn, each
//	                                for a tool call of kind K (default
//	                                execute; request i of kind Ki if kinds
//	                                is given) naming paths P (default none);
//	                                offer=always offers only allow_always
//	                                and reject_once. The reply reports
//	                                every outcome
//	wait        file=PATH           start a tool call, then wait until PATH
//	                                exists (end_turn) or session/cancel
//	                                arrives (cancelled)
//	mode        to=VALUE [hold=MS]  report a mode change to VALUE, then keep
//	                                the turn open for MS (default 200)
//	long-child  pidfile=PATH [ignore-cancel=1] [setsid=1]
//	                                start two `sleep 300` children, one in the
//	                                agent's process group and one in its own
//	                                group (or its own session with setsid=1),
//	                                write their PIDs to PATH and wait. On
//	                                session/cancel kill both and end the turn
//	                                cancelled, unless ignore-cancel=1: then
//	                                ignore cancel, SIGTERM and stdin EOF.
//	commit      file=NAME [probe=PATH,...] [stat=PATH,...] [escape=PATH] [drop-branch=1]
//	                                write NAME in the working directory and
//	                                commit it on the current branch. NAME
//	                                holds what the agent saw: its uid, its
//	                                environment ("env K=V" lines, sorted),
//	                                for each probe whether it could read the
//	                                file ("read PATH ok|denied"), for each
//	                                stat its permission bits ("stat PATH
//	                                0640", or "missing"), and for
//	                                escape whether writing its PID to that
//	                                cgroup.procs moved it ("escape PATH
//	                                ok|denied"). drop-branch=1 then detaches
//	                                HEAD and deletes the branch.
//
// Session behaviour is set by environment, because session/new happens
// before any prompt:
//
//	ACPTEST_MODE=stuck   session/set_config_option reports the old mode back
//	ACPTEST_MODE=none    the session offers no mode option
//	ACPTEST_STARTS=PATH  append one line to PATH each time an agent starts
//	ACPTEST_META=PATH    write session/new's _meta, as JSON, to PATH
//	ACPTEST_EXIT_DELAY=D wait D (a Go duration) after stdin closes before
//	                     exiting, so the worker waits out its exit grace
package acptest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	acp "github.com/caelis-labs/acp-go-sdk"
	"github.com/caelis-labs/acp-go-sdk/transport/stdio"
)

// AgentEnv, set to "1" in a test binary's environment, makes MaybeRunAgent
// run the mock agent instead of the tests.
const AgentEnv = "ACPTEST_AGENT"

// ChildMarker is set in the environment of every child the mock starts.
const ChildMarker = "ACPTEST_CHILD=1"

// InitialMode is the mode a new session starts in. It is deliberately not
// the mode a test pins, so pinning has to change it.
const InitialMode = "acceptEdits"

// Modes are the values the mock's mode option offers.
var Modes = []string{"default", "acceptEdits", "plan", "bypassPermissions"}

// MaybeRunAgent runs the mock agent and exits if AgentEnv is set. Call it
// first in TestMain.
func MaybeRunAgent() {
	if os.Getenv(AgentEnv) != "1" {
		return
	}
	os.Exit(runAgent())
}

func runAgent() int {
	log.SetPrefix("acptest agent: ")
	log.SetFlags(log.Lmicroseconds)
	log.SetOutput(os.Stderr) // stdout carries ACP only
	if p := os.Getenv("ACPTEST_STARTS"); p != "" {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
		}
	}
	a := &agent{modeBehaviour: os.Getenv("ACPTEST_MODE")}
	conn, err := stdio.NewAgentConnection(a, acp.ConnectionOptions{})
	if err != nil {
		log.Print(err)
		return 1
	}
	err = conn.Wait(context.Background())
	if err != nil && !errors.Is(err, acp.ErrPeerClosed) {
		log.Print(err)
	}
	if a.stubborn.Load() {
		log.Print("stdin closed but stubborn: not exiting")
		select {}
	}
	if d, err := time.ParseDuration(os.Getenv("ACPTEST_EXIT_DELAY")); err == nil {
		time.Sleep(d)
	}
	_ = conn.Close()
	return 0
}

type agent struct {
	modeBehaviour string
	sessions      atomic.Uint64
	stubborn      atomic.Bool

	mu   sync.Mutex
	mode map[acp.SessionId]string
}

var (
	_ acp.Agent              = (*agent)(nil)
	_ acp.AgentSessionConfig = (*agent)(nil)
)

func (a *agent) Initialize(context.Context, acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersion(acp.WireProtocolVersion),
		AgentInfo:       &acp.Implementation{Name: "acptest-agent", Version: "0.1.0"},
		AuthMethods:     []acp.AuthMethod{},
	}, nil
}

func (a *agent) Authenticate(context.Context, acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}

func (a *agent) NewSession(_ context.Context, req acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if path := os.Getenv("ACPTEST_META"); path != "" {
		b, err := json.Marshal(req.Meta)
		if err != nil {
			return acp.NewSessionResponse{}, err
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			return acp.NewSessionResponse{}, err
		}
	}
	id := acp.SessionId("acptest-session-" + strconv.FormatUint(a.sessions.Add(1), 10))
	a.setMode(id, InitialMode)
	resp := acp.NewSessionResponse{SessionId: id}
	if a.modeBehaviour != "none" {
		resp.ConfigOptions = []acp.SessionConfigOption{modeOption(InitialMode)}
	}
	return resp, nil
}

func (a *agent) SetSessionConfigOption(ctx context.Context, req acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	if req.ValueId == nil || req.ValueId.ConfigId != "mode" || a.modeBehaviour == "none" {
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(map[string]any{"error": "unknown config option"})
	}
	if a.modeBehaviour != "stuck" {
		a.setMode(req.ValueId.SessionId, string(req.ValueId.Value))
		// Like claude-agent-acp 0.90.0, announce the new mode before the
		// response, so the client sees it while the pin is still in flight.
		conn, ok := acp.AgentSideConnectionFromContext(ctx)
		if !ok {
			return acp.SetSessionConfigOptionResponse{}, errors.New("no connection in context")
		}
		if err := conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: req.ValueId.SessionId, Update: acp.SessionUpdate{
			CurrentModeUpdate: &acp.SessionCurrentModeUpdate{
				SessionUpdate: "current_mode_update",
				CurrentModeId: acp.SessionModeId(req.ValueId.Value),
			},
		}}); err != nil {
			return acp.SetSessionConfigOptionResponse{}, err
		}
	}
	return acp.SetSessionConfigOptionResponse{
		ConfigOptions: []acp.SessionConfigOption{modeOption(a.getMode(req.ValueId.SessionId))},
	}, nil
}

func (a *agent) setMode(id acp.SessionId, v string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mode == nil {
		a.mode = map[acp.SessionId]string{}
	}
	a.mode[id] = v
}

func (a *agent) getMode(id acp.SessionId) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mode[id]
}

func modeOption(current string) acp.SessionConfigOption {
	opts := make(acp.SessionConfigSelectOptionsUngrouped, 0, len(Modes))
	for _, m := range Modes {
		opts = append(opts, acp.SessionConfigSelectOption{Value: acp.SessionConfigValueId(m), Name: m})
	}
	cat := acp.SessionConfigOptionCategoryMode
	return acp.SessionConfigOption{Select: &acp.SessionConfigOptionSelect{
		Id:           "mode",
		Name:         "Mode",
		Category:     &cat,
		CurrentValue: acp.SessionConfigValueId(current),
		Options:      acp.SessionConfigSelectOptions{Ungrouped: &opts},
		Type:         "select",
	}}
}

func (a *agent) Cancel(_ context.Context, req acp.CancelNotification) error {
	// The SDK already cancels the running Prompt's context for this session.
	log.Printf("session/cancel for %s (stubborn=%v)", req.SessionId, a.stubborn.Load())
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
	args[promptArg] = text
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
	case "flood":
		return t.flood(ctx, atoi(args["count"], 100))
	case "usage":
		return t.usage(ctx)
	case "permission":
		return t.permission(ctx, atoi(args["count"], 1), args)
	case "wait":
		return t.wait(ctx, args["file"])
	case "mode":
		return t.modeChange(ctx, args["to"], time.Duration(atoi(args["hold"], 200))*time.Millisecond)
	case "long-child":
		return t.longChild(ctx, args["pidfile"], args["ignore-cancel"] == "1", args["setsid"] == "1")
	case "commit":
		return t.commit(ctx, args)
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

func endTurn() (acp.PromptResponse, error) {
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

func (t *turn) reply(ctx context.Context, n int) (acp.PromptResponse, error) {
	for i := 0; i < n; i++ {
		if err := t.say(ctx, fmt.Sprintf("chunk-%03d;", i)); err != nil {
			return acp.PromptResponse{}, err
		}
	}
	return endTurn()
}

func (t *turn) tool(ctx context.Context) (acp.PromptResponse, error) {
	id := acp.ToolCallId("call-tool-1")
	steps := []acp.SessionUpdate{
		acp.StartToolCall(id, "Run mock tool",
			acp.WithStartKind(acp.ToolKindExecute),
			acp.WithStartStatus(acp.ToolCallStatusPending),
			acp.WithStartLocations([]acp.ToolCallLocation{{Path: "README.md"}}),
			acp.WithStartRawInput(map[string]any{"command": "echo hello"})),
		acp.UpdateToolCall(id, acp.WithUpdateStatus(acp.ToolCallStatusInProgress)),
		acp.UpdateToolCall(id,
			acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
			acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("hello"))}),
			acp.WithUpdateRawOutput(map[string]any{"exitCode": 0})),
		acp.UpdateAgentMessageText("tool "),
		acp.UpdateAgentMessageText("done"),
	}
	for _, u := range steps {
		if err := t.update(ctx, u); err != nil {
			return acp.PromptResponse{}, err
		}
	}
	return endTurn()
}

func (t *turn) flood(ctx context.Context, n int) (acp.PromptResponse, error) {
	id := acp.ToolCallId("call-flood")
	if err := t.update(ctx, acp.StartToolCall(id, "Flood", acp.WithStartKind(acp.ToolKindRead))); err != nil {
		return acp.PromptResponse{}, err
	}
	for i := 0; i < n; i++ {
		if err := t.update(ctx, acp.UpdateToolCall(id,
			acp.WithUpdateStatus(acp.ToolCallStatusInProgress),
			acp.WithUpdateTitle(fmt.Sprintf("Flood step %04d", i)))); err != nil {
			return acp.PromptResponse{}, err
		}
	}
	if err := t.update(ctx, acp.UpdateToolCall(id, acp.WithUpdateStatus(acp.ToolCallStatusCompleted))); err != nil {
		return acp.PromptResponse{}, err
	}
	if err := t.say(ctx, "flood done"); err != nil {
		return acp.PromptResponse{}, err
	}
	return endTurn()
}

func (t *turn) usage(ctx context.Context) (acp.PromptResponse, error) {
	u := acp.SessionUpdate{UsageUpdate: &acp.SessionUsageUpdate{
		SessionUpdate: "usage_update",
		Used:          1234,
		Size:          200000,
		Cost:          &acp.Cost{Amount: 0.01, Currency: "USD"},
	}}
	if err := t.update(ctx, u); err != nil {
		return acp.PromptResponse{}, err
	}
	if err := t.say(ctx, "usage reported"); err != nil {
		return acp.PromptResponse{}, err
	}
	return endTurn()
}

func (t *turn) modeChange(ctx context.Context, to string, hold time.Duration) (acp.PromptResponse, error) {
	t.a.setMode(t.sid, to)
	u := acp.SessionUpdate{ConfigOptionUpdate: &acp.SessionConfigOptionUpdate{
		SessionUpdate: "config_option_update",
		ConfigOptions: []acp.SessionConfigOption{modeOption(to)},
	}}
	if err := t.update(ctx, u); err != nil {
		return acp.PromptResponse{}, err
	}
	// Keep the turn open for hold, so the client can act on the change.
	select {
	case <-ctx.Done():
		return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
	case <-time.After(hold):
	}
	return endTurn()
}

func (t *turn) permission(ctx context.Context, count int, args map[string]string) (acp.PromptResponse, error) {
	var outcomes []string
	keep := context.WithoutCancel(ctx)
	kind := acp.ToolKindExecute
	if k := args["kind"]; k != "" {
		kind = acp.ToolKind(k)
	}
	var locs []acp.ToolCallLocation
	if p := args["paths"]; p != "" {
		for _, path := range strings.Split(p, ",") {
			locs = append(locs, acp.ToolCallLocation{Path: path})
		}
	}
	options := []acp.PermissionOption{
		{OptionId: "allow", Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce},
		{OptionId: "allow-always", Name: "Always allow", Kind: acp.PermissionOptionKindAllowAlways},
		{OptionId: "reject", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
	}
	if args["offer"] == "always" {
		options = []acp.PermissionOption{
			{OptionId: "allow-always", Name: "Always allow", Kind: acp.PermissionOptionKindAllowAlways},
			{OptionId: "reject", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
		}
	}
	var kinds []string
	if k := args["kinds"]; k != "" {
		kinds = strings.Split(k, ",")
	}
	for i := 0; i < count; i++ {
		id := acp.ToolCallId(fmt.Sprintf("call-perm-%d", i))
		title := fmt.Sprintf("Guarded action %d", i)
		kind := kind
		if i < len(kinds) {
			kind = acp.ToolKind(kinds[i])
		}
		if err := t.update(keep, acp.StartToolCall(id, title,
			acp.WithStartKind(kind), acp.WithStartStatus(acp.ToolCallStatusPending), acp.WithStartLocations(locs))); err != nil {
			return acp.PromptResponse{}, err
		}
		resp, err := t.conn.RequestPermission(keep, acp.RequestPermissionRequest{
			SessionId: t.sid,
			ToolCall:  acp.ToolCallUpdate{ToolCallId: id, Title: acp.Ptr(title), Kind: &kind, Locations: locs},
			Options:   options,
		})
		var outcome string
		switch {
		case err != nil:
			outcome = "error(" + err.Error() + ")"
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
		if outcome == "cancelled" || ctx.Err() != nil {
			if err := t.say(keep, "outcomes="+strings.Join(outcomes, ",")); err != nil {
				return acp.PromptResponse{}, err
			}
			return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
		}
	}
	if err := t.say(keep, "outcomes="+strings.Join(outcomes, ",")); err != nil {
		return acp.PromptResponse{}, err
	}
	return endTurn()
}

func (t *turn) wait(ctx context.Context, file string) (acp.PromptResponse, error) {
	if file == "" {
		return acp.PromptResponse{}, errors.New("file is required")
	}
	id := acp.ToolCallId("call-wait")
	keep := context.WithoutCancel(ctx)
	if err := t.update(keep, acp.StartToolCall(id, "Wait for "+filepath.Base(file),
		acp.WithStartKind(acp.ToolKindExecute), acp.WithStartStatus(acp.ToolCallStatusInProgress))); err != nil {
		return acp.PromptResponse{}, err
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := t.update(keep, acp.UpdateToolCall(id, acp.WithUpdateStatus(acp.ToolCallStatusFailed))); err != nil {
				return acp.PromptResponse{}, err
			}
			return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
		case <-tick.C:
			if _, err := os.Stat(file); err == nil {
				if err := t.update(keep, acp.UpdateToolCall(id, acp.WithUpdateStatus(acp.ToolCallStatusCompleted))); err != nil {
					return acp.PromptResponse{}, err
				}
				if err := t.say(keep, "waited"); err != nil {
					return acp.PromptResponse{}, err
				}
				return endTurn()
			}
		}
	}
}

func (t *turn) longChild(ctx context.Context, pidfile string, ignoreCancel, setsid bool) (acp.PromptResponse, error) {
	if pidfile == "" {
		return acp.PromptResponse{}, errors.New("pidfile is required")
	}
	if ignoreCancel {
		t.a.stubborn.Store(true)
		signal.Ignore(syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	}
	inherit := exec.Command("sleep", "300")
	detached := exec.Command("sleep", "300")
	if setsid {
		detached.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	} else {
		detached.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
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
	// Readable by the worker when the agent runs as the run user.
	if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
		return acp.PromptResponse{}, err
	}
	if err := os.Rename(tmp, filepath.Clean(pidfile)); err != nil {
		return acp.PromptResponse{}, err
	}

	id := acp.ToolCallId("call-long-child")
	keep := context.WithoutCancel(ctx)
	if err := t.update(keep, acp.StartToolCall(id, "sleep 300",
		acp.WithStartKind(acp.ToolKindExecute),
		acp.WithStartStatus(acp.ToolCallStatusInProgress))); err != nil {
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
	if err := t.update(keep, acp.UpdateToolCall(id, acp.WithUpdateStatus(acp.ToolCallStatusFailed))); err != nil {
		return acp.PromptResponse{}, err
	}
	return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
}

func (t *turn) commit(ctx context.Context, args map[string]string) (acp.PromptResponse, error) {
	name := args["file"]
	if name == "" || strings.ContainsRune(name, '/') {
		return acp.PromptResponse{}, errors.New("file is a plain name and is required")
	}
	lines := []string{fmt.Sprintf("uid %d", os.Getuid()), "prompt " + strconv.Quote(args[promptArg])}
	env := os.Environ()
	slices.Sort(env)
	for _, kv := range env {
		lines = append(lines, "env "+kv)
	}
	for _, p := range strings.Split(args["probe"], ",") {
		if p == "" {
			continue
		}
		result := "ok"
		if _, err := os.ReadFile(p); err != nil {
			result = "denied"
		}
		lines = append(lines, "read "+p+" "+result)
	}
	for _, p := range strings.Split(args["stat"], ",") {
		if p == "" {
			continue
		}
		result := "missing"
		if fi, err := os.Lstat(p); err == nil {
			result = fmt.Sprintf("%04o", fi.Mode().Perm())
		}
		lines = append(lines, "stat "+p+" "+result)
	}
	if p := args["escape"]; p != "" {
		result := "ok"
		if err := os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())), 0); err != nil {
			result = "denied"
		}
		lines = append(lines, "escape "+p+" "+result)
	}
	if err := os.WriteFile(name, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return acp.PromptResponse{}, err
	}
	gitArgs := [][]string{
		{"add", "--", name},
		{"-c", "user.name=agent", "-c", "user.email=agent@example.invalid", "commit", "-q", "--no-verify", "-m", "run"},
	}
	if args["drop-branch"] == "1" {
		branch, err := exec.CommandContext(ctx, "git", "symbolic-ref", "--short", "HEAD").Output()
		if err != nil {
			return acp.PromptResponse{}, err
		}
		gitArgs = append(gitArgs, []string{"checkout", "-q", "--detach"}, []string{"branch", "-q", "-D", strings.TrimSpace(string(branch))})
	}
	for _, a := range gitArgs {
		if out, err := exec.CommandContext(ctx, "git", a...).CombinedOutput(); err != nil {
			return acp.PromptResponse{}, fmt.Errorf("git %v: %w: %s", a, err, out)
		}
	}
	// leave=<name>: a file written after the commit and never committed,
	// with its name as its content.
	if l := args["leave"]; l != "" {
		if strings.ContainsRune(l, '/') {
			return acp.PromptResponse{}, errors.New("leave is a plain name")
		}
		if err := os.WriteFile(l, []byte(l+"\n"), 0o644); err != nil {
			return acp.PromptResponse{}, err
		}
	}
	if err := t.say(ctx, "committed "+name); err != nil {
		return acp.PromptResponse{}, err
	}
	return endTurn()
}

// ReadPIDFile reads the PIDs a long-child scenario wrote.
func ReadPIDFile(path string) (inherit, detached int, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		k, v, _ := strings.Cut(line, " ")
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0, 0, fmt.Errorf("bad pidfile line %q", line)
		}
		switch k {
		case "inherit":
			inherit = n
		case "detached":
			detached = n
		}
	}
	if inherit == 0 || detached == 0 {
		return 0, 0, fmt.Errorf("incomplete pidfile %q", b)
	}
	return inherit, detached, nil
}

// promptArg holds the whole prompt text in a scenario's args.
const promptArg = "\x00prompt"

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
