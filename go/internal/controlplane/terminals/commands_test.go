package terminals_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
)

const pOwner = "acct_powner" // the parallel fixture's account

// parallelFixture is an owned worker with claude-code and codex installed,
// connected with parallel terminals and a limit of max, running claude-code
// in /home/u/main.
type parallelFixture struct {
	st       store.Store
	clk      *clock.Fake
	svc      *terminals.Service
	reg      *gateway.Registry
	bridge   *terminals.Bridge
	cmd      *terminals.Commands
	toWorker <-chan *workerv1.ControlPlaneMessage
	workerID string
	mainID   string
	// unregister drops the worker's connection.
	unregister func(gone func())
}

func newParallelFixture(t *testing.T, max uint32, parallel bool) *parallelFixture {
	t.Helper()
	if parallel {
		return newConnFixture(t, func() (*gateway.Outbound, <-chan *workerv1.ControlPlaneMessage) {
			return gateway.NewTestParallelOutbound(64, max)
		})
	}
	return newConnFixture(t, func() (*gateway.Outbound, <-chan *workerv1.ControlPlaneMessage) { return gateway.NewTestOutbound(64) })
}

// newConnFixture is the parallel fixture on the connection conn makes.
func newConnFixture(t *testing.T, conn func() (*gateway.Outbound, <-chan *workerv1.ControlPlaneMessage)) *parallelFixture {
	t.Helper()
	ctx := context.Background()
	f := &parallelFixture{st: memory.New(), clk: clock.NewFake(time.Date(2026, 10, 18, 21, 0, 0, 0, time.UTC)),
		reg: gateway.NewRegistry(), workerID: "worker_p"}
	err := f.st.InTx(ctx, func(tx store.Tx) error {
		now := f.clk.Now()
		if _, err := tx.UpsertWorker(ctx, worker.Worker{ID: f.workerID, FirstSeenAt: now, LastConnectedAt: now,
			Capabilities: worker.Capabilities{Agents: []string{"claude-code", "codex"}}}); err != nil {
			return err
		}
		if err := tx.CreateAccount(ctx, store.Account{ID: pOwner, Email: "o@example.com", CreatedAt: now}); err != nil {
			return err
		}
		return tx.ClaimWorker(ctx, f.workerID, pOwner)
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = terminals.New(f.st, f.clk, slog.New(slog.NewTextHandler(io.Discard, nil)))
	var out *gateway.Outbound
	out, f.toWorker = conn()
	f.unregister = f.reg.Register(f.workerID, out)
	f.bridge = terminals.NewBridge(f.svc, terminals.NewHub(), f.reg, quiet)
	f.cmd = f.bridge.Commands()
	f.mainID = f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "claude-code", WorkspaceDir: "/home/u/main"})
	return f
}

func (f *parallelFixture) announce(t *testing.T, a *workerv1.SessionAnnounce) string {
	t.Helper()
	reply := f.bridge.Announce(context.Background(), f.workerID, a)
	if reply.GetSessionId() == "" || reply.GetTmuxName() != a.GetTmuxName() {
		t.Fatalf("announce %v: %v", a, reply)
	}
	f.bridge.Assigned(context.Background(), f.workerID, reply.GetSessionId())
	return reply.GetSessionId()
}

func (f *parallelFixture) sent(t *testing.T) *workerv1.ControlPlaneMessage {
	t.Helper()
	select {
	case m := <-f.toWorker:
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("nothing sent to the worker")
		return nil
	}
}

