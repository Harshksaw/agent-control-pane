package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/contextslot"
)

// The context slot end to end (D-069, spec 2026-11-03-context-slot-design.md,
// task C5): the real control plane, a real worker writing to a real folder,
// and the owner's upload over HTTP, while the agent prints, the owner types
// and heartbeats flow.

// contextFile is ContextFile as the API sends it.
type contextFile struct {
	Path         string `json:"path"`
	RelativePath string `json:"relative_path"`
	Name         string `json:"name"`
	Size         uint64 `json:"size"`
	SHA256       string `json:"sha256"`
}

// stream is size bytes of a fixed pseudo-random stream, and its sha256.
func stream(size int64) io.Reader { return io.LimitReader(mrand.NewChaCha8([32]byte{5}), size) }

func streamSum(t *testing.T, size int64) string {
	t.Helper()
	h := sha256.New()
	if _, err := io.Copy(h, stream(size)); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func fileSum(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func contextPath(workerID, directory, name string) string {
	return "/api/v1/workers/" + workerID + "/context?directory=" + url.QueryEscape(directory) + "&name=" + url.QueryEscape(name)
}

// upload posts size bytes of stream as the browser does. It never touches t,
// so a goroutine can use it.
func (u *user) upload(workerID, directory, name string, size int64) (int, contextFile, string, error) {
	req, err := http.NewRequest(http.MethodPost, u.cp.URL+contextPath(workerID, directory, name), stream(size))
	if err != nil {
		return 0, contextFile{}, "", err
	}
	req.ContentLength = size
	req.Header.Set("Origin", u.cp.URL)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: u.token})
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return 0, contextFile{}, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		var p problemBody
		_ = json.NewDecoder(resp.Body).Decode(&p)
		return resp.StatusCode, contextFile{}, p.Code, nil
	}
	var f contextFile
	return resp.StatusCode, f, "", json.NewDecoder(resp.Body).Decode(&f)
}

// keystrokes types a numbered line every gap until stop, and records how long
// each took to reach the agent. done closes when the typist has returned, so
// two never read the terminal's input at once.
type keystrokes struct {
	mu        sync.Mutex
	latencies []time.Duration
	lost      []string
	done      chan struct{}
}

func typeWhile(tb *tab, w *workerProc, gap time.Duration, stop <-chan struct{}) *keystrokes {
	k := &keystrokes{done: make(chan struct{})}
	go func() {
		defer close(k.done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(gap):
			}
			line := fmt.Sprintf("key %d\r", i)
			sent := time.Now()
			// Not tb.send, which fails the test from this goroutine.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := tb.conn.Write(ctx, websocket.MessageBinary, append([]byte{0x01}, line...))
			cancel()
			if err != nil {
				k.mu.Lock()
				k.lost = append(k.lost, fmt.Sprintf("%q not sent: %v", line, err))
				k.mu.Unlock()
				return
			}
			in, ok := w.backend.ReadInput(10 * time.Second)
			k.mu.Lock()
			if !ok || string(in) != line {
				k.lost = append(k.lost, fmt.Sprintf("%q got %q %v", line, in, ok))
			} else {
				k.latencies = append(k.latencies, time.Since(sent))
			}
			k.mu.Unlock()
		}
	}()
	return k
}

// summary is the median and the worst latency, and what was lost.
func (k *keystrokes) summary() (n int, median, worst time.Duration, lost []string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	l := slices.Clone(k.latencies)
	slices.Sort(l)
	if len(l) > 0 {
		median, worst = l[len(l)/2], l[len(l)-1]
	}
	return len(l), median, worst, slices.Clone(k.lost)
}

// gitStatus is `git status --porcelain` in dir.
func gitStatus(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain").CombinedOutput()
	if err != nil {
		t.Fatalf("git status: %v: %s", err, out)
	}
	return string(out)
}

// partFiles lists the upload part files left in a slot.
func partFiles(t *testing.T, slot string) []string {
	t.Helper()
	entries, err := os.ReadDir(slot)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".upload-") && strings.HasSuffix(e.Name(), ".part") {
			parts = append(parts, e.Name())
		}
	}
	return parts
}

