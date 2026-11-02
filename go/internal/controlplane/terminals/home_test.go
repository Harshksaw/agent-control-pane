package terminals_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// homeFixture is the parallel fixture on a connection that negotiated
// home_agent, with a Home tab running in /home/u, the projects root, which
// holds the main session's folder.
type homeFixture struct {
	*parallelFixture
	homeID string
	// others holds what the worker was sent ahead of an answer.
	others []*workerv1.ControlPlaneMessage
}

func newHomeFixture(t *testing.T, max uint32) *homeFixture {
	t.Helper()
	f := &homeFixture{parallelFixture: newConnFixture(t, func() (*gateway.Outbound, <-chan *workerv1.ControlPlaneMessage) {
		return gateway.NewTestHomeOutbound(64, max)
	})}
	f.homeID = f.announce(t, &workerv1.SessionAnnounce{TmuxName: terminals.HomeTmuxName, AgentType: "claude-code",
		WorkspaceDir: "/home/u", Role: workerv1.SessionRole_SESSION_ROLE_HOME})
	return f
}

// ask sends a HomeCommand from the Home tab and returns the answer.
func (f *homeFixture) ask(t *testing.T, cmd *workerv1.HomeCommand) *workerv1.HomeCommandResult {
	t.Helper()
	if cmd.RequestId == "" {
		cmd.RequestId = ids.New(ids.TerminalRequest)
	}
	if cmd.HomeSessionId == "" {
		cmd.HomeSessionId = f.homeID
	}
	f.bridge.FromWorker(context.Background(), f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_HomeCommand{HomeCommand: cmd}})
	for {
		m := f.parallelFixture.sent(t)
		res := m.GetHomeCommandResult()
		if res == nil {
			f.others = append(f.others, m)
			continue
		}
		if res.GetRequestId() != cmd.GetRequestId() {
			t.Fatalf("answer %v to %v", res, cmd)
		}
		return res
	}
}

// sent returns the next message the worker was sent that was not an answer.
func (f *homeFixture) sent(t *testing.T) *workerv1.ControlPlaneMessage {
	t.Helper()
	if len(f.others) > 0 {
		m := f.others[0]
		f.others = f.others[1:]
		return m
	}
	return f.parallelFixture.sent(t)
}

func open(agent, dir string) *workerv1.HomeCommand {
	return &workerv1.HomeCommand{Kind: &workerv1.HomeCommand_Open{Open: &workerv1.OpenAgent{AgentType: agent, Directory: dir}}}
}

func end(sessionID, reason string) *workerv1.HomeCommand {
	return &workerv1.HomeCommand{Kind: &workerv1.HomeCommand_End{End: &workerv1.EndAgent{SessionId: sessionID, Reason: reason}}}
}

func (f *homeFixture) status(t *testing.T, requestID string) *workerv1.HomeCommandResult {
	t.Helper()
	return f.ask(t, &workerv1.HomeCommand{Kind: &workerv1.HomeCommand_StatusOf{StatusOf: requestID}})
}

func (f *homeFixture) lastEvent(t *testing.T, kind events.SubjectKind, id string) events.Event {
	t.Helper()
	evts, err := f.st.ListEventsUnscoped(context.Background(), kind, id)
	if err != nil || len(evts) == 0 {
		t.Fatalf("events of %s: %v, %v", id, evts, err)
	}
	return evts[len(evts)-1]
}

func (f *homeFixture) exit(sessionID string) {
	f.bridge.FromWorker(context.Background(), f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: sessionID, State: workerv1.SessionStatus_STATE_EXITED},
	}})
}