func (f *parallelFixture) eventTypes(t *testing.T, kind events.SubjectKind, id string) []events.Type {
	t.Helper()
	evts, err := f.st.ListEventsUnscoped(context.Background(), kind, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []events.Type
	for _, e := range evts {
		out = append(out, e.Type)
	}
	return out
}

func TestStartNewSendsSessionStartAndRecordsWhoAsked(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)

	r, err := f.cmd.StartNew(ctx, pOwner, f.workerID, "codex", "~/projects/website")
	if err != nil {
		t.Fatal(err)
	}
	start := f.sent(t).GetSessionStart()
	if start.GetRequestId() != r.ID || start.GetAgentType() != "codex" || start.GetDirectory() != "~/projects/website" ||
		start.GetTmuxName() != "" || start.GetReplacesSessionId() != "" {
		t.Fatalf("SessionStart = %v", start)
	}
	evts, _ := f.st.ListEventsUnscoped(ctx, events.SubjectWorker, f.workerID)
	last := evts[len(evts)-1]
	if last.Type != events.TerminalSessionStartRequested || last.Payload["account_id"] != pOwner || last.Payload["request_id"] != r.ID {
		t.Fatalf("event = %+v", last)
	}
	if reqs := f.cmd.Requests(f.workerID); len(reqs) != 1 || reqs[0].State != terminals.StatePending {
		t.Fatalf("requests = %+v", reqs)
	}

	// A second new agent while the first is pending is busy.
	if _, err := f.cmd.StartNew(ctx, pOwner, f.workerID, "codex", "/home/u/api"); !errors.Is(err, terminals.ErrBusy) {
		t.Fatalf("second pending start: %v, want ErrBusy", err)
	}

	// The worker's announce carrying the request clears it.
	f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u/projects/website", StartRequestId: r.ID})
	if reqs := f.cmd.Requests(f.workerID); len(reqs) != 0 {
		t.Fatalf("requests after the announce = %+v", reqs)
	}
}

func TestStartNewChecksBeforeSending(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 2, true)
	for _, tc := range []struct {
		name             string
		account, agent   string
		dir              string
		want             error
		wantNotFoundOnly bool
	}{
		{name: "another account", account: "acct_other", agent: "codex", dir: "/home/u/api", wantNotFoundOnly: true},
		{name: "not installed", account: pOwner, agent: "opencode", dir: "/home/u/api", want: terminals.ErrAgentNotInstalled},
		{name: "relative folder", account: pOwner, agent: "codex", dir: "projects/api", want: terminals.ErrInvalidDirectory},
		{name: "no folder", account: pOwner, agent: "codex", dir: "", want: terminals.ErrInvalidDirectory},
		{name: "main's folder", account: pOwner, agent: "codex", dir: "/home/u/main", want: terminals.ErrFolderInUse},
		{name: "inside main's folder", account: pOwner, agent: "codex", dir: "/home/u/main/sub", want: terminals.ErrFolderInUse},
		{name: "around main's folder", account: pOwner, agent: "codex", dir: "/home/u", want: terminals.ErrFolderInUse},
	} {
		_, err := f.cmd.StartNew(ctx, tc.account, f.workerID, tc.agent, tc.dir)
		if tc.wantNotFoundOnly {
			if !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s: %v, want ErrNotFound", tc.name, err)
			}
			continue
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	select {
	case m := <-f.toWorker:
		t.Fatalf("a refused request reached the worker: %v", m)
	default:
	}

	// The limit counts live sessions and pending new ones.
	if _, err := f.cmd.StartNew(ctx, pOwner, f.workerID, "codex", "/home/u/api"); err != nil {
		t.Fatal(err)
	}
	f.sent(t)
	f.clk.Advance(time.Minute) // the pending start expires; it no longer counts
	f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u/api"})
	if _, err := f.cmd.StartNew(ctx, pOwner, f.workerID, "codex", "/home/u/web"); !errors.Is(err, terminals.ErrLimitReached) {
		t.Fatalf("third agent with a limit of two: %v", err)
	}
}

func TestCommandsNeedAParallelConnection(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, false)
	if _, err := f.cmd.StartNew(ctx, pOwner, f.workerID, "codex", "/home/u/api"); !errors.Is(err, terminals.ErrNotSupported) {
		t.Fatalf("start on an older worker: %v, want ErrNotSupported", err)
	}
	f.unregister(func() {})
	if _, err := f.cmd.End(ctx, pOwner, f.mainID); !errors.Is(err, terminals.ErrWorkerOffline) {
		t.Fatalf("end while offline: %v, want ErrWorkerOffline", err)
	}
}

