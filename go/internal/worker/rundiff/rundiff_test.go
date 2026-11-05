package rundiff_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	executionv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/execution/v1"
	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/rundiff"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// repoWithBranch makes a repository whose branch ro/exec_t adds files,
// each of size bytes of text, against main.
func repoWithBranch(t *testing.T, files, size int) (repo, base string) {
	t.Helper()
	repo = gittest.NewRepo(t)
	base = gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/exec_t")
	line := strings.Repeat("x", 63) + "\n"
	for i := range files {
		body := strings.Repeat(line, size/len(line))
		if err := os.WriteFile(filepath.Join(repo, fmt.Sprintf("f%03d.txt", i)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "work")
	gittest.Run(t, repo, "checkout", "-q", "main")
	return repo, base
}

func target(repo, base string) rundiff.Lookup {
	return func(id string) (rundiff.Target, error) {
		if id != "exec_t" {
			return rundiff.Target{}, rundiff.ErrUnknown
		}
		return rundiff.Target{Repo: repo, Branch: "ro/exec_t", Base: base, Ended: true}, nil
	}
}

// collector is a connection's send that keeps every message.
type collector struct {
	mu      sync.Mutex
	msgs    []*workerv1.WorkerMessage
	last    chan struct{}
	full    bool // refuse everything
	refused int
}

func newCollector() *collector { return &collector{last: make(chan struct{}, 8)} }

func (c *collector) send(m *workerv1.WorkerMessage) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.full {
		c.refused++
		return false
	}
	c.msgs = append(c.msgs, m)
	if m.GetDiffReply().GetLast() {
		c.last <- struct{}{}
	}
	return true
}

func (c *collector) wait(t *testing.T) []*workerv1.DiffReply {
	t.Helper()
	select {
	case <-c.last:
	case <-time.After(30 * time.Second):
		t.Fatal("no last reply")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*workerv1.DiffReply
	for _, m := range c.msgs {
		out = append(out, m.GetDiffReply())
	}
	c.msgs = nil
	return out
}

func request(id, exec string, maxBytes uint64) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_DiffRequest{
		DiffRequest: &workerv1.DiffRequest{RequestId: id, ExecutionId: exec, MaxBytes: maxBytes}}}
}

// joined checks the parts' order and sizes and returns their data.
func joined(t *testing.T, parts []*workerv1.DiffReply) []byte {
	t.Helper()
	var data []byte
	for i, p := range parts {
		if p.GetPart() != uint32(i) || p.GetLast() != (i == len(parts)-1) || p.GetError() != nil {
			t.Fatalf("part %d = index %d last %v error %v", i, p.GetPart(), p.GetLast(), p.GetError())
		}
		if n := proto.Size(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_DiffReply{DiffReply: p}}); n > workerws.MaxFilesPartBytes {
			t.Fatalf("part %d is %d bytes, over %d", i, n, workerws.MaxFilesPartBytes)
		}
		data = append(data, p.GetData()...)
	}
	return data
}

func TestDiffIsSentWholeWithItsSummary(t *testing.T) {
	repo, base := repoWithBranch(t, 3, 100<<10)
	s := rundiff.New(target(repo, base), quiet)
	c := newCollector()
	s.Connected(nil, c.send)
	s.Handle(request("req_1", "exec_t", 0))
	parts := c.wait(t)
	data := joined(t, parts)

	var want bytes.Buffer
	sum, err := git.Diff(context.Background(), repo, base, "refs/heads/ro/exec_t", &want)
	if err != nil {
		t.Fatal(err)
	}
	last := parts[len(parts)-1]
	got := last.GetSummary()
	hash := sha256.Sum256(data)
	if !bytes.Equal(data, want.Bytes()) || last.GetTruncated() || got.GetSha256() != hex.EncodeToString(hash[:]) ||
		got.GetSha256() != sum.SHA256 || got.GetBytes() != uint64(len(data)) || got.GetFilesChanged() != 3 ||
		got.GetBaseCommit() != base || got.GetHeadCommit() != sum.HeadCommit || got.GetBranch() != "ro/exec_t" {
		t.Fatalf("summary %v, %d bytes, truncated %v", got, len(data), last.GetTruncated())
	}
	if len(parts) < 2 {
		t.Fatalf("%d parts for %d bytes", len(parts), len(data))
	}
}

