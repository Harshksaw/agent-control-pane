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

	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

const (
	owner    = "acct_owner"
	workerID = "worker_01j00000000000000000000000"
	// testConn is the connection fakeConns sends on.
	testConn gateway.ConnID = 7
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

func (f *fakeConns) SendConn(_ string, msg *workerv1.ControlPlaneMessage) (gateway.ConnID, error) {
	f.mu.Lock()
	err := f.sendErr
	f.mu.Unlock()
	if err != nil {
		return 0, err
	}
	f.sent <- msg.GetFilesRequest()
	return testConn, nil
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

// part sets a reply's index.
func part(r *workerv1.FilesReply, n uint32) *workerv1.FilesReply {
	r.Part = n
	return r
}

// listingOfSize returns a one-entry listing whose proto.Size is exactly n.
func listingOfSize(t *testing.T, n int) *workerv1.DirectoryListing {
	t.Helper()
	of := func(l int) *workerv1.DirectoryListing {
		return &workerv1.DirectoryListing{Path: "/home/ro-agent", Entries: []*workerv1.DirectoryListing_Entry{{Name: strings.Repeat("n", l)}}}
	}
	base := proto.Size(of(n/2)) - n/2
	for l := n - base - 4; l <= n-base+4; l++ {
		if l >= 0 && proto.Size(of(l)) == n {
			return of(l)
		}
	}
	t.Fatalf("no listing of exactly %d bytes", n)
	return nil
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
	svc.FromWorker(ctx, testConn, workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{
		Path: "/home/ro-agent/projects/website", Root: "/home/ro-agent", Parent: "/home/ro-agent/projects",
		Git: &workerv1.GitInfo{RepoRoot: "/home/ro-agent/projects/website", Branch: "main", Head: "9bbc7d8", Ahead: 2, HasUpstream: true},
		Entries: []*workerv1.DirectoryListing_Entry{
			{Name: "src", Kind: workerv1.DirectoryListing_KIND_DIRECTORY, Size: 4096, ChangedInside: true},
		},
	}))
	svc.FromWorker(ctx, testConn, workerID, part(listing(req.GetRequestId(), true, &workerv1.DirectoryListing{
		Entries: []*workerv1.DirectoryListing_Entry{
			{Name: "README.md", Kind: workerv1.DirectoryListing_KIND_FILE, Size: 12, ModifiedUnixMs: 1761350400000, Git: workerv1.DirectoryListing_GIT_STATE_MODIFIED},
			{Name: "shared", Kind: workerv1.DirectoryListing_KIND_SYMLINK, OutsideRoot: true},
		},
		Truncated: true,
	}), 1))
	r := waitList(t, res)
	if r.err != nil {
		t.Fatal(r.err)
	}
	l := r.l
	if l.Path != "/home/ro-agent/projects/website" || l.Root != "/home/ro-agent" || l.Parent != "/home/ro-agent/projects" {
		t.Fatalf("path, root, parent = %q, %q, %q", l.Path, l.Root, l.Parent)
	}
	if l.Git == nil || l.Git.Branch != "main" || l.Git.Ahead != 2 || !l.Git.HasUpstream {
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
		svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), false, &workerv1.FileContent{
			Path: "/home/ro-agent/projects/website/README.md", Size: 12, Data: data[:5],
		}))
		svc.FromWorker(context.Background(), testConn, workerID, part(content(req.GetRequestId(), true, &workerv1.FileContent{
			Data: data[5:], Sha256: sum(data),
		}), 1))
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
		svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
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
		svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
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
		svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), true, &workerv1.FileContent{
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
		workerv1.FilesError_CODE_STUCK:             files.ErrStuck,
		workerv1.FilesError_CODE_FAILED:            files.ErrWorkerFailed,
		workerv1.FilesError_Code(99):               files.ErrWorkerFailed,
	} {
		t.Run(code.String(), func(t *testing.T) {
			svc, conns := newService(t, 0)
			res := startList(svc, "")
			req := nextRequest(t, conns)
			svc.FromWorker(context.Background(), testConn, workerID, refusal(req.GetRequestId(), code, "detail\x1b[31m with a control"))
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
		{name: "DEL", account: owner, path: "/home/ro-agent/a\x7fb", want: files.ErrInvalidPath},
		{name: "C1 control character", account: owner, path: "/home/ro-agent/a\u0085b", want: files.ErrInvalidPath},
		{name: "not UTF-8", account: owner, path: "/home/ro-agent/caf\xe9", want: files.ErrInvalidPath},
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
	t.Run("read refuses a path that is not UTF-8", func(t *testing.T) {
		svc, conns := newService(t, 0)
		if _, err := svc.Read(context.Background(), owner, workerID, "/home/ro-agent/caf\xe9", false); !errors.Is(err, files.ErrInvalidPath) {
			t.Fatalf("err = %v, want ErrInvalidPath", err)
		}
		select {
		case r := <-conns.sent:
			t.Fatalf("sent %v despite the error", r)
		default:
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
		svc.FromWorker(context.Background(), testConn, workerID, listing(r.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
	}
	for _, w := range waiting {
		if r := waitList(t, w); r.err != nil {
			t.Fatal(r.err)
		}
	}
	// The finished calls no longer count.
	res := startList(svc, "")
	req := nextRequest(t, conns)
	svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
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
	svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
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

func TestConnGoneFailsItsCalls(t *testing.T) {
	t.Run("before any part", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		nextRequest(t, conns)
		svc.ConnGone(context.Background(), testConn)
		if r := waitList(t, res); !errors.Is(r.err, files.ErrWorkerOffline) {
			t.Fatalf("err = %v, want ErrWorkerOffline", r.err)
		}
	})
	t.Run("part-way", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
		svc.ConnGone(context.Background(), testConn)
		if r := waitList(t, res); !errors.Is(r.err, files.ErrTimeout) {
			t.Fatalf("err = %v, want ErrTimeout", r.err)
		}
	})
	t.Run("another connection's calls are left alone", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.ConnGone(context.Background(), testConn+1)
		svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
		if r := waitList(t, res); r.err != nil {
			t.Fatal(r.err)
		}
	})
}

func TestAReplyFromAnotherWorkerIsDropped(t *testing.T) {
	svc, conns := newService(t, 0)
	res := startList(svc, "")
	req := nextRequest(t, conns)
	svc.FromWorker(context.Background(), testConn, "worker_01j00000000000000000000009", listing(req.GetRequestId(), true, &workerv1.DirectoryListing{
		Path: "/home/intruder",
	}))
	svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
	r := waitList(t, res)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.l.Path != "/home/ro-agent" {
		t.Fatalf("path = %q: another worker answered this worker's call", r.l.Path)
	}
}

// Replies are matched by connection and request id: a reply on another
// connection than the request's, such as the worker's newer one, is dropped
// and leaves the call waiting for its own.
func TestAReplyOnAnotherConnectionIsDropped(t *testing.T) {
	svc, conns := newService(t, 0)
	res := startList(svc, "")
	req := nextRequest(t, conns)
	svc.FromWorker(context.Background(), testConn+1, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/elsewhere"}))
	svc.FromWorker(context.Background(), testConn+1, workerID, refusal(req.GetRequestId(), workerv1.FilesError_CODE_FAILED, ""))
	select {
	case r := <-res:
		t.Fatalf("a reply on another connection ended the call: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
	if r := waitList(t, res); r.err != nil || r.l.Path != "/home/ro-agent" {
		t.Fatalf("listing = %+v, %v; want the reply on the request's connection", r.l, r.err)
	}
}

// Parts count from 0 with no gap and no repeat, so a part lost on the way
// fails the call instead of shortening the answer. An error is accepted at
// any index.
func TestPartsMustArriveInOrder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		parts []uint32
	}{
		{"a gap", []uint32{0, 2}},
		{"a repeat", []uint32{0, 0}},
		{"not starting at 0", []uint32{1}},
	} {
		t.Run("listing with "+tc.name, func(t *testing.T) {
			svc, conns := newService(t, 0)
			res := startList(svc, "")
			req := nextRequest(t, conns)
			for i, n := range tc.parts {
				svc.FromWorker(context.Background(), testConn, workerID, part(listing(req.GetRequestId(), i == len(tc.parts)-1,
					&workerv1.DirectoryListing{Path: "/home/ro-agent", Entries: []*workerv1.DirectoryListing_Entry{{Name: fmt.Sprint(i)}}}), n))
			}
			if r := waitList(t, res); !errors.Is(r.err, files.ErrBadReply) {
				t.Fatalf("err = %v, want ErrBadReply", r.err)
			}
		})
		t.Run("content with "+tc.name, func(t *testing.T) {
			svc, conns := newService(t, 0)
			res := startRead(svc, "/home/ro-agent/a.txt", false)
			req := nextRequest(t, conns)
			for i, n := range tc.parts {
				svc.FromWorker(context.Background(), testConn, workerID, part(content(req.GetRequestId(), i == len(tc.parts)-1,
					&workerv1.FileContent{Path: "/home/ro-agent/a.txt", Data: []byte("x"), Sha256: sum([]byte("xx"))}), n))
			}
			if r := waitRead(t, res); !errors.Is(r.err, files.ErrBadReply) {
				t.Fatalf("err = %v, want ErrBadReply", r.err)
			}
		})
	}
	t.Run("in order", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		for n := range uint32(3) {
			svc.FromWorker(context.Background(), testConn, workerID, part(listing(req.GetRequestId(), n == 2,
				&workerv1.DirectoryListing{Path: "/home/ro-agent", Entries: []*workerv1.DirectoryListing_Entry{{Name: fmt.Sprint(n)}}}), n))
		}
		if r := waitList(t, res); r.err != nil || len(r.l.Entries) != 3 {
			t.Fatalf("listing = %+v, %v; want three entries", r.l, r.err)
		}
	})
	t.Run("an error at any index", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
		svc.FromWorker(context.Background(), testConn, workerID, part(refusal(req.GetRequestId(), workerv1.FilesError_CODE_PERMISSION_DENIED, ""), 9))
		if r := waitList(t, res); !errors.Is(r.err, files.ErrPermissionDenied) {
			t.Fatalf("err = %v, want ErrPermissionDenied, whatever the error's part", r.err)
		}
	})
}

func TestMalformedRepliesAreRefused(t *testing.T) {
	t.Run("content for a listing", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), true, &workerv1.FileContent{Path: "/x"}))
		if r := waitList(t, res); !errors.Is(r.err, files.ErrBadReply) {
			t.Fatalf("err = %v, want ErrBadReply", r.err)
		}
	})
	t.Run("a listing without its folder", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), true, &workerv1.DirectoryListing{}))
		if r := waitList(t, res); !errors.Is(r.err, files.ErrBadReply) {
			t.Fatalf("err = %v, want ErrBadReply", r.err)
		}
	})
	t.Run("a listing over the cap", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		// 4 MiB in 32 KiB parts, then one more small part.
		chunk := listingOfSize(t, 32<<10)
		n := uint32((4 << 20) / (32 << 10)) // the spec's 4 MiB
		for i := range n {
			svc.FromWorker(context.Background(), testConn, workerID, part(listing(req.GetRequestId(), false, chunk), i))
		}
		svc.FromWorker(context.Background(), testConn, workerID, part(listing(req.GetRequestId(), true, &workerv1.DirectoryListing{Path: "/home/ro-agent"}), n))
		if r := waitList(t, res); !errors.Is(r.err, files.ErrBadReply) || !strings.Contains(r.err.Error(), "larger than") {
			t.Fatalf("err = %v, want ErrBadReply for the size", r.err)
		}
	})
	t.Run("a listing at the cap", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		// Exactly 4 MiB of DirectoryListing, however large the replies
		// around them are.
		chunk := listingOfSize(t, 32<<10)
		n := uint32((4 << 20) / (32 << 10)) // the spec's 4 MiB
		for i := range n {
			svc.FromWorker(context.Background(), testConn, workerID, part(listing(req.GetRequestId(), i == n-1, chunk), i))
		}
		if r := waitList(t, res); r.err != nil || len(r.l.Entries) != int(n) {
			t.Fatalf("listing of %d entries, %v; want %d entries", len(r.l.Entries), r.err, n)
		}
	})
	t.Run("a file over the cap", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startRead(svc, "/home/ro-agent/big.txt", false)
		req := nextRequest(t, conns)
		chunk := bytes.Repeat([]byte("a"), 48<<10)
		for i := range uint32(11) {
			svc.FromWorker(context.Background(), testConn, workerID, part(content(req.GetRequestId(), false, &workerv1.FileContent{Path: "/home/ro-agent/big.txt", Data: chunk}), i))
		}
		if r := waitRead(t, res); !errors.Is(r.err, files.ErrBadReply) || !strings.Contains(r.err.Error(), "bytes of file") {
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

// The settled contract: a file's path, size, binary and truncated come from
// the first part, and its sha256 from the last; a listing's path, root,
// parent and git come from the first part, and truncated from the last.
func TestPartsFollowTheSettledContract(t *testing.T) {
	t.Run("content", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startRead(svc, "/home/ro-agent/a.txt", false)
		req := nextRequest(t, conns)
		first, last := []byte("hello "), []byte("world\n")
		svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), false, &workerv1.FileContent{
			Path: "/home/ro-agent/a.txt", Size: 700 << 10, Truncated: true, Data: first, Sha256: "not the final sum",
		}))
		svc.FromWorker(context.Background(), testConn, workerID, part(content(req.GetRequestId(), true, &workerv1.FileContent{
			Path: "/elsewhere", Size: 1, Binary: false, Data: last, Sha256: sum(append(append([]byte{}, first...), last...)),
		}), 1))
		r := waitRead(t, res)
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.c.Path != "/home/ro-agent/a.txt" || r.c.Size != 700<<10 || !r.c.Truncated || string(r.c.Data) != "hello world\n" {
			t.Fatalf("content = %+v; want path, size and truncated from the first part", r.c)
		}
	})
	t.Run("listing", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{
			Path: "/home/ro-agent", Root: "/home/ro-agent", Truncated: true,
			Git: &workerv1.GitInfo{RepoRoot: "/home/ro-agent", Branch: "main"},
		}))
		svc.FromWorker(context.Background(), testConn, workerID, part(listing(req.GetRequestId(), true, &workerv1.DirectoryListing{
			Path: "/elsewhere", Root: "/elsewhere", Git: &workerv1.GitInfo{Branch: "other"},
		}), 1))
		r := waitList(t, res)
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.l.Path != "/home/ro-agent" || r.l.Root != "/home/ro-agent" || r.l.Git.Branch != "main" || r.l.Truncated {
			t.Fatalf("listing = %+v; want path, root and git from the first part, truncated from the last", r.l)
		}
	})
}

