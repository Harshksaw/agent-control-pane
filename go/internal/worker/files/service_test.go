package files

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// gate blocks the reads that reach it until it is opened.
type gate struct {
	entered chan struct{}
	open    chan struct{}
	once    sync.Once
}

func newGate() *gate { return &gate{entered: make(chan struct{}, 64), open: make(chan struct{})} }

func (g *gate) hook() { g.entered <- struct{}{}; <-g.open }

func (g *gate) release() { g.once.Do(func() { close(g.open) }) }

func (g *gate) waitEntered(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-g.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("a read never started")
		}
	}
}

// At most MaxInFlight requests run per connection; one more is refused
// with CODE_BUSY at once, and a freed slot is used again.
func TestBusyBeyondFourInFlight(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "f")
	write(t, f, []byte("x"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	g := newGate()
	t.Cleanup(g.release)
	s.readHook = g.hook
	for i := range MaxInFlight {
		s.Handle(readMsg(fmt.Sprintf("req_%d", i), f, false))
	}
	g.waitEntered(t, MaxInFlight)

	_, _, ferr := checkParts(t, func() []*workerv1.FilesReply { s.Handle(readMsg("req_busy", f, false)); return p.wait(t, "req_busy") }())
	if ferr.GetCode() != workerv1.FilesError_CODE_BUSY {
		t.Fatalf("a fifth request = %v, want CODE_BUSY", ferr)
	}
	// Listings take slots too.
	s.Handle(listMsg("req_busy_list", root))
	if _, _, ferr := checkParts(t, p.wait(t, "req_busy_list")); ferr.GetCode() != workerv1.FilesError_CODE_BUSY {
		t.Fatalf("a fifth request = %v, want CODE_BUSY", ferr)
	}

	g.release()
	for i := range MaxInFlight {
		if _, c, ferr := checkParts(t, p.wait(t, fmt.Sprintf("req_%d", i))); ferr != nil || string(c.GetData()) != "x" {
			t.Fatalf("request %d = %v, %v", i, c, ferr)
		}
	}
	// Every slot is free again.
	for i := range MaxInFlight + 1 {
		s.Handle(listMsg(fmt.Sprintf("again_%d", i), root))
	}
	busy := 0
	for i := range MaxInFlight + 1 {
		if _, _, ferr := checkParts(t, p.wait(t, fmt.Sprintf("again_%d", i))); ferr.GetCode() == workerv1.FilesError_CODE_BUSY {
			busy++
		}
	}
	if busy > 1 {
		t.Fatalf("%d of five requests were busy after the slots were freed", busy)
	}
}

// At its deadline a request is answered CODE_FAILED "timed out", but its
// slot stays taken until the read really returns: at most MaxInFlight reads
// are ever stuck, across a reconnect too. Once every slot is held so,
// requests are refused CODE_STUCK; once one read returns, they are served.
// The late results are dropped.
func TestDeadlineAnswersAndKeepsTheSlot(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "f")
	write(t, f, []byte("x"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace), RequestTimeout: 200 * time.Millisecond})
	g := newGate()
	t.Cleanup(g.release)
	var stuck atomic.Int32
	s.readHook = func() {
		if stuck.Add(1) <= MaxInFlight {
			g.hook()
		}
	}
	start := time.Now()
	for i := range MaxInFlight {
		s.Handle(readMsg(fmt.Sprintf("hung_%d", i), f, false))
	}
	g.waitEntered(t, MaxInFlight)
	for i := range MaxInFlight {
		_, _, ferr := checkParts(t, p.wait(t, fmt.Sprintf("hung_%d", i)))
		if ferr.GetCode() != workerv1.FilesError_CODE_FAILED || ferr.GetDetail() != "timed out" {
			t.Fatalf("hung read %d = %v, want CODE_FAILED timed out", i, ferr)
		}
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("answered after %v", d)
	}
	// The stuck reads still hold every slot, on this connection and the next.
	if _, _, ferr := ask(t, s, p, readMsg("next", f, false)); ferr.GetCode() != workerv1.FilesError_CODE_STUCK {
		t.Fatalf("with four reads stuck: %v, want CODE_STUCK", ferr)
	}
	s.Disconnected()
	p2 := newPeer()
	s.Connected([]string{workerws.FeatureFileBrowser}, p2.send)
	if _, _, ferr := ask(t, s, p2, listMsg("after_reconnect", root)); ferr.GetCode() != workerv1.FilesError_CODE_STUCK {
		t.Fatalf("after a reconnect with four reads stuck: %v, want CODE_STUCK", ferr)
	}

	// The reads return: their slots are free, and their results dropped.
	g.release()
	deadline := time.After(5 * time.Second)
	for i := 0; ; i++ {
		_, c, ferr := ask(t, s, p2, readMsg(fmt.Sprintf("later_%d", i), f, false))
		if ferr == nil && string(c.GetData()) == "x" {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("slots never freed: %v", ferr)
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(50 * time.Millisecond)
	for i := range MaxInFlight {
		id := fmt.Sprintf("hung_%d", i)
		if n := len(p.replies(id)) + len(p2.replies(id)); n != 1 {
			t.Fatalf("%s got %d replies, want the time-out alone", id, n)
		}
	}
}

func TestTheWorkerAnswersBeforeTheControlPlaneGivesUp(t *testing.T) {
	if RequestTimeout >= 10*time.Second {
		t.Fatalf("RequestTimeout = %v; the control plane gives up at 10 s", RequestTimeout)
	}
	s := New(Config{}, quietLog())
	defer func() { _ = s.Close() }()
	if s.cfg.RequestTimeout != 8*time.Second {
		t.Fatalf("default deadline = %v, want 8 s", s.cfg.RequestTimeout)
	}
}

// A deadline that passes while parts wait for a full queue ends the reply
// with the time-out, which the control plane takes over the parts already
// sent; no part is skipped.
func TestDeadlineWhileSending(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "big")
	write(t, f, []byte(strings.Repeat("a", 200<<10)))
	s, p := newService(t, Config{Roots: roots(t, root, workspace), RequestTimeout: 300 * time.Millisecond})
	var parts atomic.Int32
	var full atomic.Bool
	p.setAccept(func(m *workerv1.WorkerMessage) bool {
		if m.GetFilesReply().GetError() != nil {
			return true
		}
		if parts.Add(1) > 2 {
			full.Store(true) // the queue stays full after two parts
			return false
		}
		return true
	})
	s.Handle(readMsg("req_1", f, false))
	rs := p.wait(t, "req_1")
	if len(rs) != 3 || rs[0].GetContent() == nil || rs[1].GetContent() == nil || rs[2].GetError().GetDetail() != "timed out" || !rs[2].GetLast() {
		t.Fatalf("replies = %d, want two parts then the time-out", len(rs))
	}
	if rs[0].GetLast() || rs[1].GetLast() {
		t.Fatal("a part before the time-out has last set")
	}
}

