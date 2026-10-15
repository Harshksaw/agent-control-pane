//go:build linux

package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/proctree"
	"github.com/Harshksaw/agent-control-pane/experiments/acp-compatibility/internal/wire"
)

// Check is one assertion. Info checks are recorded evidence that does not
// decide pass/fail.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Info   bool   `json:"info,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Result is one (SDK, scenario) run.
type Result struct {
	SDK         string         `json:"sdk"`
	Scenario    string         `json:"scenario"`
	Description string         `json:"description"`
	Pass        bool           `json:"pass"`
	DurationMS  int64          `json:"durationMs"`
	Checks      []Check        `json:"checks"`
	Init        *InitResult    `json:"init,omitempty"`
	Session     *SessionResult `json:"session,omitempty"`
	Prompt      *PromptResult  `json:"prompt,omitempty"`
	PromptErr   string         `json:"promptErr,omitempty"`
	Events      []Event        `json:"events"`
	Frames      []wire.Frame   `json:"-"`
	Lifecycle   string         `json:"lifecycle"`
}

func (r *Result) check(name string, ok bool, format string, args ...any) bool {
	r.Checks = append(r.Checks, Check{Name: name, OK: ok, Detail: fmt.Sprintf(format, args...)})
	return ok
}

func (r *Result) info(name string, ok bool, format string, args ...any) {
	r.Checks = append(r.Checks, Check{Name: name, OK: ok, Info: true, Detail: fmt.Sprintf(format, args...)})
}

// Env is shared configuration for mock scenarios.
type Env struct {
	MockPath string
	TmpDir   string
	Stderr   io.Writer
}

// Scenario is one entry in the mock matrix.
type Scenario struct {
	Name        string
	Description string
	run         func(ctx context.Context, s *session) error
}

// Scenarios is the full mock matrix, in report order.
var Scenarios = []Scenario{
	{"handshake", "initialize + session/new; no fs/terminal capabilities advertised", runHandshake},
	{"stream-reply", "50 agent_message_chunk updates, slow client handler (2ms each); all handled before the prompt response", runStreamReply},
	{"tool-call", "tool_call(pending) -> tool_call_update(in_progress) -> tool_call_update(completed), in order", runToolCall},
	{"permission-allow", "one session/request_permission answered allow_once; agent reports the outcome", policyRun(PolicyAllow)},
	{"permission-deny", "one session/request_permission answered reject_once; agent reports the outcome", policyRun(PolicyDeny)},
	{"permission-repeated", "three permission requests in one turn: allow, deny, allow", runRepeated},
	{"cancel-pending-permission", "session/cancel while a permission request is pending; client resolves it as cancelled; turn ends cancelled", runCancelPermission(false)},
	{"cancel-pending-permission-turnctx", "same, but the agent issues the request on its turn context, so its SDK withdraws it with $/cancel_request", runCancelPermission(true)},
	{"cancel-long-child", "session/cancel during a running `sleep 300` (two children: same and own process group); agent kills them; verify both PIDs gone", runCancelLongChild},
	{"prompt-ctx-cancel", "caller cancels the Go context of a running Prompt (long child) instead of sending session/cancel: what goes on the wire, and do the children die", runPromptCtxCancel},
	{"escalate-stubborn", "agent ignores session/cancel, SIGTERM and stdin EOF; client escalates after a bounded grace; verify agent and both children gone", runEscalate},
}

// session bundles one started agent, its recorder and its result.
type session struct {
	d   Driver
	env Env
	rec *Recorder
	res *Result
	c   Conn
	sid string
}