// D-069, task C5: a file at the limit, 50 MiB, through a real worker, checked
// by hash on disk, while the agent prints heavily and the owner types. Every
// keystroke reaches the agent and its latency is recorded, heartbeats keep
// being recorded on the same connection, git stays clean, and the file can
// be listed and removed.
func TestA50MiBUploadCrossesWhileTheTerminalKeepsUp(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	proxy := startFrameProxy(t, cp)
	// Heartbeats as the worker sends them, and their acks as the gateway
	// answers them: both must keep crossing during the upload.
	var heartbeats, acks, chunks atomic.Int64
	proxy.onWorker(func(m *workerv1.WorkerMessage) verdict {
		if m.GetHeartbeat() != nil {
			heartbeats.Add(1)
		}
		return pass
	})
	proxy.onControlPlane(func(m *workerv1.ControlPlaneMessage) verdict {
		if m.GetContextRequest().GetChunk() != nil {
			chunks.Add(1)
		}
		if m.GetHeartbeatAck() != nil {
			acks.Add(1)
		}
		return pass
	})
	w, root := startFilesWorker(t, cp, owner, proxy.URL)
	app := filepath.Join(root, "app")
	gitBefore := gitStatus(t, app)
	tb := owner.openStream(owner.waitForSession(w.ID).ID, 100, 30)
	tb.ReadSnapshot()
	output := collectOutput(tb)
	printer(t, w)
	_, session, beatBefore := heartbeatOf(t, owner, w.ID)

	// A baseline: keystrokes while the agent prints, before any upload.
	stopBase := make(chan struct{})
	base := typeWhile(tb, w, 100*time.Millisecond, stopBase)
	time.Sleep(2 * time.Second)
	close(stopBase)
	<-base.done
	baseN, baseMedian, baseWorst, baseLost := base.summary()

	type result struct {
		status int
		file   contextFile
		code   string
		err    error
		took   time.Duration
	}
	done := make(chan result, 1)
	hbAtStart, acksAtStart := heartbeats.Load(), acks.Load()
	go func() {
		start := time.Now()
		var r result
		r.status, r.file, r.code, r.err = owner.upload(w.ID, app, "spec.pdf", contextslot.MaxFileBytes)
		r.took = time.Since(start)
		done <- r
	}()
	stopTyping := make(chan struct{})
	during := typeWhile(tb, w, 100*time.Millisecond, stopTyping)
	var r result
	select {
	case r = <-done:
	case <-time.After(4 * time.Minute):
		t.Fatal("the 50 MiB upload did not end in 4 minutes")
	}
	close(stopTyping)
	<-during.done
	hbDuring, acksDuring := heartbeats.Load()-hbAtStart, acks.Load()-acksAtStart
	n, median, worst, lost := during.summary()
	t.Logf("50 MiB in %v (%.1f MiB/s), %d chunks, %d heartbeats and %d acks during it", r.took.Round(time.Millisecond),
		float64(contextslot.MaxFileBytes)/(1<<20)/r.took.Seconds(), chunks.Load(), hbDuring, acksDuring)
	t.Logf("keystrokes before: %d, median %v, worst %v; during: %d, median %v, worst %v",
		baseN, baseMedian, baseWorst, n, median, worst)

	if r.err != nil || r.status != http.StatusCreated {
		t.Fatalf("upload = %d %s %v, want 201", r.status, r.code, r.err)
	}
	sum := streamSum(t, contextslot.MaxFileBytes)
	stored := filepath.Join(app, ".ro-context", "spec.pdf")
	if r.file.Size != contextslot.MaxFileBytes || r.file.SHA256 != sum || r.file.Path != stored || r.file.RelativePath != ".ro-context/spec.pdf" {
		t.Fatalf("stored = %+v; want %s at %s", r.file, sum, stored)
	}
	if got := fileSum(t, stored); got != sum {
		t.Fatalf("the file on disk hashes to %s, want %s", got, sum)
	}
	if got := chunks.Load(); got != contextslot.MaxFileBytes/(32<<10) {
		t.Errorf("%d chunks crossed, want %d", got, contextslot.MaxFileBytes/(32<<10))
	}
	if len(baseLost) > 0 || len(lost) > 0 {
		t.Fatalf("keystrokes lost: before %v, during %v", baseLost, lost)
	}
	if n < 5 {
		t.Fatalf("only %d keystrokes measured during the upload", n)
	}
	// Spec §4.2: a keystroke waits behind at most 128 KiB of the upload. On a
	// loopback that is a few milliseconds; 1 s leaves room for a loaded
	// machine and the race detector, and still catches a keystroke stuck
	// behind the file.
	if worst > time.Second {
		t.Errorf("the slowest keystroke during the upload took %v", worst)
	}
	// The e2e heartbeat is every second: an upload of 2 s or more always
	// spans one, both ways.
	if r.took >= 2*time.Second && (hbDuring == 0 || acksDuring == 0) {
		t.Errorf("%d heartbeats and %d acks crossed during a %v upload", hbDuring, acksDuring, r.took)
	}
	marker := fmt.Sprintf("<after %d>", time.Now().UnixNano())
	if err := w.backend.Print([]byte(marker)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "the agent's output after the upload", func() bool { return strings.Contains(output.String(), marker) })
	status, again, beatAfter := heartbeatOf(t, owner, w.ID)
	if status != "online" || again != session || !beatAfter.After(beatBefore) || proxy.Accepted() != 1 {
		t.Fatalf("worker = %s, session %s, last heartbeat %v (was %v), %d connections; want online on its first connection",
			status, again, beatAfter, beatBefore, proxy.Accepted())
	}

	// The slot is ignored by git, holds no part file, and is listed.
	if got := gitStatus(t, app); got != gitBefore {
		t.Fatalf("git status changed:\nbefore:\n%s\nafter:\n%s", gitBefore, got)
	}
	if p := partFiles(t, filepath.Join(app, ".ro-context")); len(p) != 0 {
		t.Fatalf("part files left: %v", p)
	}
	l := owner.listFiles(w.ID, filepath.Join(app, ".ro-context"))
	if got := names(l); got != ".gitignore spec.pdf" {
		t.Fatalf("the slot lists %s", got)
	}

	// Removed: the file is gone, the slot stays.
	if got := owner.call(http.MethodDelete, contextPath(w.ID, app, "spec.pdf"), nil, nil); got != http.StatusNoContent {
		t.Fatalf("remove = %d, want 204", got)
	}
	if _, err := os.Stat(stored); !os.IsNotExist(err) {
		t.Fatalf("the file is still there after its removal: %v", err)
	}
	if got := owner.call(http.MethodDelete, contextPath(w.ID, app, "spec.pdf"), nil, nil); got != http.StatusNotFound {
		t.Fatalf("a second remove = %d, want 404", got)
	}
}