// The owner starts the Home tab: role home in the ro-home slot, no folder,
// since the worker always uses the projects root, and one per worker.
func TestStartHomeAsksForTheHomeSlotOncePerWorker(t *testing.T) {
	ctx := context.Background()
	f := newConnFixture(t, func() (*gateway.Outbound, <-chan *workerv1.ControlPlaneMessage) {
		return gateway.NewTestHomeOutbound(64, 4)
	})
	r, err := f.cmd.StartHome(ctx, pOwner, f.workerID, "codex")
	if err != nil {
		t.Fatal(err)
	}
	start := f.sent(t).GetSessionStart()
	if start.GetRole() != workerv1.SessionRole_SESSION_ROLE_HOME || start.GetTmuxName() != terminals.HomeTmuxName ||
		start.GetDirectory() != "" || start.GetRequestId() != r.ID {
		t.Fatalf("SessionStart = %v", start)
	}
	if ev := f.eventTypes(t, events.SubjectWorker, f.workerID); ev[len(ev)-1] != events.TerminalSessionStartRequested {
		t.Fatalf("events = %v", ev)
	}
	evts, _ := f.st.ListEventsUnscoped(ctx, events.SubjectWorker, f.workerID)
	if p := evts[len(evts)-1].Payload; p["role"] != store.RoleHome || p["requested_by"] != nil {
		t.Fatalf("start_requested = %v", p)
	}
	// A second start while the first is on its way is busy.
	if _, err := f.cmd.StartHome(ctx, pOwner, f.workerID, "codex"); !errors.Is(err, terminals.ErrBusy) {
		t.Fatalf("second pending Home: %v, want ErrBusy", err)
	}

	id := f.announce(t, &workerv1.SessionAnnounce{TmuxName: terminals.HomeTmuxName, AgentType: "codex", WorkspaceDir: "/home/u",
		Role: workerv1.SessionRole_SESSION_ROLE_HOME, StartRequestId: r.ID})
	if rec, err := f.svc.Get(ctx, id); err != nil || rec.Role != store.RoleHome {
		t.Fatalf("Home session = %+v, %v", rec, err)
	}
	if _, err := f.cmd.StartHome(ctx, pOwner, f.workerID, "codex"); !errors.Is(err, terminals.ErrHomeExists) {
		t.Fatalf("second Home: %v, want ErrHomeExists", err)
	}
	if _, err := f.cmd.StartHome(ctx, "acct_other", f.workerID, "codex"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another account's worker: %v, want ErrNotFound", err)
	}
}

