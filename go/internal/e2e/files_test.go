package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// fileListing, fileEntry and fileContent are DirectoryListing, its entries
// and FileContent as the API sends them (spec §4.5).
type fileListing struct {
	Path   string  `json:"path"`
	Root   string  `json:"root"`
	Parent *string `json:"parent"`
	Git    *struct {
		RepoRoot    string `json:"repo_root"`
		Branch      string `json:"branch"`
		Head        string `json:"head"`
		HasUpstream bool   `json:"has_upstream"`
		Unavailable bool   `json:"unavailable"`
	} `json:"git"`
	Entries   []fileEntry `json:"entries"`
	Truncated bool        `json:"truncated"`
}

type fileEntry struct {
	Name          string     `json:"name"`
	Path          *string    `json:"path"`
	Kind          string     `json:"kind"`
	Size          *uint64    `json:"size"`
	ModifiedAt    *time.Time `json:"modified_at"`
	Git           *string    `json:"git"`
	Ignored       bool       `json:"ignored"`
	Sensitive     bool       `json:"sensitive"`
	ChangedInside bool       `json:"changed_inside"`
}

type fileContent struct {
	Path      string  `json:"path"`
	Size      uint64  `json:"size"`
	Binary    bool    `json:"binary"`
	Truncated bool    `json:"truncated"`
	SHA256    string  `json:"sha256"`
	Text      *string `json:"text"`
}

const readme = "# app\n\nChanged since the commit.\n"

// bigFile is the content of notes/big.txt: text larger than the preview
// cap, so a preview is the first MaxPreviewBytes of it, in many parts.
var bigFile = func() []byte {
	var b bytes.Buffer
	for i := 0; b.Len() < files.MaxPreviewBytes+100<<10; i++ {
		fmt.Fprintf(&b, "%07d the quick brown fox jumps over the lazy dog\n", i)
	}
	return b.Bytes()
}()

// fileTree makes a projects root for the file browser:
//
//	app/              a git repository on main, the worker's workspace
//	  .gitignore      ignores build/
//	  README.md       committed, then changed: modified
//	  main.go         committed, clean
//	  new.txt         untracked
//	  staged.txt      added
//	  build/out.bin   ignored
//	  src/lib.go      committed, then changed: src holds a change
//	notes/            outside any repository
//	  .env            a sensitive name
//	  big.txt         bigFile
//	  todo.md
//
// No one but the worker's user can write any of it, so the worker runs git
// there whatever the host's groups are (D-050).
func fileTree(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(root, "app")
	put := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", app, "-c", "user.name=e2e", "-c", "user.email=e2e@example.com",
			"-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	put(filepath.Join(app, ".gitignore"), "build/\n")
	put(filepath.Join(app, "README.md"), "# app\n")
	put(filepath.Join(app, "main.go"), "package main\n")
	put(filepath.Join(app, "src", "lib.go"), "package src\n")
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-q", "-m", "first")
	put(filepath.Join(app, "README.md"), readme)
	put(filepath.Join(app, "src", "lib.go"), "package src\n\nfunc Changed() {}\n")
	put(filepath.Join(app, "new.txt"), "new\n")
	put(filepath.Join(app, "staged.txt"), "staged\n")
	git("add", "staged.txt")
	put(filepath.Join(app, "build", "out.bin"), "\x00\x01")
	put(filepath.Join(root, "notes", ".env"), "TOKEN=not-a-real-secret\n")
	put(filepath.Join(root, "notes", "big.txt"), string(bigFile))
	put(filepath.Join(root, "notes", "todo.md"), "- browse files\n")

	// git and a umask of 002 leave folders and files group-writable.
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.Chmod(path, info.Mode().Perm()&^0o022)
	})
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// startFilesWorker joins and runs a worker whose projects root is a
// fileTree and whose workspace is its app/, through the proxy at via if
// given. It returns once the worker's session runs.
func startFilesWorker(t *testing.T, cp *controlPlane, owner *user, via string) (w *workerProc, root string) {
	t.Helper()
	cfg := joinWorker(t, cp, owner.joinCode())
	root = fileTree(t)
	cfg.ProjectsDir = root
	cfg.Session.WorkspaceDir = filepath.Join(root, "app")
	if via != "" {
		cfg.ControlPlaneURL = via
	}
	w = startWorker(t, cfg)
	owner.waitForSession(w.ID)
	return w, root
}