// Changing the main agent: SessionStart names the slot and the session it
// replaces; the worker's announce with replaces_session_id ends the old row
// and starts the new one together, whatever happens to the old exit report.
func TestRestartReplacesTheSession(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)

	r, err := f.cmd.Restart(ctx, pOwner, f.mainID, "codex", "/home/u/api")
	if err != nil {
		t.Fatal(err)
	}
	start := f.sent(t).GetSessionStart()
	if start.GetTmuxName() != "ro-main" || start.GetReplacesSessionId() != f.mainID || start.GetDirectory() != "/home/u/api" {
		t.Fatalf("SessionStart = %v", start)
	}
	if _, err := f.cmd.Restart(ctx, pOwner, f.mainID, "codex", ""); !errors.Is(err, terminals.ErrBusy) {
		t.Fatalf("second restart of the slot: %v, want ErrBusy", err)
	}

	newID := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "codex", WorkspaceDir: "/home/u/api",
		ReplacesSessionId: f.mainID, StartRequestId: r.ID})
	old, err := f.svc.Get(ctx, f.mainID)
	if err != nil || old.Live() {
		t.Fatalf("old session = %+v, %v; want ended", old, err)
	}
	if got := f.eventTypes(t, events.SubjectTerminalSession, f.mainID); len(got) != 2 || got[1] != events.TerminalSessionExited {
		t.Fatalf("old session events = %v", got)
	}
	evts, _ := f.st.ListEventsUnscoped(ctx, events.SubjectTerminalSession, newID)
	if len(evts) != 1 || evts[0].Payload["start_request_id"] != r.ID {
		t.Fatalf("new session events = %+v", evts)
	}

	// The old exit report arriving late changes nothing.
	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: f.mainID, State: workerv1.SessionStatus_STATE_EXITED},
	}})
	if got := f.eventTypes(t, events.SubjectTerminalSession, f.mainID); len(got) != 2 {
		t.Fatalf("late exit wrote more events: %v", got)
	}

	// The ended session can no longer be restarted: the slot has a newer one.
	if _, err := f.cmd.Restart(ctx, pOwner, f.mainID, "claude-code", ""); !errors.Is(err, terminals.ErrNotLive) {
		t.Fatalf("restart of a replaced session: %v, want ErrNotLive", err)
	}
}

// A worker may replace only its own session in the slot it announces.
func TestAnnounceIgnoresAReplacementInAnotherSlot(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)
	f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u/api",
		ReplacesSessionId: f.mainID})
	if main, _ := f.svc.Get(ctx, f.mainID); !main.Live() {
		t.Fatal("an announce in another slot ended the main session")
	}
	// Nor does the bridge treat it as ended: input still reaches it.
	if err := f.bridge.Input(ctx, f.workerID, f.mainID, []byte("x")); err != nil {
		t.Fatalf("input to the main session after a bogus replacement: %v", err)
	}
}

// A replacement announced after the worker reconnected still ends the old
// session for its viewers, though the bridge no longer holds it.
func TestAReplacementAfterAReconnectEndsTheOldSessionForViewers(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)
	f.bridge.WorkerGone(ctx, f.workerID)
	f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "codex", WorkspaceDir: "/home/u/api",
		ReplacesSessionId: f.mainID})
	if err := f.bridge.Input(ctx, f.workerID, f.mainID, []byte("x")); !errors.Is(err, terminals.ErrSessionEnded) {
		t.Fatalf("input to the replaced session: %v, want ErrSessionEnded", err)
	}
}

// Every pending request that adds a session counts against the limit: a
// start, and a restart of an ended session in another tab.
func TestPendingRestartsOfEndedSessionsCountAgainstTheLimit(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 2, true)
	ended := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex", WorkspaceDir: "/home/u/api"})
	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: ended, State: workerv1.SessionStatus_STATE_EXITED},
	}})
	if _, err := f.cmd.StartNew(ctx, pOwner, f.workerID, "codex", "/home/u/web"); err != nil {
		t.Fatal(err)
	}
	f.sent(t)
	// One live (main) and one pending start: a restart of the ended tab
	// would make three.
	if _, err := f.cmd.Restart(ctx, pOwner, ended, "codex", ""); !errors.Is(err, terminals.ErrLimitReached) {
		t.Fatalf("restart of an ended session at the limit: %v, want ErrLimitReached", err)
	}
}