// D-069, task C5: the worker's connection drops mid-upload. The upload fails,
// the worker deletes its part file, and once it is back a new upload works.
func TestADisconnectMidUploadLeavesNoPartFile(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	proxy := startFrameProxy(t, cp)
	var chunks atomic.Int64
	var partSeen atomic.Bool
	var slot string // set before the upload begins
	proxy.onControlPlane(func(m *workerv1.ControlPlaneMessage) verdict {
		if m.GetContextRequest().GetChunk() != nil && chunks.Add(1) == 64 {
			// 2 MiB in: the part file holds most of it. Seen here, before the
			// cut, so the check below is of a file that existed.
			if entries, err := os.ReadDir(slot); err == nil {
				for _, e := range entries {
					if strings.HasPrefix(e.Name(), ".upload-") && strings.HasSuffix(e.Name(), ".part") {
						partSeen.Store(true)
					}
				}
			}
			return hangUpAfter
		}
		return pass
	})
	w, root := startFilesWorker(t, cp, owner, proxy.URL)
	app := filepath.Join(root, "app")
	slot = filepath.Join(app, ".ro-context")

	status, _, code, err := owner.upload(w.ID, app, "cut.bin", 20<<20)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if status == http.StatusCreated {
		t.Fatal("an upload cut off mid-way was stored")
	}
	// The control plane sees the connection go and says so at once (spec
	// §4.4), not after its 30 s stall as a timeout.
	if status != http.StatusConflict || code != "worker_offline" {
		t.Errorf("the cut upload answered %d %q; want 409 worker_offline", status, code)
	}
	if !partSeen.Load() {
		t.Fatal("no part file was in the slot when the link was cut")
	}
	waitFor(t, 10*time.Second, "the part file to be deleted", func() bool { return len(partFiles(t, slot)) == 0 })
	if _, err := os.Stat(filepath.Join(slot, "cut.bin")); !os.IsNotExist(err) {
		t.Fatalf("cut.bin exists: %v", err)
	}

	waitFor(t, 30*time.Second, "the worker to reconnect", func() bool {
		s, _, _ := heartbeatOf(t, owner, w.ID)
		return s == "online" && proxy.Accepted() >= 2
	})
	status, f, code, err := owner.upload(w.ID, app, "after.bin", 1<<20)
	if err != nil || status != http.StatusCreated || f.SHA256 != streamSum(t, 1<<20) {
		t.Fatalf("the upload after the reconnect = %d %s %v %+v", status, code, err, f)
	}
	if p := partFiles(t, slot); len(p) != 0 {
		t.Fatalf("part files left: %v", p)
	}
}