// get makes a GET and decodes a 200's JSON answer into into; for an error
// it returns the problem's code. Unlike call it never touches t, so a
// goroutine can use it.
func (u *user) get(path string, into any) (status int, code string, err error) {
	req, err := http.NewRequest(http.MethodGet, u.cp.URL+path, nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Origin", u.cp.URL)
	req.AddCookie(&http.Cookie{Name: "ro_session", Value: u.token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var p problemBody
		_ = json.NewDecoder(resp.Body).Decode(&p)
		return resp.StatusCode, p.Code, nil
	}
	return resp.StatusCode, "", json.NewDecoder(resp.Body).Decode(into)
}

func filesPath(workerID, path string) string {
	return "/api/v1/workers/" + workerID + "/files?path=" + url.QueryEscape(path)
}

func contentPath(workerID, path string, allowSensitive bool) string {
	p := "/api/v1/workers/" + workerID + "/files/content?path=" + url.QueryEscape(path)
	if allowSensitive {
		p += "&allow_sensitive=1"
	}
	return p
}

// listFiles is the Explorer opening a folder; "" is the projects root.
func (u *user) listFiles(workerID, path string) fileListing {
	u.t.Helper()
	var l fileListing
	if status, code, err := u.get(filesPath(workerID, path), &l); err != nil || status != http.StatusOK {
		u.t.Fatalf("list %q = %d %s %v, want 200", path, status, code, err)
	}
	return l
}

// readFile is the Explorer opening a file's preview.
func (u *user) readFile(workerID, path string) fileContent {
	u.t.Helper()
	var c fileContent
	if status, code, err := u.get(contentPath(workerID, path, false), &c); err != nil || status != http.StatusOK {
		u.t.Fatalf("read %q = %d %s %v, want 200", path, status, code, err)
	}
	return c
}

func names(l fileListing) string {
	var n []string
	for _, e := range l.Entries {
		n = append(n, e.Name)
	}
	return strings.Join(n, " ")
}

func entryNamed(t *testing.T, l fileListing, name string) fileEntry {
	t.Helper()
	for _, e := range l.Entries {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("no %q in %s: %s", name, l.Path, names(l))
	return fileEntry{}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// previewProblem says what is wrong with c as bigFile's preview at path:
// exactly its first MaxPreviewBytes, marked truncated, with their checksum.
// "" means nothing.
func previewProblem(c fileContent, path string) string {
	want := bigFile[:files.MaxPreviewBytes]
	switch {
	case c.Path != path || c.Size != uint64(len(bigFile)) || c.Binary || !c.Truncated:
		return fmt.Sprintf("preview = path %q, size %d, binary %v, truncated %v; want %q, %d, false, true",
			c.Path, c.Size, c.Binary, c.Truncated, path, len(bigFile))
	case c.Text == nil || len(*c.Text) != len(want):
		return fmt.Sprintf("preview text is %d bytes, want exactly %d", len(deref(c.Text)), len(want))
	case *c.Text != string(want):
		return "preview text is not the file's first bytes"
	case c.SHA256 != sha256Hex(want):
		return fmt.Sprintf("preview sha256 = %s, want the sum of the bytes sent", c.SHA256)
	}
	return ""
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// D-047 F4: the owner browses a real worker's files through the public API,
// as the Explorer does: the projects root, a repository with its git badges,
// a folder below, a file's text, and a sensitive name that needs a
// confirmation. Another account reaches none of it.
func TestTheOwnerBrowsesAWorkersFiles(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	w, root := startFilesWorker(t, cp, owner, "")
	app := filepath.Join(root, "app")

	var wk struct {
		FileBrowser *bool `json:"file_browser"`
	}
	if got := owner.call(http.MethodGet, "/api/v1/workers/"+w.ID, nil, &wk); got != http.StatusOK || wk.FileBrowser == nil || !*wk.FileBrowser {
		t.Fatalf("worker = %d, file_browser %v; want true", got, wk.FileBrowser)
	}

	// The projects root, asked for with an empty path.
	top := owner.listFiles(w.ID, "")
	if top.Path != root || top.Root != root || top.Parent != nil || top.Git != nil || top.Truncated {
		t.Fatalf("root listing = path %q root %q parent %v git %v truncated %v; want %q at the top, outside git",
			top.Path, top.Root, top.Parent, top.Git, top.Truncated, root)
	}
	if got := names(top); got != "app notes" {
		t.Fatalf("root entries = %s, want app notes", got)
	}
	appEntry := entryNamed(t, top, "app")
	if appEntry.Kind != "directory" || deref(appEntry.Path) != app || appEntry.Size != nil {
		t.Fatalf("app entry = %+v", appEntry)
	}

	// Into the repository: folders first, then the rest, case ignored; .git
	// never shown.
	l := owner.listFiles(w.ID, *appEntry.Path)
	if l.Path != app || l.Root != root || deref(l.Parent) != root {
		t.Fatalf("app listing = path %q root %q parent %v", l.Path, l.Root, l.Parent)
	}
	if l.Git == nil || l.Git.Unavailable || l.Git.RepoRoot != app || l.Git.Branch != "main" || len(l.Git.Head) < 7 || l.Git.HasUpstream {
		t.Fatalf("app git = %+v, want main in %s, no upstream", l.Git, app)
	}
	if got, want := names(l), "build src .gitignore main.go new.txt README.md staged.txt"; got != want {
		t.Fatalf("app entries = %s, want %s", got, want)
	}
	for _, c := range []struct {
		name, kind, git        string
		ignored, changedInside bool
	}{
		{"build", "directory", "", true, false},
		{"src", "directory", "", false, true},
		{".gitignore", "file", "", false, false},
		{"main.go", "file", "", false, false},
		{"new.txt", "file", "untracked", false, false},
		{"README.md", "file", "modified", false, false},
		{"staged.txt", "file", "added", false, false},
	} {
		e := entryNamed(t, l, c.name)
		if e.Kind != c.kind || deref(e.Git) != c.git || e.Ignored != c.ignored || e.ChangedInside != c.changedInside ||
			deref(e.Path) != filepath.Join(app, c.name) || e.ModifiedAt == nil || e.Sensitive {
			t.Errorf("%s = kind %s git %q ignored %v changed_inside %v path %q modified %v; want %s %q %v %v",
				c.name, e.Kind, deref(e.Git), e.Ignored, e.ChangedInside, deref(e.Path), e.ModifiedAt, c.kind, c.git, c.ignored, c.changedInside)
		}
		if (e.Size != nil) != (c.kind == "file") {
			t.Errorf("%s size = %v, want one for files only", c.name, e.Size)
		}
	}
	if s := entryNamed(t, l, "README.md").Size; s == nil || *s != uint64(len(readme)) {
		t.Errorf("README.md size = %v, want %d", s, len(readme))
	}

	// A folder below, still in the repository.
	src := owner.listFiles(w.ID, filepath.Join(app, "src"))
	if deref(src.Parent) != app || src.Git == nil || src.Git.RepoRoot != app || names(src) != "lib.go" {
		t.Fatalf("src listing = parent %v git %+v entries %s", src.Parent, src.Git, names(src))
	}
	if e := entryNamed(t, src, "lib.go"); deref(e.Git) != "modified" {
		t.Errorf("lib.go git = %q, want modified", deref(e.Git))
	}

	// A file's text, with the checksum of the bytes sent.
	c := owner.readFile(w.ID, filepath.Join(app, "README.md"))
	if c.Path != filepath.Join(app, "README.md") || c.Size != uint64(len(readme)) || c.Binary || c.Truncated ||
		deref(c.Text) != readme || c.SHA256 != sha256Hex([]byte(readme)) {
		t.Fatalf("README.md = %+v (text %q), want its whole text", c, deref(c.Text))
	}

	// A sensitive name is marked in its folder and shown only once the
	// owner confirms.
	notes := owner.listFiles(w.ID, filepath.Join(root, "notes"))
	if got := names(notes); got != ".env big.txt todo.md" || notes.Git != nil {
		t.Fatalf("notes = %s, git %+v; want .env big.txt todo.md outside git", got, notes.Git)
	}
	env := filepath.Join(root, "notes", ".env")
	if e := entryNamed(t, notes, ".env"); !e.Sensitive {
		t.Errorf(".env entry = %+v, want sensitive", e)
	}
	var unused fileContent
	if status, code, err := owner.get(contentPath(w.ID, env, false), &unused); err != nil || status != http.StatusConflict || code != "confirm_sensitive" {
		t.Fatalf("read .env unconfirmed = %d %s %v, want 409 confirm_sensitive", status, code, err)
	}
	var shown fileContent
	if status, code, err := owner.get(contentPath(w.ID, env, true), &shown); err != nil || status != http.StatusOK ||
		deref(shown.Text) != "TOKEN=not-a-real-secret\n" {
		t.Fatalf("read .env confirmed = %d %s %v %q", status, code, err, deref(shown.Text))
	}

	// Another account: not found, as for every route of a worker it does
	// not own.
	if _, err := cp.stack.Accounts.CreateAccount(context.Background(), "second@example.com", password); err != nil {
		t.Fatal(err)
	}
	other := cp.logIn(t, "second@example.com")
	for _, path := range []string{filesPath(w.ID, ""), filesPath(w.ID, app), contentPath(w.ID, filepath.Join(app, "README.md"), false)} {
		var l fileListing
		if status, code, err := other.get(path, &l); err != nil || status != http.StatusNotFound || code != "not_found" {
			t.Errorf("second account GET %s = %d %s %v, want 404 not_found", path, status, code, err)
		}
	}
}

// heartbeatOf is the worker's current connection as GET /workers/{id}
// shows it.
func heartbeatOf(t *testing.T, u *user, workerID string) (status, session string, last time.Time) {
	t.Helper()
	var wk struct {
		Status  string `json:"status"`
		Session *struct {
			ID              string    `json:"id"`
			LastHeartbeatAt time.Time `json:"last_heartbeat_at"`
		} `json:"session"`
	}
	if got := u.call(http.MethodGet, "/api/v1/workers/"+workerID, nil, &wk); got != http.StatusOK || wk.Session == nil {
		t.Fatalf("worker = %d, session %v", got, wk.Session)
	}
	return wk.Status, wk.Session.ID, wk.Session.LastHeartbeatAt
}

// printer makes the agent print a line every 2 ms until the test ends.
func printer(t *testing.T, w *workerProc) {
	t.Helper()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		line := bytes.Repeat([]byte("agent output "), 80)
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			_ = w.backend.Print(line)
		}
	}()
	// Before the worker's own cleanup, which ends the terminal.
	t.Cleanup(func() { close(stop); wg.Wait() })
}

// collectOutput reads tb's output into a buffer until the stream ends.
func collectOutput(tb *tab) *syncBuffer {
	out := &syncBuffer{}
	go func() {
		for {
			_, f, err := tb.conn.Read(context.Background())
			if err != nil {
				return
			}
			if len(f) >= 9 && f[0] == 0x01 {
				_, _ = out.Write(f[9:])
			}
		}
	}()
	return out
}

// D-047 F4, spec §4.7: full-size previews while the agent prints a lot.
// Each crosses in many parts, beside terminal output, and the worker's
// connection stays healthy throughout: keystrokes and output still cross, a
// heartbeat is recorded and its ack comes back while a reply is open, and the
// worker never reconnects. The proxy holds the first preview's last part
// back until a heartbeat has gone through and its ack come back, so a
// heartbeat and its ack land inside the reply every time, not by luck.
//
// It cannot say which queue the worker sent the parts on: the proxy holds the
// last part only after the worker wrote it, so a heartbeat that overtook
// nothing still crosses here. That file replies wait on the data queue with
// terminal output, and heartbeats stay ahead of both, is proved by
// TestFileRepliesGoOnTheDataQueue and TestHeartbeatsSurviveAnOutputFlood in
// go/internal/worker/connection.
func TestAFullPreviewCrossesWhileHeartbeatsKeepFlowing(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	proxy := startFrameProxy(t, cp)
	w, root := startFilesWorker(t, cp, owner, proxy.URL)
	big := filepath.Join(root, "notes", "big.txt")
	tb := owner.openStream(owner.waitForSession(w.ID).ID, 100, 30)
	tb.ReadSnapshot()
	output := collectOutput(tb)
	printer(t, w)

	var (
		mu        sync.Mutex
		first     string // the first preview's request id
		partSizes []int  // its parts, each a whole WorkerMessage
		heldBack  bool
		beat      uint64 // the first heartbeat after the hold
		beatSeen  bool
		acked     bool
	)
	held, ackedBack := make(chan struct{}), make(chan struct{})
	proxy.onWorker(func(m *workerv1.WorkerMessage) verdict {
		mu.Lock()
		defer mu.Unlock()
		if r := m.GetFilesReply(); r != nil {
			if first == "" {
				first = r.GetRequestId()
			}
			if r.GetRequestId() != first || heldBack {
				return pass
			}
			partSizes = append(partSizes, proto.Size(m))
			if r.GetLast() {
				heldBack = true
				close(held)
				return hold
			}
		}
		if hb := m.GetHeartbeat(); hb != nil && heldBack && !beatSeen {
			beat, beatSeen = hb.GetSequence(), true
		}
		return pass
	})
	proxy.onControlPlane(func(m *workerv1.ControlPlaneMessage) verdict {
		a := m.GetHeartbeatAck()
		mu.Lock()
		saw := a != nil && beatSeen && !acked && a.GetSequence() == beat
		acked = acked || saw
		mu.Unlock()
		if saw {
			// The test releases the held part, once its checks are done too.
			close(ackedBack)
		}
		return pass
	})

	_, session, before := heartbeatOf(t, owner, w.ID)
	type result struct {
		c      fileContent
		status int
		code   string
		err    error
	}
	preview := make(chan result, 1)
	go func() {
		var r result
		r.status, r.code, r.err = owner.get(contentPath(w.ID, big, false), &r.c)
		preview <- r
	}()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the preview's last part never reached the proxy")
	}

	// The reply is open: every part but the last is on the control plane, and
	// the last waits at the proxy until the checks below and the heartbeat's
	// ack are both in. A keystroke crosses, and the agent's output reaches
	// the tab.
	tb.Type("still here\r")
	if in, ok := w.backend.ReadInput(5 * time.Second); !ok || string(in) != "still here\r" {
		t.Fatalf("terminal got %q, %v during the preview", in, ok)
	}
	marker := fmt.Sprintf("<marker %d>", time.Now().UnixNano())
	if err := w.backend.Print([]byte(marker)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "the agent's output during the preview", func() bool { return strings.Contains(output.String(), marker) })

	select {
	case <-ackedBack:
	case <-time.After(10 * time.Second):
		t.Fatal("no heartbeat crossed and was acknowledged while the preview was open")
	}
	// Both the ack and the checks above are in: the reply may now end.
	proxy.Release()
	var r result
	select {
	case r = <-preview:
	case <-time.After(10 * time.Second):
		t.Fatal("the preview never came back after the proxy released its last part")
	}
	if r.err != nil || r.status != http.StatusOK {
		t.Fatalf("preview = %d %s %v, want 200", r.status, r.code, r.err)
	}
	if p := previewProblem(r.c, big); p != "" {
		t.Fatal(p)
	}
	mu.Lock()
	sizes := partSizes
	mu.Unlock()
	// 512 KiB in parts of at most 48 KiB, each part filled before the next.
	if len(sizes) < files.MaxPreviewBytes/workerws.MaxFilesPartBytes+1 {
		t.Errorf("the preview came in %d parts, want at least %d", len(sizes), files.MaxPreviewBytes/workerws.MaxFilesPartBytes+1)
	}
	for i, n := range sizes {
		if n > workerws.MaxFilesPartBytes {
			t.Errorf("part %d is %d bytes, over MaxFilesPartBytes", i, n)
		}
	}
	status, again, after := heartbeatOf(t, owner, w.ID)
	if status != "online" || again != session || !after.After(before) {
		t.Fatalf("worker after the preview = %s, session %s, last heartbeat %v; want online, %s, after %v", status, again, after, session, before)
	}

	// More previews at once, the agent still printing.
	var wg sync.WaitGroup
	problems := make(chan string, 12)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 4 {
				var c fileContent
				status, code, err := owner.get(contentPath(w.ID, big, false), &c)
				if err != nil || status != http.StatusOK {
					problems <- fmt.Sprintf("preview = %d %s %v", status, code, err)
					return
				}
				if p := previewProblem(c, big); p != "" {
					problems <- p
					return
				}
			}
		}()
	}
	wg.Wait()
	close(problems)
	for p := range problems {
		t.Error(p)
	}
	tb.Type("after\r")
	if in, ok := w.backend.ReadInput(5 * time.Second); !ok || string(in) != "after\r" {
		t.Fatalf("terminal got %q, %v after the previews", in, ok)
	}
	if status, again, _ := heartbeatOf(t, owner, w.ID); status != "online" || again != session || proxy.Accepted() != 1 {
		t.Fatalf("worker = %s, session %s, %d connections; want online on its first connection %s", status, again, proxy.Accepted(), session)
	}
}