// Run executes one scenario against a fresh mock agent process.
func Run(ctx context.Context, d Driver, sc Scenario, env Env) *Result {
	res := &Result{SDK: d.Name(), Scenario: sc.Name, Description: sc.Description}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	policies := map[string][]string{
		"permission-allow":                  {PolicyAllow},
		"permission-deny":                   {PolicyDeny},
		"permission-repeated":               {PolicyAllow, PolicyDeny, PolicyAllow},
		"cancel-pending-permission":         {PolicyHold},
		"cancel-pending-permission-turnctx": {PolicyHold},
	}[sc.Name]
	s := &session{d: d, env: env, rec: NewRecorder(policies...), res: res}
	if sc.Name == "stream-reply" {
		s.rec.UpdateDelay = 2 * time.Millisecond
	}

	err := s.open(ctx)
	if err == nil {
		err = sc.run(ctx, s)
	}
	if err != nil {
		res.check("scenario ran without harness error", false, "%v", err)
	}
	if s.c != nil {
		s.close(sc.Name != "escalate-stubborn")
		res.Frames = s.c.Tap().Frames()
		res.Lifecycle = s.c.Lifecycle()
	}
	res.Events = s.rec.Events()
	res.DurationMS = time.Since(start).Milliseconds()
	res.Pass = true
	for _, c := range res.Checks {
		if !c.Info && !c.OK {
			res.Pass = false
		}
	}
	return res
}

func (s *session) open(ctx context.Context) error {
	c, err := s.d.Start(ctx, AgentSpec{Executable: s.env.MockPath, Dir: s.env.TmpDir, Stderr: s.env.Stderr}, s.rec)
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}
	s.c = c
	if c.AgentPID() <= 0 {
		return errors.New("agent pid unknown")
	}
	ictx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	init, err := c.Initialize(ictx)
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	s.res.Init = &init
	sess, err := c.NewSession(ictx, s.env.TmpDir)
	if err != nil {
		return fmt.Errorf("session/new: %w", err)
	}
	s.res.Session = &sess
	s.sid = sess.SessionID
	return nil
}

// close performs the SDK's graceful shutdown and verifies that the agent and
// every descendant observed just before it are gone.
func (s *session) close(verify bool) {
	tree := proctree.Tree(s.c.AgentPID())
	sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	err := s.c.Shutdown(sctx)
	cancel()
	if !verify {
		return
	}
	survivors := proctree.WaitGone(tree, 2*time.Second)
	s.res.check("shutdown leaves no processes", len(survivors) == 0,
		"tree before=%d survivors=%v shutdownErr=%v", len(tree), survivors, err)
	if len(survivors) > 0 {
		proctree.KillAll(survivors)
		proctree.WaitGone(survivors, 2*time.Second)
	}
}

// prompt runs session/prompt synchronously and records ordering evidence.
func (s *session) prompt(ctx context.Context, text string) (PromptResult, error) {
	s.rec.Log("prompt:sent", "%s", text)
	r, err := s.c.Prompt(ctx, s.sid, text)
	s.rec.MarkPromptResponse(r.StopReason, err)
	if err == nil {
		s.res.Prompt = &r
	} else {
		s.res.PromptErr = err.Error()
	}
	return r, err
}

type promptOutcome struct {
	r   PromptResult
	err error
}

func (s *session) promptAsync(ctx context.Context, text string) <-chan promptOutcome {
	ch := make(chan promptOutcome, 1)
	go func() {
		r, err := s.prompt(ctx, text)
		ch <- promptOutcome{r, err}
	}()
	return ch
}

// orderingChecks: every update was handled before Prompt returned, and the
// agent wrote no session/update after its prompt response on the wire.
func (s *session) orderingChecks() {
	evs := s.rec.Events()
	resp := -1
	for _, e := range evs {
		if e.Kind == "prompt:response" {
			resp = e.Seq
		}
	}
	late := 0
	for _, e := range evs {
		if resp > 0 && e.Seq > resp && strings.HasPrefix(e.Kind, "update:") {
			late++
		}
	}
	s.res.check("no update handled after prompt returned", resp > 0 && late == 0, "late=%d", late)
	wireLate := lateOnWire(s.c.Tap().Frames())
	s.res.check("no session/update after prompt response on the wire", wireLate == 0, "late=%d", wireLate)
}

