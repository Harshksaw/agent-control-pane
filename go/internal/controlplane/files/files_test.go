package files_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const (
	owner    = "acct_owner"
	workerID = "worker_01j00000000000000000000000"
)

// fakeConns stands in for the gateway's registry: one worker, whose sends
// the test reads.
type fakeConns struct {
	mu                   sync.Mutex
	connected, supported bool
	sendErr              error
	sent                 chan *workerv1.FilesRequest
}

func newFakeConns() *fakeConns {
	return &fakeConns{connected: true, supported: true, sent: make(chan *workerv1.FilesRequest, 16)}
}

func (f *fakeConns) Files(id string) (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != workerID {
		return false, false
	}
	return f.connected, f.supported
}

func (f *fakeConns) Send(_ string, msg *workerv1.ControlPlaneMessage) error {
	f.mu.Lock()
	err := f.sendErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	f.sent <- msg.GetFilesRequest()
	return nil
}

func ownedBy(account string) files.OwnerCheck {
	return func(_ context.Context, w, a string) error {
		if w != workerID || a != account {
			return fmt.Errorf("worker %s: %w", w, store.ErrNotFound)
		}
		return nil
	}
}

func newService(t *testing.T, timeout time.Duration) (*files.Service, *fakeConns) {
	t.Helper()
	conns := newFakeConns()
	return files.New(ownedBy(owner), conns, timeout, quiet), conns
}

type listResult struct {
	l   files.Listing
	err error
}

type readResult struct {
	c   files.Content
	err error
}

func startList(svc *files.Service, path string) <-chan listResult {
	out := make(chan listResult, 1)
	go func() {
		l, err := svc.List(context.Background(), owner, workerID, path)
		out <- listResult{l, err}
	}()
	return out
}

func startRead(svc *files.Service, path string, allowSensitive bool) <-chan readResult {
	out := make(chan readResult, 1)
	go func() {
		c, err := svc.Read(context.Background(), owner, workerID, path, allowSensitive)
		out <- readResult{c, err}
	}()
	return out
}

func nextRequest(t *testing.T, conns *fakeConns) *workerv1.FilesRequest {
	t.Helper()
	select {
	case r := <-conns.sent:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no request was sent to the worker")
		return nil
	}
}

func listing(id string, last bool, l *workerv1.DirectoryListing) *workerv1.FilesReply {
	return &workerv1.FilesReply{RequestId: id, Last: last, Body: &workerv1.FilesReply_Listing{Listing: l}}
}

func content(id string, last bool, c *workerv1.FileContent) *workerv1.FilesReply {
	return &workerv1.FilesReply{RequestId: id, Last: last, Body: &workerv1.FilesReply_Content{Content: c}}
}

func refusal(id string, code workerv1.FilesError_Code, detail string) *workerv1.FilesReply {
	return &workerv1.FilesReply{RequestId: id, Last: true, Body: &workerv1.FilesReply_Error{Error: &workerv1.FilesError{Code: code, Detail: detail}}}
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func waitList(t *testing.T, ch <-chan listResult) listResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("List never returned")
		return listResult{}
	}
}

func waitRead(t *testing.T, ch <-chan readResult) readResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("Read never returned")
		return readResult{}
	}
}

