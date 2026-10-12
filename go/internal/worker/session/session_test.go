package session_test

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
)

const testSessionID = session.TestSessionID

// A viewer that cannot keep up must never stall the agent. Chunks are dropped
// and seq keeps advancing, so a viewer can detect the gap and re-attach.
func TestSlowConsumerDropsRatherThanBlocks(t *testing.T) {
	accepted := make(chan *workerv1.WorkerMessage, 4) // deliberately tiny
	send := func(m *workerv1.WorkerMessage) bool {
		select {
		case accepted <- m:
			return true
		default:
			return false // full: the runtime must cope, not block
		}
	}

	rt := session.NewForTest(t, send)
	done := make(chan struct{})
	go func() { rt.PumpOnce(bytes.Repeat([]byte("x"), 1<<20)); close(done) }()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("pump blocked on a slow consumer; it must drop instead")
	}

	first := (<-accepted).GetSessionOutput()
	var last *workerv1.SessionOutput
	for len(accepted) > 0 {
		last = (<-accepted).GetSessionOutput()
	}
	if last == nil || last.Seq <= first.Seq+1 {
		t.Fatalf("seq did not advance past dropped chunks: first=%d last=%v", first.Seq, last)
	}
}

func TestChunksNeverExceedTheFrameBudget(t *testing.T) {
	var sizes []int
	send := func(m *workerv1.WorkerMessage) bool {
		if o := m.GetSessionOutput(); o != nil {
			sizes = append(sizes, len(o.Data))
		}
		return true
	}
	rt := session.NewForTest(t, send)
	rt.PumpOnce(bytes.Repeat([]byte("y"), 200<<10))

	for _, n := range sizes {
		if n > 32<<10 {
			t.Fatalf("chunk of %d bytes exceeds the 32 KiB budget", n)
		}
	}
}

func TestSnapshotIsChunkedAndEndsWithFinal(t *testing.T) {
	var frames []*workerv1.SessionSnapshot
	send := func(m *workerv1.WorkerMessage) bool {
		if s := m.GetSessionSnapshot(); s != nil {
			frames = append(frames, s)
		}
		return true
	}
	rt := session.NewForTest(t, send)
	rt.EmitSnapshot("viewer-1", bytes.Repeat([]byte("z"), 150<<10))

	if len(frames) < 2 {
		t.Fatalf("got %d frames, want several for a 150 KiB snapshot", len(frames))
	}
	finals := 0
	for i, f := range frames {
		if f.ViewerId != "viewer-1" {
			t.Fatalf("frame %d addressed to %q", i, f.ViewerId)
		}
		if f.Seq != uint64(i) {
			t.Fatalf("frame %d has seq %d, want frames numbered from 0", i, f.Seq)
		}
		if len(f.Data) > 32<<10 {
			t.Fatalf("frame %d carries %d bytes, over the 32 KiB budget", i, len(f.Data))
		}
		if f.Final {
			finals++
		}
	}
	if finals != 1 || !frames[len(frames)-1].Final {
		t.Fatalf("want exactly one final frame and it must be last; finals=%d", finals)
	}
}

// The worker only speaks session messages to a control plane that said it
// understands them, and re-announces on every connection.
func TestAnnouncesOnlyWhenTheFeatureIsListed(t *testing.T) {
	var got []*workerv1.WorkerMessage
	send := func(m *workerv1.WorkerMessage) bool { got = append(got, m); return true }
	rt := session.NewForTest(t, nil)

	rt.Connected(nil, send)
	if len(got) != 0 {
		t.Fatalf("sent %d messages to a control plane without terminal support", len(got))
	}
	rt.Disconnected()

	rt.Connected([]string{workerws.FeatureTerminalSessions}, send)
	if len(got) == 0 {
		t.Fatal("sent nothing after a welcome listing terminal_sessions")
	}
	a := got[0].GetSessionAnnounce()
	if a == nil || a.TmuxName == "" || a.AgentType == "" {
		t.Fatalf("first message = %v, want a complete SessionAnnounce", got[0])
	}
}