func lateOnWire(frames []wire.Frame) int {
	var promptID json.RawMessage
	seenResp := false
	late := 0
	for _, f := range frames {
		var e struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(f.Raw, &e) != nil {
			continue
		}
		switch {
		case f.Dir == "c2a" && e.Method == "session/prompt":
			promptID = e.ID
		case f.Dir == "a2c" && e.Method == "" && promptID != nil && string(e.ID) == string(promptID):
			seenResp = true
		case f.Dir == "a2c" && e.Method == "session/update" && seenResp:
			late++
		}
	}
	return late
}

func (s *session) agentText() string {
	var b strings.Builder
	for _, u := range s.rec.Updates() {
		if u.Kind == "agent_message_chunk" {
			b.WriteString(u.Text)
		}
	}
	return b.String()
}

func runHandshake(ctx context.Context, s *session) error {
	in := s.res.Init
	s.res.check("protocolVersion negotiated = 1", in.ProtocolVersion == 1, "got %d", in.ProtocolVersion)
	s.res.check("agentInfo decoded", in.AgentName == "acp-spike-mockagent", "%s %s", in.AgentName, in.AgentVersion)
	s.res.check("authMethods decoded (empty)", len(in.AuthMethods) == 0, "%v", in.AuthMethods)
	s.res.check("session id returned", s.sid != "", "%s", s.sid)
	params := wire.RequestParams(s.c.Tap().Frames(), "c2a", "initialize")
	var p struct {
		ClientCapabilities struct {
			Fs struct {
				Read  bool `json:"readTextFile"`
				Write bool `json:"writeTextFile"`
			} `json:"fs"`
			Terminal bool `json:"terminal"`
		} `json:"clientCapabilities"`
	}
	_ = json.Unmarshal(params, &p)
	cc := p.ClientCapabilities
	s.res.check("client advertised no fs/terminal on the wire", !cc.Fs.Read && !cc.Fs.Write && !cc.Terminal, "initialize params: %s", string(params))
	return nil
}

func runStreamReply(ctx context.Context, s *session) error {
	r, err := s.prompt(ctx, "scenario:reply chunks=50")
	if !s.res.check("prompt returned", err == nil, "err=%v", err) {
		return nil
	}
	s.res.check("stopReason end_turn", r.StopReason == "end_turn", "%s", r.StopReason)
	var got []string
	for _, u := range s.rec.Updates() {
		if u.Kind == "agent_message_chunk" {
			got = append(got, u.Text)
		}
	}
	inOrder := len(got) == 50
	for i := 0; inOrder && i < 50; i++ {
		inOrder = got[i] == fmt.Sprintf("chunk-%03d;", i)
	}
	s.res.check("50 chunks received in order", inOrder, "received=%d", len(got))
	s.orderingChecks()
	return nil
}

func runToolCall(ctx context.Context, s *session) error {
	r, err := s.prompt(ctx, "scenario:tool")
	if !s.res.check("prompt returned", err == nil, "err=%v", err) {
		return nil
	}
	s.res.check("stopReason end_turn", r.StopReason == "end_turn", "%s", r.StopReason)
	var seq []string
	for _, u := range s.rec.Updates() {
		seq = append(seq, strings.TrimSpace(u.Kind+" "+u.ToolCallID+" "+u.Status))
	}
	want := []string{
		"tool_call call-tool-1 pending",
		"tool_call_update call-tool-1 in_progress",
		"tool_call_update call-tool-1 completed",
		"agent_message_chunk",
	}
	s.res.check("tool updates in order", strings.Join(seq, "|") == strings.Join(want, "|"), "%v", seq)
	s.orderingChecks()
	return nil
}

