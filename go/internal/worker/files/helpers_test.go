package files

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// testTree makes a projects root and a workspace outside it, both resolved.
func testTree(t *testing.T) (root, workspace string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, workspace = filepath.Join(base, "root"), filepath.Join(base, "workspace")
	mkdir(t, root)
	mkdir(t, workspace)
	return root, workspace
}

func roots(t *testing.T, root, workspace string) projects.Roots {
	t.Helper()
	r, err := projects.New(root, workspace)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path string, data []byte) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// peer stands in for one connection: it records what the service sends,
// and accept decides whether each send is queued.
type peer struct {
	mu     sync.Mutex
	got    []*workerv1.WorkerMessage
	accept func(*workerv1.WorkerMessage) bool
	sent   chan struct{}
}

func newPeer() *peer { return &peer{sent: make(chan struct{}, 4096)} }

func (p *peer) send(m *workerv1.WorkerMessage) bool {
	p.mu.Lock()
	accept := p.accept
	p.mu.Unlock()
	if accept != nil && !accept(m) {
		return false
	}
	p.mu.Lock()
	p.got = append(p.got, m)
	p.mu.Unlock()
	p.sent <- struct{}{}
	return true
}

func (p *peer) setAccept(f func(*workerv1.WorkerMessage) bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.accept = f
}

// replies returns the replies sent so far for id, in order.
func (p *peer) replies(id string) []*workerv1.FilesReply {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []*workerv1.FilesReply
	for _, m := range p.got {
		if r := m.GetFilesReply(); r.GetRequestId() == id {
			out = append(out, r)
		}
	}
	return out
}

// wait returns id's replies once the last has arrived.
func (p *peer) wait(t *testing.T, id string) []*workerv1.FilesReply {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		if rs := p.replies(id); len(rs) > 0 && rs[len(rs)-1].GetLast() {
			return rs
		}
		select {
		case <-p.sent:
		case <-deadline:
			t.Fatalf("request %s: no final reply; got %v", id, p.replies(id))
		}
	}
}

// newService returns a service following a connection that negotiated
// file_browser, and that connection's peer.
//
// Unless cfg names account files, the service reads ones in which the
// test's primary group is private (D-050), so a group-writable repository
// gets badges whatever the host's accounts are.
func newService(t *testing.T, cfg Config) (*Service, *peer) {
	t.Helper()
	if cfg.PasswdFile == "" && cfg.GroupFile == "" {
		cfg.PasswdFile, cfg.GroupFile = accounts(t, "", "")
	}
	s := New(cfg, quietLog())
	t.Cleanup(func() { _ = s.Close() })
	p := newPeer()
	s.Connected([]string{workerws.FeatureTerminalSessions, workerws.FeatureFileBrowser}, p.send)
	return s, p
}

// accounts writes a passwd and a group file in which the test's user is
// "worker", with its primary group as its own. otherUsers is added to the
// passwd file, and members is the group's member list.
func accounts(t *testing.T, otherUsers, members string) (passwd, group string) {
	t.Helper()
	dir := t.TempDir()
	passwd, group = filepath.Join(dir, "passwd"), filepath.Join(dir, "group")
	uid, gid := os.Getuid(), os.Getgid()
	write(t, passwd, []byte(fmt.Sprintf("root:x:0:0:root:/root:/bin/sh\nworker:x:%d:%d::/home/worker:/bin/sh\n%s", uid, gid, otherUsers)))
	write(t, group, []byte(fmt.Sprintf("root:x:0:\nworker:x:%d:%s\n", gid, members)))
	return passwd, group
}

func listMsg(id, path string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_FilesRequest{FilesRequest: &workerv1.FilesRequest{
		RequestId: id, Kind: &workerv1.FilesRequest_List{List: &workerv1.ListDirectory{Path: path}},
	}}}
}