// Output before an id is assigned is dropped, and output after carries it.
func TestOutputCarriesTheAssignedID(t *testing.T) {
	var outs []*workerv1.SessionOutput
	send := func(m *workerv1.WorkerMessage) bool {
		if o := m.GetSessionOutput(); o != nil {
			outs = append(outs, o)
		}
		return true
	}
	rt := session.NewForTest(t, nil)
	rt.Connected([]string{workerws.FeatureTerminalSessions}, send)

	rt.PumpOnce([]byte("before"))
	if len(outs) != 0 {
		t.Fatalf("sent output before SessionAssigned")
	}
	rt.OnAssigned(&workerv1.SessionAssigned{SessionId: testSessionID})
	rt.PumpOnce([]byte("after"))
	if len(outs) != 1 || outs[0].SessionId != testSessionID {
		t.Fatalf("outs = %v, want one chunk stamped with the assigned id", outs)
	}
}

func TestEmptySnapshotStillSendsOneFinalFrame(t *testing.T) {
	var frames []*workerv1.SessionSnapshot
	send := func(m *workerv1.WorkerMessage) bool {
		if s := m.GetSessionSnapshot(); s != nil {
			frames = append(frames, s)
		}
		return true
	}
	rt := session.NewForTest(t, send)
	rt.EmitSnapshot("viewer-1", nil)

	if len(frames) != 1 || !frames[0].Final {
		t.Fatalf("want one final frame for an empty snapshot, got %d", len(frames))
	}
}

// A refused announce (RO_AGENT changed under a live session) leaves the id
// empty, so nothing is streamed.
func TestRefusedAnnounceStreamsNothing(t *testing.T) {
	var sent []*workerv1.WorkerMessage
	send := func(m *workerv1.WorkerMessage) bool { sent = append(sent, m); return true }
	rt := session.NewForTest(t, nil)
	rt.Connected([]string{workerws.FeatureTerminalSessions}, send)
	sent = nil

	rt.OnAssigned(&workerv1.SessionAssigned{
		Refusal: workerv1.SessionAssigned_REFUSAL_AGENT_MISMATCH,
		Detail:  `tmux session "ro-main" runs "other", not "claude-code"`,
	})
	rt.PumpOnce([]byte("output"))
	if len(sent) != 0 {
		t.Fatalf("sent %v after a refusal, want nothing", sent)
	}
}

// Assignment reports the current state straight away, so the control plane
// does not wait for the ticker.
func TestAssignedSendsStatusAtOnce(t *testing.T) {
	var statuses []*workerv1.SessionStatus
	send := func(m *workerv1.WorkerMessage) bool {
		if s := m.GetSessionStatus(); s != nil {
			statuses = append(statuses, s)
		}
		return true
	}
	rt := session.NewWithBackendForTest(t, sessiontest.NewBackend(nil), nil) // started, so RUNNING
	rt.Connected([]string{workerws.FeatureTerminalSessions}, send)
	rt.OnAssigned(&workerv1.SessionAssigned{SessionId: testSessionID})

	if len(statuses) != 1 || statuses[0].SessionId != testSessionID ||
		statuses[0].State != workerv1.SessionStatus_STATE_RUNNING {
		t.Fatalf("statuses = %v, want one RUNNING status for the assigned id", statuses)
	}
}