func TestListJoinsTheWorkersParts(t *testing.T) {
	svc, conns := newService(t, 0)
	res := startList(svc, "~/projects/website")
	req := nextRequest(t, conns)
	if got := req.GetList().GetPath(); got != "~/projects/website" {
		t.Fatalf("sent path %q", got)
	}
	if !strings.HasPrefix(req.GetRequestId(), "freq_") {
		t.Fatalf("request id %q, want a freq_ id", req.GetRequestId())
	}
	ctx := context.Background()
	svc.FromWorker(ctx, workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{
		Path: "/home/ro-agent/projects/website", Root: "/home/ro-agent", Parent: "/home/ro-agent/projects",
		Git: &workerv1.GitInfo{RepoRoot: "/home/ro-agent/projects/website", Branch: "main", Head: "9bbc7d8", Ahead: 2},
		Entries: []*workerv1.DirectoryListing_Entry{
			{Name: "src", Kind: workerv1.DirectoryListing_KIND_DIRECTORY, Size: 4096, ChangedInside: true},
		},
	}))
	svc.FromWorker(ctx, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{
		Entries: []*workerv1.DirectoryListing_Entry{
			{Name: "README.md", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 12, ModifiedUnixMs: 1761350400000, Git: workerv1.DirectoryListing_GIT_STATE_MODIFIED},
			{Name: "shared", Kind: workerv1.DirectoryListing_KIND_SYMLINK, OutsideRoot: true},
		},
		Truncated: true,
	}))
	r := waitList(t, res)
	if r.err != nil {
		t.Fatal(r.err)
	}
	l := r.l
	if l.Path != "/home/ro-agent/projects/website" || l.Root != "/home/ro-agent" || l.Parent != "/home/ro-agent/projects" {
		t.Fatalf("path, root, parent = %q, %q, %q", l.Path, l.Root, l.Parent)
	}
	if l.Git == nil || l.Git.Branch != "main" || l.Git.Ahead != 2 {
		t.Fatalf("git = %+v", l.Git)
	}
	if !l.Truncated {
		t.Fatal("truncated from the last part was lost")
	}
	var names []string
	for _, e := range l.Entries {
		names = append(names, e.Name+":"+e.Kind+":"+e.Git)
	}
	if got, want := strings.Join(names, ","), "src:directory:,README.md:file:modified,shared:symlink:"; got != want {
		t.Fatalf("entries = %s, want %s", got, want)
	}
	if l.Entries[0].Size != 0 || l.Entries[1].Size != 12 {
		t.Fatalf("sizes = %d, %d; want a folder's size dropped and the file's kept", l.Entries[0].Size, l.Entries[1].Size)
	}
	if !l.Entries[0].ChangedInside || !l.Entries[2].OutsideRoot {
		t.Fatal("changed_inside or outside_root lost")
	}
	if want := time.UnixMilli(1761350400000).UTC(); !l.Entries[1].Modified.Equal(want) {
		t.Fatalf("modified = %v, want %v", l.Entries[1].Modified, want)
	}
}

func TestReadChecksTheContentAgainstItsChecksum(t *testing.T) {
	data := []byte("hello world\n")
	t.Run("good", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startRead(svc, "/home/ro-agent/projects/website/README.md", false)
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), workerID, content(req.GetRequestId(), false, &workerv1.FileContent{
			Path: "/home/ro-agent/projects/website/README.md", Size: 12, Data: data[:5],
		}))
		svc.FromWorker(context.Background(), workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
			Data: data[5:], Sha256: sum(data),
		}))
		r := waitRead(t, res)
		if r.err != nil {
			t.Fatal(r.err)
		}
		if !bytes.Equal(r.c.Data, data) || r.c.Size != 12 || r.c.Path != "/home/ro-agent/projects/website/README.md" {
			t.Fatalf("content = %+v", r.c)
		}
	})
	t.Run("changed on the way", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startRead(svc, "/home/ro-agent/a.txt", false)
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
			Path: "/home/ro-agent/a.txt", Size: 12, Data: data, Sha256: sum([]byte("something else")),
		}))
		if r := waitRead(t, res); !errors.Is(r.err, files.ErrBadReply) {
			t.Fatalf("err = %v, want ErrBadReply", r.err)
		}
	})
	t.Run("binary with data", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startRead(svc, "/home/ro-agent/a.bin", false)
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
			Path: "/home/ro-agent/a.bin", Size: 3, Binary: true, Data: []byte{0, 1, 2},
		}))
		if r := waitRead(t, res); !errors.Is(r.err, files.ErrBadReply) {
			t.Fatalf("err = %v, want ErrBadReply", r.err)
		}
	})
	t.Run("binary without data", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startRead(svc, "/home/ro-agent/a.bin", false)
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
			Path: "/home/ro-agent/a.bin", Size: 3, Binary: true,
		}))
		if r := waitRead(t, res); r.err != nil || !r.c.Binary {
			t.Fatalf("content, err = %+v, %v; want a binary file", r.c, r.err)
		}
	})
}

func TestReadSendsTheSensitiveConfirmation(t *testing.T) {
	svc, conns := newService(t, 0)
	_ = startRead(svc, "/home/ro-agent/projects/website/.env", true)
	if req := nextRequest(t, conns); !req.GetRead().GetAllowSensitive() {
		t.Fatal("allow_sensitive was not sent")
	}
}