// A worker that did not list home_agent is not asked to start one.
func TestStartHomeNeedsAWorkerThatCanRunIt(t *testing.T) {
	f := newParallelFixture(t, 4, true)
	if _, err := f.cmd.StartHome(context.Background(), pOwner, f.workerID, "codex"); !errors.Is(err, terminals.ErrHomeNotSupported) {
		t.Fatalf("StartHome = %v, want ErrHomeNotSupported", err)
	}
	if reqs := f.cmd.Requests(f.workerID); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

// The Home tab runs in the projects root, around every project, and is left
// out of one agent per folder both ways. It restarts in place: no folder.
func TestTheHomeTabIsExemptFromOneAgentPerFolder(t *testing.T) {
	ctx := context.Background()
	f := newHomeFixture(t, 8)

	r, err := f.cmd.StartNew(ctx, pOwner, f.workerID, "codex", "/home/u/projects/website")
	if err != nil {
		t.Fatalf("a project inside the Home tab's folder: %v", err)
	}
	f.sent(t)
	f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u/projects/website", StartRequestId: r.ID})

	if _, err := f.cmd.Restart(ctx, pOwner, f.homeID, "codex", "/home/u/projects"); !errors.Is(err, terminals.ErrHomeFolder) {
		t.Fatalf("Home in another folder: %v, want ErrHomeFolder", err)
	}
	r, err = f.cmd.Restart(ctx, pOwner, f.homeID, "codex", "")
	if err != nil {
		t.Fatalf("change Home's agent: %v", err)
	}
	start := f.sent(t).GetSessionStart()
	if start.GetRole() != workerv1.SessionRole_SESSION_ROLE_HOME || start.GetTmuxName() != terminals.HomeTmuxName ||
		start.GetReplacesSessionId() != f.homeID || start.GetDirectory() != "" || r.Role != store.RoleHome {
		t.Fatalf("SessionStart = %v", start)
	}
}

// An announce with role home is the Home slot only under its own tmux name,
// and a live session keeps the role it was created with.
func TestAnnouncedRoles(t *testing.T) {
	ctx := context.Background()
	f := newHomeFixture(t, 8)
	if rec, err := f.svc.Get(ctx, f.homeID); err != nil || rec.Role != store.RoleHome {
		t.Fatalf("Home = %+v, %v", rec, err)
	}
	if rec, err := f.svc.Get(ctx, f.mainID); err != nil || rec.Role != "" {
		t.Fatalf("main = %+v, %v", rec, err)
	}
	for _, a := range []*workerv1.SessionAnnounce{
		{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u", Role: workerv1.SessionRole_SESSION_ROLE_HOME},
		{TmuxName: terminals.HomeTmuxName, AgentType: "claude-code", WorkspaceDir: "/home/u"},
	} {
		if reply := f.bridge.Announce(ctx, f.workerID, a); reply.GetRefusal() != workerv1.SessionAssigned_REFUSAL_INVALID {
			t.Errorf("announce %v: %v, want REFUSAL_INVALID", a, reply)
		}
	}
}

// open_agent goes through the owner's checks, is recorded as the Home
// agent's, and request_status follows it to done.
func TestTheHomeAgentOpensAnAgent(t *testing.T) {
	ctx := context.Background()
	f := newHomeFixture(t, 8)

	cmd := open("codex", "/home/u/projects/website")
	if res := f.ask(t, cmd); res.GetState() != workerv1.HomeCommandResult_STATE_PENDING {
		t.Fatalf("open = %v", res)
	}
	start := f.sent(t).GetSessionStart()
	if start.GetRequestId() != cmd.GetRequestId() || start.GetAgentType() != "codex" || start.GetDirectory() != "/home/u/projects/website" ||
		start.GetRole() != workerv1.SessionRole_SESSION_ROLE_UNSPECIFIED {
		t.Fatalf("SessionStart = %v", start)
	}
	p := f.lastEvent(t, events.SubjectWorker, f.workerID).Payload
	if p["requested_by"] != "home" || p["home_session_id"] != f.homeID || p["request_id"] != cmd.GetRequestId() || p["account_id"] != pOwner {
		t.Fatalf("start_requested = %v", p)
	}
	reqs := f.cmd.Requests(f.workerID)
	if len(reqs) != 1 || reqs[0].RequestedBy != terminals.RequestedByHome || reqs[0].HomeSessionID != f.homeID {
		t.Fatalf("requests = %+v", reqs)
	}
	if res := f.status(t, cmd.GetRequestId()); res.GetState() != workerv1.HomeCommandResult_STATE_PENDING {
		t.Fatalf("status while pending = %v", res)
	}
	// A second open while the first is on its way is busy.
	if res := f.ask(t, open("codex", "/home/u/projects/shop")); res.GetState() != workerv1.HomeCommandResult_STATE_REFUSED || res.GetReason() != "busy" {
		t.Fatalf("second open = %v", res)
	}

	id := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u/projects/website",
		StartRequestId: cmd.GetRequestId()})
	res := f.status(t, cmd.GetRequestId())
	if res.GetState() != workerv1.HomeCommandResult_STATE_DONE || res.GetSessionId() != id || res.GetRequestId() == cmd.GetRequestId() {
		t.Fatalf("status once announced = %v", res)
	}
	if rec, err := f.svc.Get(ctx, id); err != nil || rec.StartRequestID != cmd.GetRequestId() {
		t.Fatalf("session = %+v, %v", rec, err)
	}
}