// D-047 F4, spec §4.7: the worker's connection drops after a listing was
// sent and before any of its answer came back. The owner is told at once
// that the worker is offline (409), not after the 10 s deadline, and
// browsing works again once the worker reconnects. The proxy drops the
// request itself and hangs up, so the drop is always before the first part.
func TestADropBeforeTheFirstPartIsWorkerOffline(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	proxy := startFrameProxy(t, cp)
	w, root := startFilesWorker(t, cp, owner, proxy.URL)

	var once sync.Once
	proxy.onControlPlane(func(m *workerv1.ControlPlaneMessage) verdict {
		v := pass
		if m.GetFilesRequest() != nil {
			once.Do(func() {
				proxy.Pause() // the worker stays away until the answer is in
				v = hangUpBefore
			})
		}
		return v
	})
	start := time.Now()
	var l fileListing
	status, code, err := owner.get(filesPath(w.ID, root), &l)
	if err != nil || status != http.StatusConflict || code != "worker_offline" {
		t.Fatalf("list across the drop = %d %s %v, want 409 worker_offline", status, code, err)
	}
	if took := time.Since(start); took >= files.DefaultTimeout/2 {
		t.Fatalf("the answer took %v: the call should end with its connection, not its deadline", took)
	}

	proxy.Resume()
	waitFor(t, 10*time.Second, "browsing after the reconnect", func() bool {
		status, _, err := owner.get(filesPath(w.ID, root), &l)
		return err == nil && status == http.StatusOK
	})
	if names(l) != "app notes" || proxy.Accepted() != 2 {
		t.Fatalf("after the reconnect: %s over %d connections, want app notes over 2", names(l), proxy.Accepted())
	}
}