func policyRun(policy string) func(context.Context, *session) error {
	return func(ctx context.Context, s *session) error {
		r, err := s.prompt(ctx, "scenario:permission count=1")
		if !s.res.check("prompt returned", err == nil, "err=%v", err) {
			return nil
		}
		s.res.check("stopReason end_turn", r.StopReason == "end_turn", "%s", r.StopReason)
		wantOutcome, wantStatus := "outcomes=selected:allow", "completed"
		if policy == PolicyDeny {
			wantOutcome, wantStatus = "outcomes=selected:reject", "failed"
		}
		s.res.check("agent saw the client's choice", s.agentText() == wantOutcome, "reply=%q", s.agentText())
		last := ""
		for _, u := range s.rec.Updates() {
			if u.Kind == "tool_call_update" {
				last = u.Status
			}
		}
		s.res.check("tool call final status matches decision", last == wantStatus, "status=%s", last)
		s.orderingChecks()
		return nil
	}
}

func runRepeated(ctx context.Context, s *session) error {
	r, err := s.prompt(ctx, "scenario:permission count=3")
	if !s.res.check("prompt returned", err == nil, "err=%v", err) {
		return nil
	}
	s.res.check("stopReason end_turn", r.StopReason == "end_turn", "%s", r.StopReason)
	want := "outcomes=selected:allow,selected:reject,selected:allow"
	s.res.check("three outcomes reported in order", s.agentText() == want, "reply=%q", s.agentText())
	var kinds []string
	for _, e := range s.rec.Events() {
		if strings.HasPrefix(e.Kind, "permission:") {
			kinds = append(kinds, strings.TrimPrefix(e.Kind, "permission:"))
		}
	}
	s.res.check("requests strictly sequential (request, response) x3",
		strings.Join(kinds, ",") == "request,response,request,response,request,response", "%v", kinds)
	s.orderingChecks()
	return nil
}

func runCancelPermission(turnCtx bool) func(context.Context, *session) error {
	return func(ctx context.Context, s *session) error {
		text := "scenario:permission count=1"
		if turnCtx {
			text += " ctx=turn"
		}
		done := s.promptAsync(ctx, text)
		hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.rec.WaitHeld(hctx)
		cancel()
		if !s.res.check("permission request became pending", err == nil, "err=%v", err) {
			return nil
		}
		s.rec.Log("cancel:sent", "session/cancel")
		if err := s.c.Cancel(ctx, s.sid); err != nil {
			return fmt.Errorf("cancel: %w", err)
		}
		if turnCtx {
			// Give the agent's SDK a moment to withdraw the request.
			deadline := time.Now().Add(2 * time.Second)
			for s.rec.PeerCancelledPermissions() == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			n := s.rec.PeerCancelledPermissions()
			s.res.info("agent SDK withdrew the request ($/cancel_request cancelled the client handler ctx)", n > 0, "handlers cancelled=%d", n)
			s.res.info("$/cancel_request seen on the wire", hasMethod(s.c.Tap().Frames(), "a2c", "$/cancel_request"), "")
		}
		resolved := s.rec.ResolveHeldCancelled()
		if !turnCtx {
			s.res.check("client resolved the pending request as cancelled", resolved == 1, "resolved=%d", resolved)
		}
		select {
		case out := <-done:
			s.res.check("prompt returned after cancel", out.err == nil, "err=%v", out.err)
			s.res.check("stopReason cancelled", out.r.StopReason == "cancelled", "%s", out.r.StopReason)
		case <-time.After(5 * time.Second):
			s.res.check("prompt returned after cancel", false, "no response within 5s")
			return nil
		}
		want := "outcomes=cancelled"
		if turnCtx {
			want = "outcomes=cancelled-by-turn"
		}
		s.res.check("agent reports the cancelled outcome", s.agentText() == want, "reply=%q", s.agentText())
		s.res.info("permission response frame on the wire", true, "%s", permissionResponseOnWire(s.c.Tap().Frames()))
		s.orderingChecks()
		return nil
	}
}

func hasMethod(frames []wire.Frame, dir, method string) bool {
	for _, m := range wire.Methods(frames) {
		if strings.HasPrefix(m, dir+" ") && strings.HasSuffix(m, " "+method) {
			return true
		}
	}
	return false
}