func TestWorkerRefusalsBecomeErrors(t *testing.T) {
	for code, want := range map[workerv1.FilesError_Code]error{
		workerv1.FilesError_CODE_NOT_FOUND:         files.ErrPathNotFound,
		workerv1.FilesError_CODE_OUTSIDE_ROOT:      files.ErrOutsideRoot,
		workerv1.FilesError_CODE_NOT_A_DIRECTORY:   files.ErrNotADirectory,
		workerv1.FilesError_CODE_NOT_A_FILE:        files.ErrNotAFile,
		workerv1.FilesError_CODE_PERMISSION_DENIED: files.ErrPermissionDenied,
		workerv1.FilesError_CODE_SENSITIVE:         files.ErrConfirmSensitive,
		workerv1.FilesError_CODE_BUSY:              files.ErrBusy,
		workerv1.FilesError_CODE_INVALID_NAME:      files.ErrInvalidName,
		workerv1.FilesError_CODE_FAILED:            files.ErrWorkerFailed,
		workerv1.FilesError_Code(99):               files.ErrWorkerFailed,
	} {
		t.Run(code.String(), func(t *testing.T) {
			svc, conns := newService(t, 0)
			res := startList(svc, "")
			req := nextRequest(t, conns)
			svc.FromWorker(context.Background(), workerID, refusal(req.GetRequestId(), code, "detail\x1b[31m with a control"))
			r := waitList(t, res)
			if !errors.Is(r.err, want) {
				t.Fatalf("err = %v, want %v", r.err, want)
			}
			if strings.ContainsRune(r.err.Error(), '\x1b') {
				t.Fatalf("the worker's control characters reached the error: %q", r.err)
			}
		})
	}
}

func TestRequestsAreCheckedBeforeAnythingIsSent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		account string
		path    string
		prep    func(*fakeConns)
		want    error
	}{
		{name: "another account", account: "acct_other", path: "", want: store.ErrNotFound},
		{name: "no account", account: "", path: "", want: store.ErrNotFound},
		{name: "relative path", account: owner, path: "projects/website", want: files.ErrInvalidPath},
		{name: "tilde without slash", account: owner, path: "~root", want: files.ErrInvalidPath},
		{name: "control character", account: owner, path: "/home/ro-agent/a\nb", want: files.ErrInvalidPath},
		{name: "too long", account: owner, path: "/" + strings.Repeat("a", 5000), want: files.ErrInvalidPath},
		{name: "offline", account: owner, prep: func(c *fakeConns) { c.connected = false }, want: files.ErrWorkerOffline},
		{name: "not supported", account: owner, prep: func(c *fakeConns) { c.supported = false }, want: files.ErrNotSupported},
		{name: "gone while sending", account: owner, prep: func(c *fakeConns) { c.sendErr = gateway.ErrWorkerOffline }, want: files.ErrWorkerOffline},
		{name: "not negotiated", account: owner, prep: func(c *fakeConns) { c.sendErr = gateway.ErrFeatureNotNegotiated }, want: files.ErrNotSupported},
		{name: "queue full", account: owner, prep: func(c *fakeConns) { c.sendErr = gateway.ErrQueueFull }, want: files.ErrBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, conns := newService(t, 0)
			if tc.prep != nil {
				tc.prep(conns)
			}
			_, err := svc.List(context.Background(), tc.account, workerID, tc.path)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			select {
			case r := <-conns.sent:
				t.Fatalf("sent %v despite the error", r)
			default:
			}
		})
	}
	t.Run("read needs a path", func(t *testing.T) {
		svc, _ := newService(t, 0)
		if _, err := svc.Read(context.Background(), owner, workerID, "", false); !errors.Is(err, files.ErrInvalidPath) {
			t.Fatalf("err = %v, want ErrInvalidPath", err)
		}
	})
}