// Over the cap: the parts carry the diff up to its last whole file within
// the cap, marked truncated; the summary is still the whole diff's.
func TestDiffIsTruncatedAtTheCap(t *testing.T) {
	repo, base := repoWithBranch(t, 4, 20<<10)
	full, err := git.Summarize(context.Background(), repo, base, "ro/exec_t")
	if err != nil {
		t.Fatal(err)
	}
	limit := uint64(full.Bytes) * 5 / 8 // two and a half files
	s := rundiff.New(target(repo, base), quiet)
	c := newCollector()
	s.Connected(nil, c.send)
	s.Handle(request("req_1", "exec_t", limit))
	parts := c.wait(t)
	data := joined(t, parts)
	last := parts[len(parts)-1]
	if !last.GetTruncated() || uint64(len(data)) > limit || last.GetSummary().GetSha256() != full.SHA256 ||
		last.GetSummary().GetBytes() != uint64(full.Bytes) {
		t.Fatalf("truncated %v, %d bytes of %d (cap %d), summary %v", last.GetTruncated(), len(data), full.Bytes, limit, last.GetSummary())
	}
	// Two whole files of four, and nothing of the third.
	if n := strings.Count(string(data), "diff --git "); n != 2 || !strings.HasSuffix(string(data), "\n") {
		t.Fatalf("the cut diff holds %d files", n)
	}
}