// An open the checks refuse answers with the worker's refusal codes, and
// request_status remembers it, as it does a refusal from the worker.
func TestTheHomeAgentsOpenIsRefusedLikeTheOwners(t *testing.T) {
	f := newHomeFixture(t, 8)
	for _, c := range []struct {
		agent, dir, reason string
	}{
		{"codex", "/home/u/main/web", "folder_in_use"},
		{"aider", "/home/u/projects/website", "not_installed"},
		{"codex", "projects/website", "bad_directory"},
	} {
		cmd := open(c.agent, c.dir)
		res := f.ask(t, cmd)
		if res.GetState() != workerv1.HomeCommandResult_STATE_REFUSED || res.GetReason() != c.reason || res.GetDetail() == "" {
			t.Errorf("open %s in %s = %v, want refused %s", c.agent, c.dir, res, c.reason)
		}
		if st := f.status(t, cmd.GetRequestId()); st.GetState() != workerv1.HomeCommandResult_STATE_REFUSED || st.GetReason() != c.reason {
			t.Errorf("status of the refused open = %v", st)
		}
	}

	cmd := open("codex", "/home/u/projects/website")
	f.ask(t, cmd)
	f.sent(t)
	f.bridge.FromWorker(context.Background(), f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionCommandRefused{
		SessionCommandRefused: &workerv1.SessionCommandRefused{RequestId: cmd.GetRequestId(), Reason: workerv1.SessionCommandRefused_REASON_LIMIT, Detail: "8 agents"},
	}})
	if st := f.status(t, cmd.GetRequestId()); st.GetState() != workerv1.HomeCommandResult_STATE_REFUSED || st.GetReason() != "limit" || st.GetDetail() != "8 agents" {
		t.Fatalf("status of the worker's refusal = %v", st)
	}
	if st := f.status(t, ids.New(ids.TerminalRequest)); st.GetState() != workerv1.HomeCommandResult_STATE_REFUSED || st.GetReason() != "unknown" {
		t.Fatalf("status of an unknown request = %v", st)
	}
}