// A full queue only delays a reply: parts are retried until queued.
func TestAFullQueueDelaysParts(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "big")
	data := strings.Repeat("abc", 100<<10)
	write(t, f, []byte(data))
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	var n atomic.Int32
	p.setAccept(func(*workerv1.WorkerMessage) bool { return n.Add(1)%3 == 0 }) // two of three refused
	_, c, ferr := ask(t, s, p, readMsg("req_1", f, false))
	if ferr != nil || string(c.GetData()) != data {
		t.Fatalf("read through a busy queue: %v, %d bytes", ferr, len(c.GetData()))
	}
}

// Nothing is sent for a request once its connection has ended, and a
// connection that did not negotiate file_browser gets no answers.
func TestConnectionsEndRequests(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "f")
	write(t, f, []byte("x"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	g := newGate()
	t.Cleanup(g.release)
	s.readHook = g.hook
	s.Handle(readMsg("req_1", f, false))
	g.waitEntered(t, 1)
	s.Disconnected()
	g.release()
	s.Handle(readMsg("req_2", f, false))
	time.Sleep(100 * time.Millisecond)
	if rs := p.replies("req_1"); len(rs) != 0 {
		t.Fatalf("req_1 got %v after the connection ended", rs)
	}
	if rs := p.replies("req_2"); len(rs) != 0 {
		t.Fatalf("req_2 got %v while offline", rs)
	}

	s.readHook = nil
	old := newPeer()
	s.Connected([]string{workerws.FeatureTerminalSessions}, old.send)
	s.Handle(readMsg("req_3", f, false))
	time.Sleep(100 * time.Millisecond)
	if len(old.replies("req_3")) != 0 {
		t.Fatal("answered on a connection without file_browser")
	}

	// A new connection with the feature is served, and its slots are its own.
	p2 := newPeer()
	s.Connected([]string{workerws.FeatureFileBrowser}, p2.send)
	if _, c, ferr := ask(t, s, p2, readMsg("req_4", f, false)); ferr != nil || string(c.GetData()) != "x" {
		t.Fatalf("on the new connection: %v, %v", c, ferr)
	}
}

// Close waits for the requests being answered, and stops git.
func TestCloseStopsRequests(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	hang := filepath.Join(filepath.Dir(root), "hang.sh")
	write(t, hang, []byte("#!/bin/sh\nsleep 30\n"))
	if err := chmodX(hang); err != nil {
		t.Fatal(err)
	}
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: hang})
	s.Handle(listMsg("req_1", repo))
	time.Sleep(100 * time.Millisecond)
	done := make(chan struct{})
	go func() { _ = s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	if rs := p.replies("req_1"); len(rs) != 0 {
		t.Fatalf("answered after Close: %v", rs)
	}
	s.Handle(listMsg("req_2", repo))
	time.Sleep(50 * time.Millisecond)
	if rs := p.replies("req_2"); len(rs) != 0 {
		t.Fatalf("answered after Close: %v", rs)
	}
}