// D-047 F4, spec §4.7: the worker's connection drops after the first part of
// a preview arrived. The owner gets 504 worker_timeout at once, not after
// the 10 s deadline, never a shortened file, and the preview works again
// once the worker reconnects. The proxy passes the first part on and hangs
// up right behind it, so the control plane always has that part and no
// other.
func TestADropAfterTheFirstPartIsATimeout(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	proxy := startFrameProxy(t, cp)
	w, root := startFilesWorker(t, cp, owner, proxy.URL)
	big := filepath.Join(root, "notes", "big.txt")

	var once sync.Once
	proxy.onWorker(func(m *workerv1.WorkerMessage) verdict {
		v := pass
		if r := m.GetFilesReply(); r != nil && r.GetPart() == 0 && r.GetContent() != nil && !r.GetLast() {
			once.Do(func() {
				proxy.Pause()
				v = hangUpAfter
			})
		}
		return v
	})
	start := time.Now()
	var c fileContent
	status, code, err := owner.get(contentPath(w.ID, big, false), &c)
	if err != nil || status != http.StatusGatewayTimeout || code != "worker_timeout" {
		t.Fatalf("preview across the drop = %d %s %v, want 504 worker_timeout", status, code, err)
	}
	if took := time.Since(start); took >= files.DefaultTimeout/2 {
		t.Fatalf("the answer took %v: the call should end with its connection, not its deadline", took)
	}

	proxy.Resume()
	waitFor(t, 10*time.Second, "a preview after the reconnect", func() bool {
		status, _, err := owner.get(contentPath(w.ID, big, false), &c)
		return err == nil && status == http.StatusOK
	})
	if p := previewProblem(c, big); p != "" || proxy.Accepted() != 2 {
		t.Fatalf("after the reconnect over %d connections (want 2): %s", proxy.Accepted(), p)
	}
}