// Only the running Home tab may ask.
func TestOnlyTheHomeTabMayAsk(t *testing.T) {
	f := newHomeFixture(t, 8)
	for name, from := range map[string]string{"main": f.mainID, "unknown": ids.New(ids.TerminalSession), "none": "x"} {
		cmd := open("codex", "/home/u/projects/website")
		cmd.HomeSessionId = from
		if res := f.ask(t, cmd); res.GetState() != workerv1.HomeCommandResult_STATE_REFUSED || res.GetReason() != "stale" {
			t.Errorf("from %s: %v", name, res)
		}
	}
	f.exit(f.homeID)
	if res := f.ask(t, open("codex", "/home/u/projects/website")); res.GetReason() != "stale" {
		t.Fatalf("from an ended Home: %v", res)
	}
	if reqs := f.cmd.Requests(f.workerID); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

// end_agent waits for the owner. Allow ends the agent as the owner's own
// End does, and request_status follows it to done.
func TestTheOwnerAllowsTheHomeAgentsEnd(t *testing.T) {
	ctx := context.Background()
	f := newHomeFixture(t, 8)

	cmd := end(f.mainID, "  It finished the footer fix an hour ago.  ")
	if res := f.ask(t, cmd); res.GetState() != workerv1.HomeCommandResult_STATE_AWAITING_OWNER {
		t.Fatalf("end = %v", res)
	}
	select {
	case m := <-f.toWorker:
		t.Fatalf("sent before the owner answered: %v", m)
	default:
	}
	reqs := f.cmd.Requests(f.workerID)
	if len(reqs) != 1 || reqs[0].State != terminals.StateAwaitingOwner || reqs[0].EndReason != "It finished the footer fix an hour ago." ||
		reqs[0].SessionID != f.mainID || reqs[0].Kind != terminals.KindEnd {
		t.Fatalf("requests = %+v", reqs)
	}
	ev := f.lastEvent(t, events.SubjectTerminalSession, f.mainID)
	if ev.Type != events.TerminalSessionEndRequested || ev.Payload["requested_by"] != "home" || ev.Payload["reason"] != "It finished the footer fix an hour ago." {
		t.Fatalf("end_requested = %+v", ev)
	}
	// A second end while the first waits is busy.
	if res := f.ask(t, end(f.homeID, "me too")); res.GetReason() != "busy" {
		t.Fatalf("second end = %v", res)
	}

	if _, err := f.cmd.Answer(ctx, "acct_other", cmd.GetRequestId(), true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another account allows: %v, want ErrNotFound", err)
	}
	r, err := f.cmd.Answer(ctx, pOwner, cmd.GetRequestId(), true)
	if err != nil || r.State != terminals.StatePending {
		t.Fatalf("allow = %+v, %v", r, err)
	}
	if e := f.sent(t).GetSessionEnd(); e.GetRequestId() != cmd.GetRequestId() || e.GetSessionId() != f.mainID {
		t.Fatalf("SessionEnd = %v", e)
	}
	if ev := f.lastEvent(t, events.SubjectTerminalSession, f.mainID); ev.Type != events.TerminalSessionEndConfirmed || ev.Payload["account_id"] != pOwner {
		t.Fatalf("end_confirmed = %+v", ev)
	}
	if _, err := f.cmd.Answer(ctx, pOwner, cmd.GetRequestId(), false); !errors.Is(err, terminals.ErrNotAwaiting) {
		t.Fatalf("answer again: %v, want ErrNotAwaiting", err)
	}
	if res := f.status(t, cmd.GetRequestId()); res.GetState() != workerv1.HomeCommandResult_STATE_PENDING {
		t.Fatalf("status once allowed = %v", res)
	}
	f.exit(f.mainID)
	if res := f.status(t, cmd.GetRequestId()); res.GetState() != workerv1.HomeCommandResult_STATE_DONE || res.GetSessionId() != f.mainID {
		t.Fatalf("status once ended = %v", res)
	}
}

// Deny keeps the agent; so does no answer within 5 minutes.
func TestTheOwnerDeniesOrDoesNotAnswer(t *testing.T) {
	ctx := context.Background()
	f := newHomeFixture(t, 8)

	denied := end(f.mainID, "idle")
	f.ask(t, denied)
	r, err := f.cmd.Answer(ctx, pOwner, denied.GetRequestId(), false)
	if err != nil || r.State != "denied" {
		t.Fatalf("deny = %+v, %v", r, err)
	}
	if ev := f.lastEvent(t, events.SubjectTerminalSession, f.mainID); ev.Type != events.TerminalSessionEndDeclined {
		t.Fatalf("end_declined = %+v", ev)
	}
	if res := f.status(t, denied.GetRequestId()); res.GetState() != workerv1.HomeCommandResult_STATE_DENIED {
		t.Fatalf("status once denied = %v", res)
	}
	if _, err := f.cmd.Answer(ctx, pOwner, denied.GetRequestId(), true); !errors.Is(err, terminals.ErrNotAwaiting) {
		t.Fatalf("allow once denied: %v, want ErrNotAwaiting", err)
	}
	if _, err := f.cmd.Answer(ctx, "acct_other", denied.GetRequestId(), true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another account, once denied: %v, want ErrNotFound", err)
	}

	expired := end(f.mainID, "idle")
	f.ask(t, expired)
	f.clk.Advance(5*time.Minute + time.Second)
	if res := f.status(t, expired.GetRequestId()); res.GetState() != workerv1.HomeCommandResult_STATE_EXPIRED {
		t.Fatalf("status after 5 minutes = %v", res)
	}
	if _, err := f.cmd.Answer(ctx, pOwner, expired.GetRequestId(), true); !errors.Is(err, terminals.ErrNotAwaiting) {
		t.Fatalf("allow once expired: %v, want ErrNotAwaiting", err)
	}
	if reqs := f.cmd.Requests(f.workerID); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
	select {
	case m := <-f.toWorker:
		t.Fatalf("sent to the worker: %v", m)
	default:
	}
	// The outcome is kept for an hour.
	f.clk.Advance(time.Hour + time.Second)
	if res := f.status(t, expired.GetRequestId()); res.GetReason() != "unknown" {
		t.Fatalf("status an hour later = %v", res)
	}
	if _, err := f.cmd.Answer(ctx, pOwner, expired.GetRequestId(), true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("allow an hour later: %v, want ErrNotFound", err)
	}
}

// If the agent ends while the owner has not answered, the end is done.
func TestAnEndWaitingForTheOwnerIsDoneIfTheAgentEnds(t *testing.T) {
	f := newHomeFixture(t, 8)
	cmd := end(f.mainID, "idle")
	f.ask(t, cmd)
	f.exit(f.mainID)
	if res := f.status(t, cmd.GetRequestId()); res.GetState() != workerv1.HomeCommandResult_STATE_DONE {
		t.Fatalf("status = %v", res)
	}
	if _, err := f.cmd.Answer(context.Background(), pOwner, cmd.GetRequestId(), true); !errors.Is(err, terminals.ErrNotAwaiting) {
		t.Fatalf("allow: %v, want ErrNotAwaiting", err)
	}
}

// So it is if the owner restarts the agent meanwhile, which replaces it.
func TestAnEndWaitingForTheOwnerIsDoneIfTheAgentIsReplaced(t *testing.T) {
	ctx := context.Background()
	f := newHomeFixture(t, 8)
	cmd := end(f.mainID, "idle")
	f.ask(t, cmd)
	r, err := f.cmd.Restart(ctx, pOwner, f.mainID, "codex", "")
	if err != nil {
		t.Fatal(err)
	}
	f.sent(t)
	f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "codex", WorkspaceDir: "/home/u/main",
		ReplacesSessionId: f.mainID, StartRequestId: r.ID})
	if res := f.status(t, cmd.GetRequestId()); res.GetState() != workerv1.HomeCommandResult_STATE_DONE || res.GetSessionId() != f.mainID {
		t.Fatalf("status = %v", res)
	}
	if reqs := f.cmd.Requests(f.workerID); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