func TestEndAndRefusals(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)

	r, err := f.cmd.End(ctx, pOwner, f.mainID)
	if err != nil {
		t.Fatal(err)
	}
	if end := f.sent(t).GetSessionEnd(); end.GetSessionId() != f.mainID || end.GetRequestId() != r.ID {
		t.Fatalf("SessionEnd = %v", end)
	}
	if got := f.eventTypes(t, events.SubjectTerminalSession, f.mainID); got[len(got)-1] != events.TerminalSessionEndRequested {
		t.Fatalf("events = %v", got)
	}
	// The exit clears the pending end; ending it again is refused.
	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionStatus{
		SessionStatus: &workerv1.SessionStatus{SessionId: f.mainID, State: workerv1.SessionStatus_STATE_EXITED},
	}})
	if reqs := f.cmd.Requests(f.workerID); len(reqs) != 0 {
		t.Fatalf("requests after the exit = %+v", reqs)
	}
	if _, err := f.cmd.End(ctx, pOwner, f.mainID); !errors.Is(err, terminals.ErrNotLive) {
		t.Fatalf("end of an ended session: %v", err)
	}

	// Start the ended main slot again; the worker refuses, and says why.
	r, err = f.cmd.Restart(ctx, pOwner, f.mainID, "codex", "")
	if err != nil {
		t.Fatal(err)
	}
	if start := f.sent(t).GetSessionStart(); start.GetReplacesSessionId() != "" || start.GetTmuxName() != "ro-main" ||
		start.GetDirectory() != "/home/u/main" {
		t.Fatalf("restart of an ended session: %v; want its stored folder named", start)
	}
	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionCommandRefused{
		SessionCommandRefused: &workerv1.SessionCommandRefused{RequestId: r.ID,
			Reason: workerv1.SessionCommandRefused_REASON_NOT_INSTALLED, Detail: "codex is not installed"},
	}})
	reqs := f.cmd.Requests(f.workerID)
	if len(reqs) != 1 || reqs[0].State != terminals.StateRefused || reqs[0].Reason != "not_installed" || reqs[0].Detail != "codex is not installed" {
		t.Fatalf("requests after the refusal = %+v", reqs)
	}
	f.clk.Advance(6 * time.Minute)
	if reqs := f.cmd.Requests(f.workerID); len(reqs) != 0 {
		t.Fatalf("refusal still shown after 6 minutes: %+v", reqs)
	}
}

func TestProjectsAreKeptWhileOnline(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)
	f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ProjectsReport{
		ProjectsReport: &workerv1.ProjectsReport{Root: "/home/u", Projects: []*workerv1.ProjectsReport_Project{{Path: "/home/u/api", Git: true}}},
	}})
	p, ok := f.cmd.Projects(f.workerID)
	if !ok || p.Root != "/home/u" || len(p.Items) != 1 || !p.Items[0].Git {
		t.Fatalf("projects = %+v, %v", p, ok)
	}
	f.bridge.WorkerGone(ctx, f.workerID)
	if _, ok := f.cmd.Projects(f.workerID); ok {
		t.Fatal("projects kept after the worker left")
	}
}