// After a disconnect nothing reaches the old queue, the id is forgotten, and
// the next connection announces again.
func TestReconnectForgetsTheIDAndAnnouncesAgain(t *testing.T) {
	var first, second []*workerv1.WorkerMessage
	rt := session.NewForTest(t, nil)
	features := []string{workerws.FeatureTerminalSessions}

	rt.Connected(features, func(m *workerv1.WorkerMessage) bool { first = append(first, m); return true })
	rt.OnAssigned(&workerv1.SessionAssigned{SessionId: testSessionID})
	rt.Disconnected()
	n := len(first)
	rt.PumpOnce([]byte("while offline"))
	if len(first) != n {
		t.Fatalf("sent to a closed connection's queue")
	}

	rt.Connected(features, func(m *workerv1.WorkerMessage) bool { second = append(second, m); return true })
	if len(second) != 1 || second[0].GetSessionAnnounce() == nil {
		t.Fatalf("second connection got %v, want one SessionAnnounce", second)
	}
	rt.PumpOnce([]byte("before the new assignment"))
	if len(second) != 1 {
		t.Fatalf("streamed under the previous connection's id: %v", second[1:])
	}
}

// Messages for another session are ignored.
func TestMessagesForAnotherSessionAreIgnored(t *testing.T) {
	fb := sessiontest.NewBackend(nil)
	rt := session.NewWithBackendForTest(t, fb, nil)
	var sent []*workerv1.WorkerMessage
	rt.Connected([]string{workerws.FeatureTerminalSessions},
		func(m *workerv1.WorkerMessage) bool { sent = append(sent, m); return true })
	rt.OnAssigned(&workerv1.SessionAssigned{SessionId: testSessionID})
	sent = nil

	other := "tsess_11111111111111111111111111"
	rt.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
		SessionInput: &workerv1.SessionInput{SessionId: other, Data: []byte("x")}}})
	rt.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionResize{
		SessionResize: &workerv1.SessionResize{SessionId: other, Cols: 10, Rows: 10}}})
	rt.OnAttach(context.Background(), &workerv1.SessionAttach{SessionId: other, ViewerId: "v"})

	if len(sent) != 0 {
		t.Fatalf("answered a message for another session: %v", sent)
	}
	if n := len(fb.Sizes()); n != 1 {
		t.Fatalf("sizes = %v, want only the start size", fb.Sizes())
	}
	// Input for the right session does arrive, so the check above is not
	// passing only because input never arrives.
	rt.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
		SessionInput: &workerv1.SessionInput{SessionId: testSessionID, Data: []byte("ok\r")}}})
	got, ok := fb.ReadInput(5 * time.Second)
	if !ok || string(got) != "ok\r" {
		t.Fatalf("input = %q, want ok\\r unchanged", got)
	}
	select {
	case extra := <-fb.Input():
		t.Fatalf("input for another session reached the pty: %q", extra)
	default:
	}
}

// Output produced while a snapshot is being captured is held and sent after
// the final snapshot frame, so the viewer gets scrollback then live output in
// order and nothing falls into the gap.
func TestAttachHoldsLiveOutputUntilTheSnapshotIsSent(t *testing.T) {
	fb := sessiontest.NewBackend(nil)
	fb.HoldCapture() // Capture blocks until ReleaseCapture
	var (
		mu   sync.Mutex
		sent []*workerv1.WorkerMessage
	)
	send := func(m *workerv1.WorkerMessage) bool {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, m)
		return true
	}
	rt := session.NewWithBackendForTest(t, fb, send)

	rt.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionAttach{
		SessionAttach: &workerv1.SessionAttach{SessionId: testSessionID, ViewerId: "v1", Cols: 120, Rows: 40}}})
	select {
	case <-fb.CaptureStarted():
	case <-time.After(5 * time.Second):
		t.Fatal("attach never captured scrollback")
	}
	rt.PumpOnce([]byte("live during capture"))

	mu.Lock()
	for _, m := range sent {
		if m.GetSessionOutput() != nil {
			mu.Unlock()
			t.Fatal("live output was sent while the snapshot was still being captured")
		}
	}
	mu.Unlock()
	fb.ReleaseCapture([]byte("scrollback"))

	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		var kinds []string
		for _, m := range sent {
			switch {
			case m.GetSessionSnapshot() != nil:
				kinds = append(kinds, "snapshot:"+string(m.GetSessionSnapshot().Data))
			case m.GetSessionOutput() != nil:
				kinds = append(kinds, "output:"+string(m.GetSessionOutput().Data))
			}
		}
		mu.Unlock()
		if len(kinds) == 2 {
			if kinds[0] != "snapshot:scrollback" || kinds[1] != "output:live during capture" {
				t.Fatalf("order = %v, want the snapshot then the held output", kinds)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %v, want a snapshot and one output", kinds)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if sz := fb.LastSize(); sz != (sessiontest.Size{Cols: 120, Rows: 40}) {
		t.Fatalf("attach size = %v, want 120x40", sz)
	}
}