// An end needs a live agent of this worker and a reason, which is cut to
// 200 characters.
func TestTheHomeAgentsEndIsChecked(t *testing.T) {
	f := newHomeFixture(t, 8)
	for name, c := range map[string]struct {
		cmd    *workerv1.HomeCommand
		reason string
	}{
		"unknown session": {end(ids.New(ids.TerminalSession), "idle"), "not_found"},
		"no reason":       {end(f.mainID, "   "), "invalid"},
	} {
		if res := f.ask(t, c.cmd); res.GetState() != workerv1.HomeCommandResult_STATE_REFUSED || res.GetReason() != c.reason {
			t.Errorf("%s: %v, want refused %s", name, res, c.reason)
		}
	}
	long := strings.Repeat("é", 250)
	f.ask(t, end(f.mainID, long))
	if reqs := f.cmd.Requests(f.workerID); len(reqs) != 1 || reqs[0].EndReason != strings.Repeat("é", 200) {
		t.Fatalf("requests = %+v", reqs)
	}
}

// At most 10 opens or ends a minute.
func TestTheHomeAgentAsksAtMostTenTimesAMinute(t *testing.T) {
	f := newHomeFixture(t, 8)
	for range 10 {
		if res := f.ask(t, open("aider", "/home/u/projects/website")); res.GetReason() != "not_installed" {
			t.Fatalf("open = %v", res)
		}
	}
	res := f.ask(t, end(f.mainID, "idle"))
	if res.GetReason() != "busy" || !strings.Contains(res.GetDetail(), "last minute") {
		t.Fatalf("11th = %v", res)
	}
	// request_status is not counted.
	if res := f.status(t, ids.New(ids.TerminalRequest)); res.GetReason() != "unknown" {
		t.Fatalf("status = %v", res)
	}
	f.clk.Advance(time.Minute)
	if res := f.ask(t, end(f.mainID, "idle")); res.GetState() != workerv1.HomeCommandResult_STATE_AWAITING_OWNER {
		t.Fatalf("a minute later = %v", res)
	}
}