func TestAnErrorAfterPartsEndsTheCall(t *testing.T) {
	t.Run("listing", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startList(svc, "")
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), testConn, workerID, listing(req.GetRequestId(), false, &workerv1.DirectoryListing{Path: "/home/ro-agent"}))
		svc.FromWorker(context.Background(), testConn, workerID, refusal(req.GetRequestId(), workerv1.FilesError_CODE_PERMISSION_DENIED, ""))
		if r := waitList(t, res); !errors.Is(r.err, files.ErrPermissionDenied) {
			t.Fatalf("err = %v, want ErrPermissionDenied", r.err)
		}
	})
	t.Run("content", func(t *testing.T) {
		svc, conns := newService(t, 0)
		res := startRead(svc, "/home/ro-agent/a.txt", false)
		req := nextRequest(t, conns)
		svc.FromWorker(context.Background(), testConn, workerID, content(req.GetRequestId(), false, &workerv1.FileContent{Path: "/home/ro-agent/a.txt", Data: []byte("part")}))
		svc.FromWorker(context.Background(), testConn, workerID, refusal(req.GetRequestId(), workerv1.FilesError_CODE_FAILED, ""))
		if r := waitRead(t, res); !errors.Is(r.err, files.ErrWorkerFailed) {
			t.Fatalf("err = %v, want ErrWorkerFailed", r.err)
		}
	})
}