// When the agent exits, the runtime reaps the child, reports STATE_EXITED,
// and does not announce again once that exit has been reported, so a
// reconnect cannot create a new session row for an agent that is gone.
func TestAgentExitIsReapedAndReportedOnce(t *testing.T) {
	statuses := make(chan *workerv1.SessionStatus, 16)
	var announces int
	var mu sync.Mutex
	send := func(m *workerv1.WorkerMessage) bool {
		mu.Lock()
		defer mu.Unlock()
		if s := m.GetSessionStatus(); s != nil {
			statuses <- s
		}
		if m.GetSessionAnnounce() != nil {
			announces++
		}
		return true
	}
	rt := session.NewPTYForTest(t, "sh", "-c", "printf 'bye\\n'; exit 0")
	features := []string{workerws.FeatureTerminalSessions}
	rt.Connected(features, send)
	rt.OnAssigned(&workerv1.SessionAssigned{SessionId: testSessionID})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	pid := rt.ChildPID(t)

	waitForState(t, statuses, workerv1.SessionStatus_STATE_EXITED)
	waitReaped(t, pid)

	rt.Disconnected()
	rt.Connected(features, send)
	mu.Lock()
	defer mu.Unlock()
	if announces != 1 {
		t.Fatalf("announced %d times, want no announce after the exit was reported", announces)
	}
}

// Close reaps the child: pty.Session.Close alone would leave a zombie.
func TestCloseReapsTheChild(t *testing.T) {
	rt := session.NewPTYForTest(t, "sh", "-c", "sleep 30")
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	pid := rt.ChildPID(t)
	if err := rt.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	waitReaped(t, pid)
}

// A child that ignores SIGHUP is killed after the grace period, and still
// reaped.
func TestCloseKillsAChildThatIgnoresHangup(t *testing.T) {
	var (
		mu  sync.Mutex
		out strings.Builder
	)
	send := func(m *workerv1.WorkerMessage) bool {
		mu.Lock()
		defer mu.Unlock()
		if o := m.GetSessionOutput(); o != nil {
			out.Write(o.Data)
		}
		return true
	}
	rt := session.NewPTYForTest(t, "sh", "-c", "trap '' HUP; printf 'armed\\n'; while :; do sleep 1; done")
	session.SetKillAfterForTest(rt, 200*time.Millisecond)
	rt.Connected([]string{workerws.FeatureTerminalSessions}, send)
	rt.OnAssigned(&workerv1.SessionAssigned{SessionId: testSessionID})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	pid := rt.ChildPID(t)
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return strings.Contains(out.String(), "armed") })
	start := time.Now()
	if err := rt.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("close took %v", d)
	}
	waitReaped(t, pid)
}