func TestAWorkerHasAtMostFourCallsInFlight(t *testing.T) {
	svc, conns := newService(t, 0)
	var waiting []<-chan listResult
	var reqs []*workerv1.FilesRequest
	for range files.MaxInFlight {
		waiting = append(waiting, startList(svc, ""))
		reqs = append(reqs, nextRequest(t, conns))
	}
	if _, err := svc.List(context.Background(), owner, workerID, ""); !errors.Is(err, files.ErrBusy) {
		t.Fatalf("fifth call: err = %v, want ErrBusy", err)
	}
	for _, r := range reqs {
		svc.FromWorker(context.Background(), workerID, listing(r.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
	}
	for _, w := range waiting {
		if r := waitList(t, w); r.err != nil {
			t.Fatal(r.err)
		}
	}
	// The finished calls no longer count.
	res := startList(svc, "")
	req := nextRequest(t, conns)
	svc.FromWorker(context.Background(), workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
	if r := waitList(t, res); r.err != nil {
		t.Fatalf("after the first four finished: %v", r.err)
	}
}

func TestACallEndsAtItsDeadline(t *testing.T) {
	svc, conns := newService(t, 50*time.Millisecond)
	res := startList(svc, "")
	req := nextRequest(t, conns)
	r := waitList(t, res)
	if !errors.Is(r.err, files.ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", r.err)
	}
	// A late reply finds nothing waiting, and changes nothing.
	svc.FromWorker(context.Background(), workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
}

func TestACallEndsWithItsContext(t *testing.T) {
	svc, conns := newService(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := svc.List(ctx, owner, workerID, "")
		done <- err
	}()
	nextRequest(t, conns)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("List ignored its context")
	}
}

func TestWorkerGoneFailsItsCalls(t *testing.T) {
	t.Run("before any part", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		nextRequest(t, conns)
		svc.WorkerGone(context.Background(), workerID)
		if r := waitList(t, res); !errors.Is(r.err, files.ErrWorkerOffline) {
			t.Fatalf("err = %v, want ErrWorkerOffline", r.err)
		}
	})
	t.Run("part-way", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
		svc.WorkerGone(context.Background(), workerID)
		if r := waitList(t, res); !errors.Is(r.err, files.ErrTimeout) {
			t.Fatalf("err = %v, want ErrTimeout", r.err)
		}
	})
	t.Run("another worker's calls are left alone", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.WorkerGone(context.Background(), "worker_01j00000000000000000000009")
		svc.FromWorker(context.Background(), workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
		if r := waitList(t, res); r.err != nil {
			t.Fatal(r.err)
		}
	})
}

func TestAReplyFromAnotherWorkerIsDropped(t *testing.T) {
	svc, conns := newService(t, 0)
	res := startList(svc, "")
	req := nextRequest(t, conns)
	svc.FromWorker(context.Background(), "worker_01j00000000000000000000009", listing(req.GetRequestId(), true, &workerv1.DirectoryListing{
		Path: "/home/intruder",
	}))
	svc.FromWorker(context.Background(), workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
	r := waitList(t, res)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.l.Path != "/home/ro-agent" {
		t.Fatalf("path = %q: another worker answered this worker's call", r.l.Path)
	}
}

func TestMalformedRepliesAreRefused(t *testing.T) {
	t.Run("content for a listing", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), workerID, content(req.GetRequestId(), true, &workerv1.FileContent{Path: "/x"}))
		if r := waitList(t, res); !errors.Is(r.err, files.ErrBadReply) {
			t.Fatalf("err = %v, want ErrBadReply", r.err)
		}
	})
	t.Run("a listing without its folder", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{}))
		if r := waitList(t, res); !errors.Is(r.err, files.ErrBadReply) {
			t.Fatalf("err = %v, want ErrBadReply", r.err)
		}
	})
	t.Run("a listing over the cap", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		name := strings.Repeat("n", 200)
		entries := make([]*workerv1.DirectoryListing_Entry, 200)
		for i := range entries {
			entries[i] = &workerv1.DirectoryListing_Entry{Name: name, Kind: workerv1.DirectoryListing_KIND_FILE}
		}
		// 30 parts of about 41 KiB: more than MaxListingBytes in all.
		for i := 0; i < 30; i++ {
			svc.FromWorker(context.Background(), workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{Path: "/home/ro-agent", Entries: entries}))
		}
		if r := waitList(t, res); !errors.Is(r.err, files.ErrBadReply) {
			t.Fatalf("err = %v, want ErrBadReply", r.err)
		}
	})
	t.Run("a file over the cap", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startRead(svc, "/home/ro-agent/big.txt", false)
		req := nextRequest(t, conns)
		chunk := bytes.Repeat([]byte("a"), 48<<10)
		for i := 0; i < 11; i++ {
			svc.FromWorker(context.Background(), workerID, content(req.GetRequestId(), false, &workerv1.FileContent{Path: "/home/ro-agent/big.txt", Data: chunk}))
		}
		if r := waitRead(t, res); !errors.Is(r.err, files.ErrBadReply) {
			t.Fatalf("err = %v, want ErrBadReply", r.err)
		}
	})
}

func TestSupportedIsNilWhileOffline(t *testing.T) {
	svc, conns := newService(t, 0)
	if got := svc.Supported(workerID); got == nil || !*got {
		t.Fatalf("online with the feature: %v, want true", got)
	}
	conns.mu.Lock()
	conns.supported = false
	conns.mu.Unlock()
	if got := svc.Supported(workerID); got == nil || *got {
		t.Fatalf("online without the feature: %v, want false", got)
	}
	if got := svc.Supported("worker_01j00000000000000000000009"); got != nil {
		t.Fatalf("offline: %v, want nil", *got)
	}
}