// The contract sets last on an error, but an error without it still ends the
// call: the worker has given up, and waiting for the deadline would only hide
// its answer behind worker_timeout.
func TestAnErrorWithoutLastStillEndsTheCall(t *testing.T) {
	svc, conns := newService(t, 0)
	res := startList(svc, "")
	req := nextRequest(t, conns)
	reply := refusal(req.GetRequestId(), workerv1.FilesError_CODE_NOT_FOUND, "")
	reply.Last = false
	svc.FromWorker(context.Background(), testConn, workerID, reply)
	if r := waitList(t, res); !errors.Is(r.err, files.ErrPathNotFound) {
		t.Fatalf("err = %v, want ErrPathNotFound", r.err)
	}
}

// A worker's detail may name files: the owner gets it in the API's answer,
// and the logs never do.
func TestDetailsReachTheOwnerButNeverTheLogs(t *testing.T) {
	var logs bytes.Buffer
	debug := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	conns := newFakeConns()
	svc := files.New(ownedBy(owner), conns, 0, debug)
	res := startList(svc, "")
	req := nextRequest(t, conns)
	const secret = "/home/ro-agent/acme-merger-plans"
	svc.FromWorker(context.Background(), testConn, workerID, refusal(req.GetRequestId(), workerv1.FilesError_CODE_PERMISSION_DENIED, "cannot read "+secret))
	r := waitList(t, res)
	if !errors.Is(r.err, files.ErrPermissionDenied) || !strings.Contains(r.err.Error(), secret) {
		t.Fatalf("err = %v; want the worker's detail for the owner", r.err)
	}
	// A late reply for a finished call is logged too, by request id only.
	svc.FromWorker(context.Background(), testConn, workerID, refusal(req.GetRequestId(), workerv1.FilesError_CODE_FAILED, "late "+secret))
	if strings.Contains(logs.String(), "acme-merger-plans") {
		t.Fatalf("a file name reached the logs:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), req.GetRequestId()) {
		t.Fatalf("the logs do not name the request:\n%s", logs.String())
	}
}