// Requests without a usable id are dropped; an unknown kind is refused.
func TestOddRequests(t *testing.T) {
	root, workspace := testTree(t)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	s.Handle(listMsg("", root))
	s.Handle(listMsg(strings.Repeat("r", maxRequestID+1), root))
	s.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionInput{SessionInput: &workerv1.SessionInput{}}})
	s.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_FilesRequest{FilesRequest: &workerv1.FilesRequest{RequestId: "req_nokind"}}})
	_, _, ferr := checkParts(t, p.wait(t, "req_nokind"))
	if ferr.GetCode() != workerv1.FilesError_CODE_FAILED {
		t.Fatalf("a request of no kind = %v, want CODE_FAILED", ferr)
	}
	p.mu.Lock()
	n := len(p.got)
	p.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d replies, want only the one for req_nokind", n)
	}
	// The longest id answered still fits.
	id := strings.Repeat("r", maxRequestID)
	if l, _, ferr := ask(t, s, p, listMsg(id, root)); ferr != nil || l.GetPath() != root {
		t.Fatalf("longest id: %v, %v", l, ferr)
	}
}

// Many requests at once, from many goroutines, over a connection that
// comes and goes: no race, no reply on the wrong connection.
func TestConcurrentRequestsAndReconnects(t *testing.T) {
	root, workspace := testTree(t)
	for i := range 20 {
		write(t, filepath.Join(root, fmt.Sprintf("f%d", i)), []byte(strings.Repeat("x", i*1000)))
	}
	s := New(Config{Roots: roots(t, root, workspace)}, quietLog())
	t.Cleanup(func() { _ = s.Close() })
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			p := newPeer()
			s.Connected([]string{workerws.FeatureFileBrowser}, p.send)
			time.Sleep(time.Millisecond)
			s.Disconnected()
		}
	}()
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				if i%2 == 0 {
					s.Handle(listMsg(fmt.Sprintf("l_%d_%d", g, i), root))
				} else {
					s.Handle(readMsg(fmt.Sprintf("r_%d_%d", g, i), filepath.Join(root, fmt.Sprintf("f%d", i%20)), false))
				}
			}
		}()
	}
	time.Sleep(200 * time.Millisecond)
	close(stop)
	wg.Wait()

	// After the storm, a steady connection is fully served.
	p := newPeer()
	s.Connected([]string{workerws.FeatureFileBrowser}, p.send)
	if l, _, ferr := ask(t, s, p, listMsg("final", root)); ferr != nil || len(l.GetEntries()) != 20 {
		t.Fatalf("after reconnects: %v, %v", l, ferr)
	}
}