func TestCut(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		// Two files, the second reached without a hunk: before it.
		{"diff --git a/x b/x\n@@ -1 +1 @@\n+1\ndiff --git a/y b/y\n--- a/y\n", 34},
		// The last file has a whole hunk: before its next hunk.
		{"diff --git a/x b/x\n@@ -1 +1 @@\n+1\ndiff --git a/y b/y\n@@ -1 +1 @@\n+2\n@@ -9 +9 @@\n+3", 68},
		// The first file's first hunk is over the cap: nothing.
		{"diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,90 +1,90 @@\n+1\n+2", 0},
		// A content line that looks like a header is not one.
		{"diff --git a/x b/x\n@@ -1,3 +1,3 @@\n+diff --git a/z b/z\n+@@ -1 +1 @@\n+", 0},
		{"", 0},
	} {
		if got := rundiff.Cut([]byte(tc.in)); got != tc.want {
			t.Errorf("Cut(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestDiffErrors(t *testing.T) {
	repo, base := repoWithBranch(t, 1, 1<<10)
	for _, tc := range []struct {
		name   string
		lookup rundiff.Lookup
		exec   string
		code   workerv1.DiffError_Code
	}{
		{"unknown", target(repo, base), "exec_other", workerv1.DiffError_CODE_UNKNOWN_EXECUTION},
		{"running", func(string) (rundiff.Target, error) {
			return rundiff.Target{Repo: repo, Branch: "ro/exec_t", Base: base}, nil
		}, "exec_t", workerv1.DiffError_CODE_NOT_ENDED},
		{"no workspace", func(string) (rundiff.Target, error) {
			return rundiff.Target{Repo: repo, Ended: true}, nil
		}, "exec_t", workerv1.DiffError_CODE_NO_BRANCH},
		{"branch deleted", func(string) (rundiff.Target, error) {
			return rundiff.Target{Repo: repo, Branch: "ro/exec_gone", Base: base, Ended: true}, nil
		}, "exec_t", workerv1.DiffError_CODE_NO_BRANCH},
		{"lookup failed", func(string) (rundiff.Target, error) {
			return rundiff.Target{}, errors.New("disk on fire")
		}, "exec_t", workerv1.DiffError_CODE_FAILED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := rundiff.New(tc.lookup, quiet)
			c := newCollector()
			s.Connected(nil, c.send)
			s.Handle(request("req_e", tc.exec, 0))
			parts := c.wait(t)
			if len(parts) != 1 || parts[0].GetError().GetCode() != tc.code || !parts[0].GetLast() || parts[0].GetRequestId() != "req_e" {
				t.Fatalf("replies = %v, want one error %v", parts, tc.code)
			}
		})
	}
}

// Git cannot write the diff: the error comes with the summary, which claims no
// bytes and no sha256 but keeps the commits and what the listing found, so the
// reader learns why there is no diff (D-068.4). A missing object is the failure
// here, since the memory limit is the git package's to set.
func TestDiffFailureKeepsItsList(t *testing.T) {
	repo, base := repoWithBranch(t, 1, 1<<10)
	gittest.Run(t, repo, "checkout", "-q", "ro/exec_t")
	if err := os.WriteFile(filepath.Join(repo, "huge.bin"), make([]byte, 65<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "huge")
	gittest.Run(t, repo, "checkout", "-q", "main")
	id := gittest.Run(t, repo, "rev-parse", "ro/exec_t:f000.txt")
	if err := os.Remove(filepath.Join(repo, ".git", "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
	s := rundiff.New(target(repo, base), quiet)
	c := newCollector()
	s.Connected(nil, c.send)
	s.Handle(request("req_f", "exec_t", 0))
	parts := c.wait(t)
	if len(parts) != 1 || !parts[0].GetLast() || parts[0].GetError().GetCode() != workerv1.DiffError_CODE_FAILED {
		t.Fatalf("replies = %v", parts)
	}
	sum := parts[0].GetSummary()
	if sum.GetBaseCommit() != base || sum.GetHeadCommit() == "" || sum.GetSha256() != "" || sum.GetBytes() != 0 || !sum.GetOmittedIncomplete() {
		t.Fatalf("summary = %v", sum)
	}
	if o := sum.GetOmitted(); len(o) != 1 || o[0].GetPath() != "huge.bin" || o[0].GetBytes() != 65<<20 || !o[0].GetAdded() {
		t.Fatalf("omitted = %v", o)
	}
}

// A full queue: the parts wait for room, and the diff ends with its
// connection without sending more.
func TestDiffWaitsForRoomAndEndsWithItsConnection(t *testing.T) {
	repo, base := repoWithBranch(t, 1, 1<<10)
	s := rundiff.New(target(repo, base), quiet)
	c := newCollector()
	c.full = true
	s.Connected(nil, c.send)
	s.Handle(request("req_1", "exec_t", 0))
	time.Sleep(200 * time.Millisecond)
	c.mu.Lock()
	c.full = false
	c.mu.Unlock()
	if parts := c.wait(t); len(joined(t, parts)) == 0 {
		t.Fatal("no diff after the queue had room")
	}

	c.mu.Lock()
	c.full = true
	c.mu.Unlock()
	s.Handle(request("req_2", "exec_t", 0))
	time.Sleep(100 * time.Millisecond)
	s.Disconnected()
	done := make(chan struct{})
	go func() { s.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a diff outlived its connection")
	}
}

// A part waiting for room goes as soon as the connection signals it, not
// at the next recheck.
func TestDiffGoesOnTheRoomSignal(t *testing.T) {
	repo, base := repoWithBranch(t, 1, 1<<10)
	s := rundiff.New(target(repo, base), quiet)
	c := newCollector()
	c.full = true
	room := make(chan struct{}, 1)
	s.BulkRoom(room)
	s.Connected(nil, c.send)
	s.Handle(request("req_1", "exec_t", 0))
	// Wait until it has offered and been refused at least once.
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		refused := c.refused
		c.mu.Unlock()
		if refused > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no part was offered")
		}
		time.Sleep(time.Millisecond)
	}
	c.mu.Lock()
	c.full = false
	c.mu.Unlock()
	at := time.Now()
	room <- struct{}{}
	c.wait(t)
	if took := time.Since(at); took > 50*time.Millisecond {
		t.Fatalf("the part went %v after the signal", took)
	}
}

// A request with cancel set stops the diff with that id: nothing more is
// sent for it.
func TestDiffCancel(t *testing.T) {
	repo, base := repoWithBranch(t, 1, 1<<10)
	s := rundiff.New(target(repo, base), quiet)
	c := newCollector()
	c.full = true
	s.Connected(nil, c.send)
	s.Handle(request("req_1", "exec_t", 0))
	time.Sleep(50 * time.Millisecond)
	s.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_DiffRequest{
		DiffRequest: &workerv1.DiffRequest{RequestId: "req_1", Cancel: true}}})
	done := make(chan struct{})
	go func() { s.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled diff went on")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.msgs) != 0 {
		t.Fatalf("a cancelled diff sent %d parts", len(c.msgs))
	}
}