func readMsg(id, path string, allowSensitive bool) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_FilesRequest{FilesRequest: &workerv1.FilesRequest{
		RequestId: id, Kind: &workerv1.FilesRequest_Read{Read: &workerv1.ReadFile{Path: path, AllowSensitive: allowSensitive}},
	}}}
}

// checkParts checks the reply contract (spec §4.1) on one request's parts
// and returns them joined: last only on the final part, an error alone,
// every part within MaxFilesPartBytes and encodable.
func checkParts(t *testing.T, rs []*workerv1.FilesReply) (listing *workerv1.DirectoryListing, content *workerv1.FileContent, ferr *workerv1.FilesError) {
	t.Helper()
	for i, r := range rs {
		m := &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: r}}
		if n := proto.Size(m); n > workerws.MaxFilesPartBytes {
			t.Fatalf("part %d is %d bytes, over MaxFilesPartBytes", i, n)
		}
		if _, err := proto.Marshal(m); err != nil {
			t.Fatalf("part %d does not encode: %v", i, err)
		}
		if r.GetError() == nil && r.GetPart() != uint32(i) {
			t.Fatalf("part %d has index %d", i, r.GetPart())
		}
		if r.GetLast() != (i == len(rs)-1) {
			t.Fatalf("part %d of %d has last = %v", i, len(rs), r.GetLast())
		}
	}
	if e := rs[0].GetError(); e != nil {
		if len(rs) != 1 {
			t.Fatalf("an error came in %d parts", len(rs))
		}
		return nil, nil, e
	}
	if rs[0].GetListing() != nil {
		listing = proto.Clone(rs[0].GetListing()).(*workerv1.DirectoryListing)
		for i, r := range rs[1:] {
			l := r.GetListing()
			if l == nil {
				t.Fatalf("part %d is not a listing", i+1)
			}
			if l.GetPath() != "" || l.GetRoot() != "" || l.GetParent() != "" || l.GetGit() != nil {
				t.Fatalf("part %d repeats the first part's fields", i+1)
			}
			listing.Entries = append(listing.Entries, l.GetEntries()...)
		}
		for i, r := range rs[:len(rs)-1] {
			if r.GetListing().GetTruncated() {
				t.Fatalf("part %d, not the last, has truncated", i)
			}
		}
		listing.Truncated = rs[len(rs)-1].GetListing().GetTruncated()
		return listing, nil, nil
	}
	first := rs[0].GetContent()
	if first == nil {
		t.Fatalf("first part has no body: %v", rs[0])
	}
	content = &workerv1.FileContent{Path: first.GetPath(), Size: first.GetSize(), Binary: first.GetBinary(), Truncated: first.GetTruncated()}
	var data bytes.Buffer
	for i, r := range rs {
		c := r.GetContent()
		if c == nil {
			t.Fatalf("part %d is not content", i)
		}
		if i > 0 && (c.GetPath() != "" || c.GetSize() != 0 || c.GetBinary() || c.GetTruncated()) {
			t.Fatalf("part %d repeats the first part's fields", i)
		}
		if i < len(rs)-1 && c.GetSha256() != "" {
			t.Fatalf("part %d, not the last, has the hash", i)
		}
		data.Write(c.GetData())
	}
	content.Data, content.Sha256 = data.Bytes(), rs[len(rs)-1].GetContent().GetSha256()
	return nil, content, nil
}

// ask sends one request and returns its joined answer.
func ask(t *testing.T, s *Service, p *peer, msg *workerv1.ControlPlaneMessage) (*workerv1.DirectoryListing, *workerv1.FileContent, *workerv1.FilesError) {
	t.Helper()
	s.Handle(msg)
	return checkParts(t, p.wait(t, msg.GetFilesRequest().GetRequestId()))
}

// gitCmd runs git for a test's setup, with a fixed identity.
func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func entryByName(l *workerv1.DirectoryListing, name string) *workerv1.DirectoryListing_Entry {
	for _, e := range l.GetEntries() {
		if e.GetName() == name {
			return e
		}
	}
	return nil
}

func chmodX(path string) error { return os.Chmod(path, 0o755) }