// A worker can refuse a request before send has returned it: the refusal
// arrives on the worker's stream as soon as the command is on its way. The
// request send returns must not share memory with the one the refusal
// updates. Run under -race, this failed when send copied the shared request
// after releasing the lock.
func TestRefusalWhileSendReturnsIsRaceFree(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)

	// The worker refuses every command the moment it arrives.
	done := make(chan struct{})
	refuser := make(chan struct{})
	go func() {
		defer close(refuser)
		for {
			select {
			case <-done:
				return
			case m := <-f.toWorker:
				id := m.GetSessionStart().GetRequestId()
				if id == "" {
					id = m.GetSessionEnd().GetRequestId()
				}
				f.bridge.FromWorker(ctx, f.workerID, &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionCommandRefused{
					SessionCommandRefused: &workerv1.SessionCommandRefused{RequestId: id,
						Reason: workerv1.SessionCommandRefused_REASON_FAILED, Detail: "no"},
				}})
			}
		}
	}()
	defer func() { close(done); <-refuser }()

	for i := range 60 {
		var r terminals.Request
		var err error
		switch i % 3 {
		case 0:
			r, err = f.cmd.StartNew(ctx, pOwner, f.workerID, "codex", "/home/u/api")
		case 1:
			r, err = f.cmd.Restart(ctx, pOwner, f.mainID, "codex", "")
		default:
			r, err = f.cmd.End(ctx, pOwner, f.mainID)
		}
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		// What send returns is the request as it was sent, whatever the
		// worker did with it meanwhile.
		if r.State != terminals.StatePending || r.Reason != "" || r.Detail != "" {
			t.Fatalf("request %d returned as %+v, want it pending", i, r)
		}
		// Wait for the refusal, which frees the slot for the next request.
		deadline := time.Now().Add(2 * time.Second)
		for {
			reqs := f.cmd.Requests(f.workerID)
			if last := reqs[len(reqs)-1]; last.ID == r.ID && last.State == terminals.StateRefused {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("request %d: no refusal recorded: %+v", i, reqs)
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// A session records the request whose announce created it (D-051), so the
// browser can find it without matching agent and folder. A main session
// names none, and announcing a live session again, as a worker does on
// reconnect, never changes what it records.
func TestSessionRecordsTheRequestThatStartedIt(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)

	if main, err := f.svc.Get(ctx, f.mainID); err != nil || main.StartRequestID != "" {
		t.Fatalf("main session = %+v, %v; want no start request", main, err)
	}

	r, err := f.cmd.StartNew(ctx, pOwner, f.workerID, "codex", "~/website")
	if err != nil {
		t.Fatal(err)
	}
	f.sent(t)
	// The worker resolves ~/website; the row records the request either way.
	id := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex",
		WorkspaceDir: "/srv/real/website", StartRequestId: r.ID})
	if got, err := f.svc.Get(ctx, id); err != nil || got.StartRequestID != r.ID {
		t.Fatalf("started session = %+v, %v; want start request %s", got, err, r.ID)
	}

	// Announced again with another request's id, or with none: unchanged.
	for _, later := range []string{"treq_01j00000000000000000000000", ""} {
		if again := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-abcd", AgentType: "codex",
			WorkspaceDir: "/srv/real/website", StartRequestId: later}); again != id {
			t.Fatalf("announce again with %q = %s, want %s", later, again, id)
		}
	}
	list, err := f.svc.ListOwned(ctx, f.workerID, pOwner)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range list {
		switch s.ID {
		case id:
			found = true
			if s.StartRequestID != r.ID {
				t.Errorf("listed session %s names %q, want %s", id, s.StartRequestID, r.ID)
			}
		case f.mainID:
			if s.StartRequestID != "" {
				t.Errorf("listed main session names %q, want none", s.StartRequestID)
			}
		}
	}
	if !found {
		t.Fatalf("list = %+v, want %s in it", list, id)
	}

	// A restart's new row records the restart request.
	rr, err := f.cmd.Restart(ctx, pOwner, f.mainID, "codex", "")
	if err != nil {
		t.Fatal(err)
	}
	f.sent(t)
	newMain := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-main", AgentType: "codex",
		WorkspaceDir: "/home/u/main", ReplacesSessionId: f.mainID, StartRequestId: rr.ID})
	if got, err := f.svc.Get(ctx, newMain); err != nil || got.StartRequestID != rr.ID {
		t.Fatalf("restarted session = %+v, %v; want start request %s", got, err, rr.ID)
	}
}

// An announce naming something that is not a request id creates the
// session with none: the API promises an empty or well-formed value.
func TestAnnounceDropsAMalformedStartRequest(t *testing.T) {
	ctx := context.Background()
	f := newParallelFixture(t, 4, true)
	for i, bad := range []string{"treq_3", "tsess_01j00000000000000000000000", "TREQ_01J00000000000000000000000"} {
		suffix := string(rune('a' + i))
		id := f.announce(t, &workerv1.SessionAnnounce{TmuxName: "ro-bad" + suffix, AgentType: "codex",
			WorkspaceDir: "/home/u/x" + suffix, StartRequestId: bad})
		if got, err := f.svc.Get(ctx, id); err != nil || got.StartRequestID != "" {
			t.Fatalf("announce with %q: session = %+v, %v; want no start request", bad, got, err)
		}
	}
}