// At most MaxInFlight diffs at once: the next is answered busy.
func TestDiffBusy(t *testing.T) {
	repo, base := repoWithBranch(t, 1, 1<<10)
	block := make(chan struct{})
	lookup := func(id string) (rundiff.Target, error) {
		if id == "exec_slow" {
			<-block
		}
		return target(repo, base)(id)
	}
	s := rundiff.New(lookup, quiet)
	c := newCollector()
	s.Connected(nil, c.send)
	for i := range rundiff.MaxInFlight {
		s.Handle(request(fmt.Sprint("req_slow", i), "exec_slow", 0))
	}
	s.Handle(request("req_busy", "exec_t", 0))
	parts := c.wait(t)
	if len(parts) != 1 || parts[0].GetError().GetCode() != workerv1.DiffError_CODE_BUSY || parts[0].GetRequestId() != "req_busy" {
		t.Fatalf("replies = %v, want busy", parts)
	}
	close(block)
	s.Wait()
}

// However long the omitted list's paths, every part fits, the last still
// carries the summary, and the data comes back whole.
func TestPartsFitWithAFullOmittedList(t *testing.T) {
	summary := &executionv1.DiffSummary{BaseCommit: strings.Repeat("a", 64), HeadCommit: strings.Repeat("b", 64),
		Branch: strings.Repeat("c", 128), Sha256: strings.Repeat("d", 64), Bytes: 1 << 40}
	for range git.OmittedFiles {
		summary.Omitted = append(summary.Omitted, &executionv1.OmittedFile{Path: strings.Repeat("p", 768), Bytes: 1 << 40, Added: true})
	}
	for _, size := range []int{0, 1, rundiff.PartData - 1, rundiff.PartData, rundiff.PartData + 1, 2 * rundiff.PartData} {
		data := bytes.Repeat([]byte("x"), size)
		parts := rundiff.Parts(strings.Repeat("r", 128), data, summary, false)
		var got []byte
		for i, m := range parts {
			if n := proto.Size(m); n > workerws.MaxFilesPartBytes {
				t.Fatalf("%d bytes of data: part %d is %d bytes", size, i, n)
			}
			r := m.GetDiffReply()
			if r.GetPart() != uint32(i) || r.GetLast() != (i == len(parts)-1) {
				t.Fatalf("%d bytes of data: part %d of %d: %d, last %v", size, i, len(parts), r.GetPart(), r.GetLast())
			}
			got = append(got, r.GetData()...)
		}
		if !bytes.Equal(got, data) || len(parts[len(parts)-1].GetDiffReply().GetSummary().GetOmitted()) != git.OmittedFiles {
			t.Fatalf("%d bytes of data: came back %d, or the summary was lost", size, len(got))
		}
	}
}

// Once cancelled, nothing more is queued, even with room in the queue (the
// challenge of #161).
func TestOfferSendsNothingOnceCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sent := 0
	if rundiff.Offer(ctx, func(*workerv1.WorkerMessage) bool { sent++; return true }, nil, &workerv1.WorkerMessage{}) {
		t.Error("offer reported a cancelled diff's part as sent")
	}
	if sent != 0 {
		t.Errorf("offer queued %d parts of a cancelled diff", sent)
	}
}