// permissionResponseOnWire returns the client's raw reply to
// session/request_permission, if any.
func permissionResponseOnWire(frames []wire.Frame) string {
	res, rpcErr := wire.ResponseTo(frames, "a2c", "session/request_permission")
	switch {
	case res != nil:
		return "result " + string(res)
	case rpcErr != nil:
		return "error " + string(rpcErr)
	default:
		return "none"
	}
}

type childPIDs struct {
	inherit, detached proctree.Proc
}

func waitPIDFile(ctx context.Context, path string) (childPIDs, error) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, err := os.ReadFile(path)
		if err == nil {
			var c childPIDs
			for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				role, v, _ := strings.Cut(line, " ")
				pid, _ := strconv.Atoi(v)
				p, perr := proctree.Read(pid)
				if perr != nil {
					return c, fmt.Errorf("read %s pid %d: %w", role, pid, perr)
				}
				switch role {
				case "inherit":
					c.inherit = p
				case "detached":
					c.detached = p
				}
			}
			return c, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return childPIDs{}, fmt.Errorf("pidfile %s not written: %v", path, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *session) startLongChild(ctx context.Context, ignore bool) (childPIDs, <-chan promptOutcome, error) {
	pidfile := filepath.Join(s.env.TmpDir, fmt.Sprintf("%s-%s.pids", s.d.Name(), s.res.Scenario))
	_ = os.Remove(pidfile)
	text := "scenario:long-child pidfile=" + pidfile
	if ignore {
		text += " ignore-cancel=1"
	}
	done := s.promptAsync(ctx, text)
	kids, err := waitPIDFile(ctx, pidfile)
	if err != nil {
		return kids, done, err
	}
	agent, _ := proctree.Read(s.c.AgentPID())
	s.res.check("both children running", proctree.Alive(kids.inherit) && proctree.Alive(kids.detached),
		"inherit=%v detached=%v", kids.inherit, kids.detached)
	s.res.info("process groups", kids.inherit.PGID == agent.PGID && kids.detached.PGID == kids.detached.PID,
		"agent pgid=%d (harness pgid=%d), inherit child pgid=%d, detached child pgid=%d",
		agent.PGID, selfPGID(), kids.inherit.PGID, kids.detached.PGID)
	return kids, done, nil
}

func runCancelLongChild(ctx context.Context, s *session) error {
	kids, done, err := s.startLongChild(ctx, false)
	if err != nil {
		return err
	}
	s.rec.Log("cancel:sent", "session/cancel")
	t0 := time.Now()
	if err := s.c.Cancel(ctx, s.sid); err != nil {
		return fmt.Errorf("cancel: %w", err)
	}
	select {
	case out := <-done:
		s.res.check("prompt returned after cancel", out.err == nil, "err=%v after %s", out.err, time.Since(t0).Round(time.Millisecond))
		s.res.check("stopReason cancelled", out.r.StopReason == "cancelled", "%s", out.r.StopReason)
	case <-time.After(5 * time.Second):
		s.res.check("prompt returned after cancel", false, "no response within 5s")
	}
	surv := proctree.WaitGone([]proctree.Proc{kids.inherit, kids.detached}, 2*time.Second)
	s.res.check("both child PIDs gone (pid+starttime via /proc)", len(surv) == 0, "survivors=%v", surv)
	s.res.check("kill -0 fails for both child PIDs", !proctree.KillZero(kids.inherit.PID) && !proctree.KillZero(kids.detached.PID), "")
	s.orderingChecks()
	return nil
}