// The whole runtime against real tmux: output streams, input arrives, attach
// returns scrollback, the history limit is applied, and Close detaches the
// client (reaped) while the tmux session lives on.
func TestTmuxRuntimeEndToEnd(t *testing.T) {
	if err := (pty.Tmux{}).Available(); err != nil {
		t.Skipf("tmux not installed: %v", err)
	}
	socket := "ro_test_" + ids.New(ids.TerminalSession)
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })

	var (
		mu   sync.Mutex
		out  bytes.Buffer
		snap bytes.Buffer
		fin  bool
	)
	send := func(m *workerv1.WorkerMessage) bool {
		mu.Lock()
		defer mu.Unlock()
		if o := m.GetSessionOutput(); o != nil {
			out.Write(o.Data)
		}
		if s := m.GetSessionSnapshot(); s != nil && s.ViewerId == "v1" {
			snap.Write(s.Data)
			fin = fin || s.Final
		}
		return true
	}
	rt := session.NewTmuxForTest(t, socket, 4321, "sh", "-c", `printf 'ready-marker\n'; read line; printf 'child got <%s>\n' "$line"; sleep 30`)
	rt.Connected([]string{workerws.FeatureTerminalSessions}, send)
	rt.OnAssigned(&workerv1.SessionAssigned{SessionId: testSessionID})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	pid := rt.ChildPID(t)

	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return strings.Contains(out.String(), "ready-marker") })
	rt.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{
		SessionInput: &workerv1.SessionInput{SessionId: testSessionID, Data: []byte("ping\r")}}})
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return strings.Contains(out.String(), "child got <ping>") })

	rt.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionAttach{
		SessionAttach: &workerv1.SessionAttach{SessionId: testSessionID, ViewerId: "v1", Cols: 100, Rows: 30}}})
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return fin })
	mu.Lock()
	if !strings.Contains(snap.String(), "ready-marker") {
		t.Errorf("snapshot = %q, want it to contain ready-marker", snap.String())
	}
	mu.Unlock()

	hl, err := exec.Command("tmux", "-L", socket, "display-message", "-p", "-t", "probe", "#{history_limit}").Output()
	if err != nil || strings.TrimSpace(string(hl)) != "4321" {
		t.Errorf("history_limit = %q (%v), want 4321", hl, err)
	}

	if err := rt.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	waitReaped(t, pid)
	if err := exec.Command("tmux", "-L", socket, "has-session", "-t", "=probe").Run(); err != nil {
		t.Fatalf("tmux session did not survive the runtime closing: %v", err)
	}
}

func waitForState(t *testing.T, ch <-chan *workerv1.SessionStatus, want workerv1.SessionStatus_State) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case s := <-ch:
			if s.State == want {
				return
			}
		case <-deadline:
			t.Fatalf("no %v status within 5s", want)
		}
	}
}

// waitReaped waits until pid no longer exists. A zombie still answers
// kill(pid, 0); only a reaped process gives ESRCH.
func waitReaped(t *testing.T, pid int) {
	t.Helper()
	waitFor(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5s")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A client detached from elsewhere ("tmux attach -d" over SSH) while the
// session still runs is replaced by a new one, and streaming continues. Only
// the end of the session itself is an exit.
func TestDetachedClientIsReplacedAndExitIsReported(t *testing.T) {
	fb := sessiontest.NewBackend(nil)
	var (
		mu       sync.Mutex
		out      strings.Builder
		statuses []workerv1.SessionStatus_State
	)
	send := func(m *workerv1.WorkerMessage) bool {
		mu.Lock()
		defer mu.Unlock()
		if o := m.GetSessionOutput(); o != nil {
			out.Write(o.Data)
		}
		if s := m.GetSessionStatus(); s != nil {
			statuses = append(statuses, s.State)
		}
		return true
	}
	session.NewWithBackendForTest(t, fb, send)

	fb.Detach()
	waitFor(t, func() bool { return fb.Starts() == 2 })
	waitFor(t, func() bool { return fb.Print([]byte("still streaming")) == nil })
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return strings.Contains(out.String(), "still streaming") })
	mu.Lock()
	if slices.Contains(statuses, workerv1.SessionStatus_STATE_EXITED) {
		mu.Unlock()
		t.Fatal("a detach was reported as an exit")
	}
	mu.Unlock()

	fb.Exit()
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Contains(statuses, workerv1.SessionStatus_STATE_EXITED)
	})
	if n := fb.Starts(); n != 2 {
		t.Fatalf("started %d clients, want no new client after the session ended", n)
	}
}