// Slots taken by work still inside its deadline are busy, not stuck, even
// when the others are stuck; and a request whose connection ends keeps its
// slot until its work returns.
func TestBusyIsNotStuck(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "f")
	write(t, f, []byte("x"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace), RequestTimeout: 300 * time.Millisecond})
	stuckGate, slowGate := newGate(), newGate()
	t.Cleanup(stuckGate.release)
	t.Cleanup(slowGate.release)
	var n atomic.Int32
	s.readHook = func() {
		switch k := n.Add(1); {
		case k <= MaxInFlight-1:
			stuckGate.hook()
		case k == MaxInFlight:
			slowGate.hook()
		}
	}
	for i := range MaxInFlight - 1 {
		s.Handle(readMsg(fmt.Sprintf("stuck_%d", i), f, false))
	}
	stuckGate.waitEntered(t, MaxInFlight-1)
	for i := range MaxInFlight - 1 {
		p.wait(t, fmt.Sprintf("stuck_%d", i)) // timed out
	}
	// The fourth read starts now, and its connection ends at once.
	s.Handle(readMsg("slow", f, false))
	slowGate.waitEntered(t, 1)
	s.Disconnected()
	p2 := newPeer()
	s.Connected([]string{workerws.FeatureFileBrowser}, p2.send)
	if _, _, ferr := ask(t, s, p2, readMsg("busy", f, false)); ferr.GetCode() != workerv1.FilesError_CODE_BUSY {
		t.Fatalf("three stuck, one inside its deadline: %v, want CODE_BUSY", ferr)
	}
	// Past its deadline, the fourth is stuck too, though its connection is gone.
	time.Sleep(400 * time.Millisecond)
	if _, _, ferr := ask(t, s, p2, readMsg("stuck", f, false)); ferr.GetCode() != workerv1.FilesError_CODE_STUCK {
		t.Fatalf("four past their deadline: %v, want CODE_STUCK", ferr)
	}
	if len(p.replies("slow")) != 0 || len(p2.replies("slow")) != 0 {
		t.Fatal("a request whose connection ended was answered")
	}
	slowGate.release()
	deadline := time.After(5 * time.Second)
	for i := 0; ; i++ {
		_, _, ferr := ask(t, s, p2, listMsg(fmt.Sprintf("later_%d", i), root))
		if ferr == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("the returned read's slot was never freed: %v", ferr)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// The moment the fourth "timed out" has been sent, a request is refused
// CODE_STUCK, not CODE_BUSY: being stuck is decided at admission from each
// slot's start time, so it never lags the time-out.
func TestStuckNeverLagsTheTimeOut(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "f")
	write(t, f, []byte("x"))
	for iter := range 20 {
		s, p := newService(t, Config{Roots: roots(t, root, workspace), RequestTimeout: 50 * time.Millisecond})
		g := newGate()
		s.readHook = g.hook
		for i := range MaxInFlight {
			s.Handle(readMsg(fmt.Sprintf("hung_%d", i), f, false))
		}
		g.waitEntered(t, MaxInFlight)
		for i := range MaxInFlight {
			p.wait(t, fmt.Sprintf("hung_%d", i))
		}
		_, _, ferr := ask(t, s, p, readMsg("next", f, false))
		g.release()
		if ferr.GetCode() != workerv1.FilesError_CODE_STUCK {
			t.Fatalf("round %d, right after four time-outs: %v, want CODE_STUCK", iter, ferr)
		}
	}
}

// A listing blocked past its deadline holds its slot and counts as stuck,
// as a read does.
func TestStuckCountsBlockedListings(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "f")
	write(t, f, []byte("x"))
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	s, p := newService(t, Config{Roots: roots(t, root, workspace), RequestTimeout: 200 * time.Millisecond})
	g := newGate()
	t.Cleanup(g.release)
	s.readHook = g.hook
	block := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(block) }) }
	t.Cleanup(unblock)
	// The listing blocks in the ownership check's stat, as on a hung mount.
	s.meta = func(path string, follow bool) (fileMeta, error) { <-block; return statMeta(path, follow) }
	for i := range MaxInFlight - 1 {
		s.Handle(readMsg(fmt.Sprintf("hung_%d", i), f, false))
	}
	g.waitEntered(t, MaxInFlight-1)
	s.Handle(listMsg("hung_list", repo))
	for _, id := range []string{"hung_0", "hung_1", "hung_2", "hung_list"} {
		p.wait(t, id)
	}
	if _, _, ferr := ask(t, s, p, readMsg("next", f, false)); ferr.GetCode() != workerv1.FilesError_CODE_STUCK {
		t.Fatalf("three reads and a listing past their deadline: %v, want CODE_STUCK", ferr)
	}
	unblock()
	g.release()
	deadline := time.After(5 * time.Second)
	for s.held() != 0 {
		select {
		case <-deadline:
			t.Fatalf("%d slots still held after the operations returned", s.held())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// A result that finishes after its connection closed, within its deadline,
// is dropped: never sent on the newer connection. Its slot is freed.
func TestLateResultNeverSentOnANewConnection(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "f")
	write(t, f, []byte("x"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	g := newGate()
	t.Cleanup(g.release)
	s.readHook = g.hook
	s.Handle(readMsg("late", f, false))
	s.Handle(listMsg("late_list", root))
	g.waitEntered(t, 1)
	s.Disconnected()
	p2 := newPeer()
	s.Connected([]string{workerws.FeatureFileBrowser}, p2.send)
	g.release()
	deadline := time.After(5 * time.Second)
	for s.held() != 0 {
		select {
		case <-deadline:
			t.Fatalf("%d slots still held", s.held())
		case <-time.After(5 * time.Millisecond):
		}
	}
	s.readHook = nil
	if _, c, ferr := ask(t, s, p2, readMsg("fresh", f, false)); ferr != nil || string(c.GetData()) != "x" {
		t.Fatalf("on the new connection: %v, %v", c, ferr)
	}
	if n := len(p2.replies("late")) + len(p2.replies("late_list")); n != 0 {
		t.Fatalf("%d replies for the old connection's requests sent on the new one", n)
	}
	if n := len(p.replies("late")); n != 0 {
		t.Fatalf("the late result was sent on its closed connection")
	}
}