func runEscalate(ctx context.Context, s *session) error {
	kids, done, err := s.startLongChild(ctx, true)
	if err != nil {
		return err
	}
	// Snapshot the whole tree before stopping anything: once the agent dies,
	// its children are re-parented and the link is lost.
	tree := proctree.Tree(s.c.AgentPID())
	s.res.info("tree snapshot before escalation", len(tree) == 3, "%v", tree)
	role := func(p proctree.Proc) string {
		switch p.PID {
		case s.c.AgentPID():
			return "agent"
		case kids.inherit.PID:
			return "child(same pgid)"
		case kids.detached.PID:
			return "child(own pgid)"
		}
		return "other:" + p.Comm
	}

	const grace = time.Second
	s.rec.Log("cancel:sent", "session/cancel")
	t0 := time.Now()
	if err := s.c.Cancel(ctx, s.sid); err != nil {
		return fmt.Errorf("cancel: %w", err)
	}
	select {
	case out := <-done:
		s.res.check("agent ignored cancel within grace", false, "unexpected prompt response %v %v", out.r.StopReason, out.err)
		return nil
	case <-time.After(grace):
		s.res.check("agent ignored cancel within grace", true, "no prompt response after %s", grace)
	}

	// Step 1: the SDK's own stop (graceful stdin close, then force).
	sctx, cancel := context.WithTimeout(context.Background(), time.Second)
	t1 := time.Now()
	serr := s.c.Shutdown(sctx)
	cancel()
	survivors := proctree.WaitGone(tree, 500*time.Millisecond)
	var names []string
	for _, p := range survivors {
		names = append(names, role(p))
	}
	s.res.info("SDK-native stop removed the whole tree", len(survivors) == 0,
		"Shutdown took %s err=%v; survivors: %v", time.Since(t1).Round(time.Millisecond), serr, names)

	// Step 2: harness tree kill of everything still alive from the snapshot.
	actions := proctree.KillAll(survivors)
	left := proctree.WaitGone(tree, 2*time.Second)
	s.res.check("after harness tree kill: agent and both children gone", len(left) == 0,
		"actions=%v left=%v", actions, left)
	s.res.check("kill -0 fails for agent and both children",
		!proctree.KillZero(s.c.AgentPID()) && !proctree.KillZero(kids.inherit.PID) && !proctree.KillZero(kids.detached.PID), "")
	total := time.Since(t0)
	s.res.check("cancel-to-verified-clean is bounded (< 6s)", total < 6*time.Second, "%s", total.Round(time.Millisecond))

	select {
	case out := <-done:
		s.res.check("blocked Prompt call returned once the agent died", out.err != nil, "err=%v", out.err)
	case <-time.After(3 * time.Second):
		s.res.check("blocked Prompt call returned once the agent died", false, "still blocked 3s after kill")
	}
	return nil
}

func selfPGID() int { return syscall.Getpgrp() }

func runPromptCtxCancel(ctx context.Context, s *session) error {
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	kids, done, err := s.startLongChild(pctx, false)
	if err != nil {
		return err
	}
	s.rec.Log("cancel:ctx", "Prompt context cancelled")
	cancel()
	select {
	case out := <-done:
		s.res.info("Prompt returns immediately with an error (stopReason lost)", out.err != nil, "err=%v", out.err)
	case <-time.After(5 * time.Second):
		s.res.check("Prompt returned after its context was cancelled", false, "still blocked after 5s")
	}
	surv := proctree.WaitGone([]proctree.Proc{kids.inherit, kids.detached}, 3*time.Second)
	s.res.check("children gone after context cancel", len(surv) == 0, "survivors=%v", surv)
	time.Sleep(200 * time.Millisecond) // let the agent's late response arrive
	frames := s.c.Tap().Frames()
	s.res.info("SDK sent session/cancel on ctx cancel", hasMethod(frames, "c2a", "session/cancel"), "")
	s.res.info("SDK sent $/cancel_request on ctx cancel", hasMethod(frames, "c2a", "$/cancel_request"), "")
	res, rpcErr := wire.ResponseTo(frames, "c2a", "session/prompt")
	s.res.info("agent's prompt response after cancel (on the wire, dropped by the SDK)", res != nil || rpcErr != nil,
		"result=%s error=%s", string(res), string(rpcErr))
	return nil
}