// slowProxy forwards the worker's connection to the control plane, each read
// of up to 4 KiB delayed by latency plus its time at rate bytes a second, each
// way: a shaped slow link (at 256 KiB/s and 20 ms, about 110 KiB/s).
//
// What it measures is what waits behind the upload's window: keystrokes, and
// heartbeat acks against the worker's watchdog. The watchdog counts from the
// last ack, so acks delayed by D leave one gap of an interval plus D: the
// worker drops once D passes 2 intervals (2 s in e2e, 20 s in production).
//
// It cannot test the gateway's 5 s frame write timeout: on loopback the
// kernel's buffers take the whole 128 KiB window, so a write never blocks.
// Where the buffers are smaller than the window a write waits up to about
// window / rate, so such a path can drop the worker below about 25 KiB/s
// (spec §4.7).
type slowProxy struct {
	URL      string
	accepted atomic.Int64
}

func startSlowProxy(t *testing.T, cp *controlPlane, rate int, latency time.Duration) *slowProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := strings.TrimPrefix(cp.URL, "http://")
	p := &slowProxy{URL: "http://" + ln.Addr().String()}
	var mu sync.Mutex
	var conns []net.Conn
	shape := func(dst, src net.Conn) {
		defer func() { _ = dst.Close(); _ = src.Close() }()
		buf := make([]byte, 4<<10)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				time.Sleep(latency + time.Duration(n)*time.Second/time.Duration(rate))
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", target)
			if err != nil {
				_ = c.Close()
				continue
			}
			p.accepted.Add(1)
			mu.Lock()
			conns = append(conns, c, up)
			mu.Unlock()
			go shape(up, c)
			go shape(c, up)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return p
}

// D-069, task C5: one pass on a shaped slow link (about 110 KiB/s, see
// slowProxy). The upload is stored whole, keystrokes still cross, and the
// worker keeps its one connection: its heartbeat acks, waiting behind the
// window, stay inside its watchdog.
func TestAnUploadOverASlowLinkKeepsTheConnection(t *testing.T) {
	if testing.Short() {
		t.Skip("a slow link takes a while")
	}
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	link := startSlowProxy(t, cp, 256<<10, 20*time.Millisecond)
	w, root := startFilesWorker(t, cp, owner, link.URL)
	app := filepath.Join(root, "app")
	tb := owner.openStream(owner.waitForSession(w.ID).ID, 100, 30)
	tb.ReadSnapshot()
	_, session, before := heartbeatOf(t, owner, w.ID)

	const size = 3 << 20
	done := make(chan struct{})
	var status int
	var f contextFile
	var code string
	var uerr error
	start := time.Now()
	go func() {
		status, f, code, uerr = owner.upload(w.ID, app, "slow.bin", size)
		close(done)
	}()
	stop := make(chan struct{})
	keys := typeWhile(tb, w, 250*time.Millisecond, stop)
	select {
	case <-done:
	case <-time.After(3 * time.Minute):
		t.Fatal("the upload over the slow link did not end in 3 minutes")
	}
	took := time.Since(start)
	close(stop)
	<-keys.done
	n, median, worst, lost := keys.summary()
	t.Logf("3 MiB over the shaped link in %v (%.0f KiB/s); keystrokes %d, median %v, worst %v",
		took.Round(time.Millisecond), float64(size)/1024/took.Seconds(), n, median, worst)
	if uerr != nil || status != http.StatusCreated || f.SHA256 != streamSum(t, size) {
		t.Fatalf("upload = %d %s %v %+v", status, code, uerr, f)
	}
	if got := fileSum(t, filepath.Join(app, ".ro-context", "slow.bin")); got != f.SHA256 {
		t.Fatalf("the file on disk hashes to %s", got)
	}
	if len(lost) > 0 {
		t.Fatalf("keystrokes lost: %v", lost)
	}
	st, again, after := heartbeatOf(t, owner, w.ID)
	if st != "online" || again != session || !after.After(before) || link.accepted.Load() != 1 {
		t.Fatalf("worker = %s, session %s, heartbeat %v (was %v), %d connections; want online on its first connection",
			st, again, after, before, link.accepted.Load())
	}
}
