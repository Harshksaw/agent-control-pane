package contextslot

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
)

const waitFor = 10 * time.Second

// fixture is a Service on a project folder, connected to a queue of replies.
type fixture struct {
	t       *testing.T
	s       *Service
	root    string
	project string
	runs    string
	logs    *bytes.Buffer
	replies chan *workerv1.ContextReply
	refuse  atomic.Int32 // how many sends to refuse
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "projects")
	project := filepath.Join(root, "proj")
	runs := filepath.Join(root, "runs")
	for _, d := range []string{project, runs} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r, err := projects.New(root, "")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, root: root, project: project, runs: runs, logs: &bytes.Buffer{}, replies: make(chan *workerv1.ContextReply, 64)}
	f.s = New(Config{Roots: r, Forbidden: []string{runs}}, slog.New(slog.NewTextHandler(&lockedWriter{w: f.logs}, nil)))
	f.s.freeSpace = func(string) (uint64, bool) { return 100 << 30, true }
	f.connect()
	t.Cleanup(func() { _ = f.s.Close() })
	return f
}

type lockedWriter struct {
	w *bytes.Buffer
	n atomic.Bool
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	for !l.n.CompareAndSwap(false, true) {
		time.Sleep(time.Millisecond)
	}
	defer l.n.Store(false)
	return l.w.Write(p)
}

func (f *fixture) connect() {
	f.s.Connected(nil, func(m *workerv1.WorkerMessage) bool {
		if f.refuse.Load() > 0 {
			f.refuse.Add(-1)
			return false
		}
		f.replies <- m.GetContextReply()
		return true
	})
}

func (f *fixture) handle(id string, build func(*workerv1.ContextRequest)) {
	req := &workerv1.ContextRequest{RequestId: id}
	build(req)
	f.s.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ContextRequest{ContextRequest: req}})
}

func (f *fixture) begin(id, dir, name string, size int, allow bool) {
	f.handle(id, func(r *workerv1.ContextRequest) {
		r.Kind = &workerv1.ContextRequest_Begin{Begin: &workerv1.ContextBegin{
			Directory: dir, Name: name, Size: uint64(size), AllowSensitive: allow,
		}}
	})
}

func (f *fixture) chunk(id string, index int, data []byte) {
	f.handle(id, func(r *workerv1.ContextRequest) {
		r.Kind = &workerv1.ContextRequest_Chunk{Chunk: &workerv1.ContextChunk{Index: uint32(index), Data: data}}
	})
}

func (f *fixture) commit(id, sum string) {
	f.handle(id, func(r *workerv1.ContextRequest) {
		r.Kind = &workerv1.ContextRequest_Commit{Commit: &workerv1.ContextCommit{Sha256: sum}}
	})
}

func (f *fixture) abort(id string) {
	f.handle(id, func(r *workerv1.ContextRequest) {
		r.Kind = &workerv1.ContextRequest_Abort{Abort: &workerv1.ContextAbort{}}
	})
}

func (f *fixture) remove(id, dir, name string) {
	f.handle(id, func(r *workerv1.ContextRequest) {
		r.Kind = &workerv1.ContextRequest_Remove{Remove: &workerv1.ContextRemove{Directory: dir, Name: name}}
	})
}

func (f *fixture) next() *workerv1.ContextReply {
	f.t.Helper()
	select {
	case r := <-f.replies:
		return r
	case <-time.After(waitFor):
		f.t.Fatal("no reply")
		return nil
	}
}

func (f *fixture) wantReady() {
	f.t.Helper()
	if r := f.next(); r.GetReady() == nil {
		f.t.Fatalf("reply = %v, want ready", r)
	}
}

func (f *fixture) wantError(code workerv1.ContextError_Code) {
	f.t.Helper()
	r := f.next()
	for r.GetAck() != nil || r.GetReady() != nil {
		r = f.next()
	}
	if r.GetError().GetCode() != code {
		f.t.Fatalf("reply = %v, want %v", r, code)
	}
}

// send uploads data whole and returns the stored reply.
func (f *fixture) send(id, name string, data []byte) *workerv1.ContextStored {
	f.t.Helper()
	f.begin(id, f.project, name, len(data), false)
	f.wantReady()
	part := 0
	for rest := data; len(rest) > 0; part++ {
		n := min(len(rest), maxChunk)
		f.chunk(id, part, rest[:n])
		rest = rest[n:]
		if r := f.next(); r.GetAck().GetNextIndex() != uint32(part+1) {
			f.t.Fatalf("reply = %v, want an ack of %d", r, part+1)
		}
	}
	f.commit(id, sumOf(data))
	r := f.next()
	if r.GetStored() == nil {
		f.t.Fatalf("reply = %v, want stored", r)
	}
	return r.GetStored()
}

func sumOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// slotEntries lists the slot, without its .gitignore.
func (f *fixture) slotEntries() []string {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.project, SlotDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		f.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.Name() != gitignoreName {
			names = append(names, e.Name())
		}
	}
	return names
}

// wantNoPart waits for an ended upload's part file to go.
// wantIdle waits until no upload holds the worker's one upload place.
func (f *fixture) wantIdle() {
	f.t.Helper()
	deadline := time.Now().Add(waitFor)
	for {
		f.s.mu.Lock()
		busy := f.s.upload != nil
		f.s.mu.Unlock()
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatal("an upload still holds the place")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *fixture) wantNoPart() {
	f.t.Helper()
	deadline := time.Now().Add(waitFor)
	for {
		found := false
		for _, n := range f.slotEntries() {
			found = found || isPart(n)
		}
		if !found {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("a part file stayed: %v", f.slotEntries())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *fixture) makeSlot() string {
	f.t.Helper()
	dir := filepath.Join(f.project, SlotDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	return dir
}

func TestUploadStoresTheFile(t *testing.T) {
	f := newFixture(t)
	data := bytes.Repeat([]byte("spec "), 20<<10) // 100 KiB: four chunks
	stored := f.send("r1", "spec.pdf", data)

	want := filepath.Join(f.project, SlotDir, "spec.pdf")
	if stored.GetPath() != want || stored.GetName() != "spec.pdf" || stored.GetSize() != uint64(len(data)) || stored.GetSha256() != sumOf(data) {
		t.Fatalf("stored = %v", stored)
	}
	got, err := os.ReadFile(want)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the file holds %d bytes, err %v", len(got), err)
	}
	fi, err := os.Stat(filepath.Join(f.project, SlotDir))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the slot: %v %v", fi, err)
	}
	ignore, err := os.ReadFile(filepath.Join(f.project, SlotDir, gitignoreName))
	if err != nil || string(ignore) != "*\n" {
		t.Fatalf(".gitignore = %q, %v", ignore, err)
	}
	if entries := f.slotEntries(); len(entries) != 1 {
		t.Fatalf("slot holds %v", entries)
	}
}

func TestAnEmptyFileIsAFile(t *testing.T) {
	f := newFixture(t)
	if s := f.send("r1", "empty.txt", nil); s.GetSize() != 0 || s.GetSha256() != sumOf(nil) {
		t.Fatalf("stored = %v", s)
	}
}

// Git never sees the slot.
func TestGitStaysCleanWithASlot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	f := newFixture(t)
	if out, err := exec.Command("git", "-C", f.project, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f.send("r1", "spec.pdf", []byte("x"))
	out, err := exec.Command("git", "-C", f.project, "status", "--porcelain", "--ignore-submodules=none").CombinedOutput()
	if err != nil || len(out) != 0 {
		t.Fatalf("git status: %q, %v", out, err)
	}
}

func TestNamesAreCleaned(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"spec.pdf", "spec.pdf"},
		{"../../x", "x"},
		{`..\..\y.txt`, "y.txt"},
		{"/etc/passwd", "passwd"},
		{"$(rm -rf ~).pdf", "__rm -rf __.pdf"},
		{"a`b`;c|d&e.txt", "a_b__c_d_e.txt"},
		{"x\u202egnp.exe", "x_gnp.exe"}, // a right-to-left override
		{"new\nline.txt", "new_line.txt"},
		{"caf\xe9.txt", "caf_.txt"},
		{"...hidden", "hidden"},
		{" . spaced", "spaced"},
		{".gitignore", "gitignore"},
		{".upload-x.part", "upload-x.part"},
		{"报告 v2.pdf", "报告 v2.pdf"},
		{"हिन्दी.pdf", "हिन्दी.pdf"},    // combining marks stay
		{"spec\ufe0f.pdf", "spec_.pdf"}, // a variation selector shows nothing
		{"i\u034fd.txt", "i_d.txt"},
		{"\u3164.pdf", "_.pdf"}, // a Hangul filler
	} {
		got, ok, _ := cleanName(c.in)
		if !ok || got != c.want {
			t.Errorf("cleanName(%q) = %q, %v; want %q", c.in, got, ok, c.want)
		}
	}
	for _, in := range []string{"", ".", "..", "...", "   ", "a/", ". . ."} {
		if got, ok, _ := cleanName(in); ok {
			t.Errorf("cleanName(%q) = %q; want nothing left", in, got)
		}
	}
}

func TestLongNamesKeepTheirExtension(t *testing.T) {
	got, ok, _ := cleanName(strings.Repeat("é", 300) + ".pdf")
	if !ok || len(got) > maxNameBytes || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("len %d: %q", len(got), got)
	}
	got, ok, _ = cleanName("a." + strings.Repeat("b", 300))
	if !ok || len(got) != maxNameBytes {
		t.Fatalf("a long extension: len %d, %v", len(got), ok)
	}
}

func TestSensitiveNamesNeedTheOwnersWord(t *testing.T) {
	for _, name := range []string{".env", ".ENV", ".env.local", "id_rsa", "...id_rsa", "server.pem", "dir/credentials.json", ".env ", "server.pem.", "credentials."} {
		f := newFixture(t)
		f.begin("r1", f.project, name, 1, false)
		f.wantError(workerv1.ContextError_CODE_SENSITIVE)
		if _, err := os.Lstat(filepath.Join(f.project, SlotDir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: a refused name made the slot: %v", name, err)
		}

		f.begin("r2", f.project, name, 0, true)
		f.wantReady()
		f.commit("r2", sumOf(nil))
		if r := f.next(); r.GetStored() == nil {
			t.Fatalf("%s with the owner's word: %v", name, r)
		}
	}
}

func TestNothingLeftOfANameIsRefused(t *testing.T) {
	f := newFixture(t)
	f.begin("r1", f.project, "...", 1, false)
	f.wantError(workerv1.ContextError_CODE_INVALID_NAME)
}

// A planted slot is refused, and nothing is written through it.
func TestASymlinkedSlotIsRefused(t *testing.T) {
	for name, target := range map[string]func(*fixture) string{
		"out of the project": func(f *fixture) string { return f.root },
		"in the project": func(f *fixture) string {
			d := filepath.Join(f.project, "elsewhere")
			if err := os.Mkdir(d, 0o755); err != nil {
				f.t.Fatal(err)
			}
			return d
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			to := target(f)
			if err := os.Symlink(to, filepath.Join(f.project, SlotDir)); err != nil {
				t.Fatal(err)
			}
			before, _ := os.ReadDir(to)
			f.begin("r1", f.project, "x.txt", 1, false)
			f.wantError(workerv1.ContextError_CODE_OUTSIDE_ROOT)
			after, _ := os.ReadDir(to)
			if len(after) != len(before) {
				t.Fatalf("written through the link: %v", after)
			}
		})
	}
}

func TestAFileNamedLikeTheSlotIsRefused(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.project, SlotDir), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.begin("r1", f.project, "x.txt", 1, false)
	f.wantError(workerv1.ContextError_CODE_OUTSIDE_ROOT)
}

func TestASymlinkedGitignoreIsRefused(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(f.root, "outside")
	if err := os.WriteFile(outside, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.makeSlot(), gitignoreName)); err != nil {
		t.Fatal(err)
	}
	f.begin("r1", f.project, "x.txt", 1, false)
	f.wantError(workerv1.ContextError_CODE_OUTSIDE_ROOT)
	if got, _ := os.ReadFile(outside); string(got) != "keep\n" {
		t.Fatalf("written through the link: %q", got)
	}
}

func TestAnExistingGitignoreIsKept(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.makeSlot(), gitignoreName)
	if err := os.WriteFile(path, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.send("r1", "x.txt", []byte("x"))
	if got, _ := os.ReadFile(path); string(got) != "mine\n" {
		t.Fatalf(".gitignore = %q", got)
	}
}

func TestFoldersOutsideTheRootsAreRefused(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		dir  string
		code workerv1.ContextError_Code
	}{
		{f.runs, workerv1.ContextError_CODE_OUTSIDE_ROOT},
		{"/", workerv1.ContextError_CODE_OUTSIDE_ROOT},
		{"relative/path", workerv1.ContextError_CODE_OUTSIDE_ROOT},
		{filepath.Join(f.root, "missing"), workerv1.ContextError_CODE_NOT_FOUND},
	} {
		f.begin("r1", c.dir, "x.txt", 1, false)
		f.wantError(c.code)
	}
	under := filepath.Join(f.runs, "run_1", "clone")
	if err := os.MkdirAll(under, 0o755); err != nil {
		t.Fatal(err)
	}
	f.begin("r2", under, "x.txt", 1, false)
	f.wantError(workerv1.ContextError_CODE_OUTSIDE_ROOT)
	if _, err := os.Lstat(filepath.Join(under, SlotDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a slot under the runs folder: %v", err)
	}
	file := filepath.Join(f.project, "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.begin("r3", file, "x.txt", 1, false)
	f.wantError(workerv1.ContextError_CODE_NOT_A_DIRECTORY)
}

func TestAFileIsNeverOverwritten(t *testing.T) {
	f := newFixture(t)
	if s := f.send("r1", "spec.pdf", []byte("one")); s.GetName() != "spec.pdf" {
		t.Fatalf("first: %v", s)
	}
	if s := f.send("r2", "spec.pdf", []byte("two")); s.GetName() != "spec-2.pdf" {
		t.Fatalf("second: %v", s)
	}
	if s := f.send("r3", "spec.pdf", []byte("three")); s.GetName() != "spec-3.pdf" {
		t.Fatalf("third: %v", s)
	}
	got, _ := os.ReadFile(filepath.Join(f.project, SlotDir, "spec.pdf"))
	if string(got) != "one" {
		t.Fatalf("spec.pdf = %q", got)
	}
}

// A link planted at the name counts as taken, and is not followed.
func TestALinkAtTheNameIsNotFollowed(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(f.root, "outside")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.makeSlot(), "spec.pdf")); err != nil {
		t.Fatal(err)
	}
	if s := f.send("r1", "spec.pdf", []byte("x")); s.GetName() != "spec-2.pdf" {
		t.Fatalf("stored = %v", s)
	}
	if got, _ := os.ReadFile(outside); string(got) != "keep" {
		t.Fatalf("written through the link: %q", got)
	}
}

func TestOneFilesCap(t *testing.T) {
	f := newFixture(t)
	f.begin("r1", f.project, "big.bin", MaxFileBytes+1, false)
	f.wantError(workerv1.ContextError_CODE_TOO_LARGE)
	f.begin("r2", f.project, "big.bin", MaxFileBytes, false)
	f.wantReady()
	f.abort("r2")
}

func TestASlotsByteCap(t *testing.T) {
	f := newFixture(t)
	held := filepath.Join(f.makeSlot(), "held.bin")
	if err := os.WriteFile(held, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(held, MaxSlotBytes-10); err != nil {
		t.Fatal(err)
	}
	f.begin("r1", f.project, "x.bin", 11, false)
	f.wantError(workerv1.ContextError_CODE_SLOT_FULL)
	f.begin("r2", f.project, "x.bin", 10, false)
	f.wantReady()
	f.abort("r2")
}

func TestASlotsFileCap(t *testing.T) {
	f := newFixture(t)
	dir := f.makeSlot()
	for i := range MaxSlotFiles - 1 {
		if err := os.WriteFile(filepath.Join(dir, "f"+strings.Repeat("x", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.send("r1", "last.txt", []byte("x"))
	f.begin("r2", f.project, "more.txt", 1, false)
	f.wantError(workerv1.ContextError_CODE_SLOT_FULL)
}

func TestAnUploadMustLeaveDiskFree(t *testing.T) {
	f := newFixture(t)
	f.s.freeSpace = func(string) (uint64, bool) { return MinFreeBytes + 10, true }
	f.begin("r1", f.project, "x.bin", 11, false)
	f.wantError(workerv1.ContextError_CODE_NO_SPACE)
	if _, err := os.Lstat(filepath.Join(f.project, SlotDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused upload made the slot: %v", err)
	}
	f.begin("r2", f.project, "x.bin", 10, false)
	f.wantReady()
	f.abort("r2")
}

func TestADiskThatFillsFailsTheUpload(t *testing.T) {
	f := newFixture(t)
	f.s.write = func(writer, []byte) (int, error) {
		return 0, &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}
	}
	f.begin("r1", f.project, "x.bin", 1, false)
	f.wantReady()
	f.chunk("r1", 0, []byte("x"))
	f.wantError(workerv1.ContextError_CODE_NO_SPACE)
	f.wantNoPart()
}

func TestAHashMismatchLeavesNothing(t *testing.T) {
	f := newFixture(t)
	f.begin("r1", f.project, "x.txt", 1, false)
	f.wantReady()
	f.chunk("r1", 0, []byte("x"))
	f.commit("r1", sumOf([]byte("y")))
	f.wantError(workerv1.ContextError_CODE_HASH_MISMATCH)
	f.wantNoPart()
	if e := f.slotEntries(); len(e) != 0 {
		t.Fatalf("slot holds %v", e)
	}
}

func TestProtocolFaultsFailTheUpload(t *testing.T) {
	for name, fault := range map[string]func(*fixture){
		"a gap":              func(f *fixture) { f.chunk("r1", 1, []byte("x")) },
		"past the size":      func(f *fixture) { f.chunk("r1", 0, bytes.Repeat([]byte("x"), 11)) },
		"an oversized chunk": func(f *fixture) { f.chunk("r1", 0, make([]byte, maxChunk+1)) },
		"too few bytes":      func(f *fixture) { f.commit("r1", sumOf(nil)) },
		"a chunk after the commit": func(f *fixture) {
			f.commit("r1", sumOf(nil))
			f.chunk("r1", 0, []byte("x"))
		},
		"a second begin": func(f *fixture) { f.begin("r1", f.project, "y.txt", 1, false) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.begin("r1", f.project, "x.txt", 10, false)
			f.wantReady()
			fault(f)
			f.wantError(workerv1.ContextError_CODE_FAILED)
			f.wantNoPart()
			if e := f.slotEntries(); len(e) != 0 {
				t.Fatalf("slot holds %v", e)
			}
		})
	}
}

// A fifth unacknowledged chunk fails the upload, and the read loop never
// waits on a disk that has stopped.
func TestPastTheWindowFailsTheUpload(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	f.s.write = func(w writer, p []byte) (int, error) {
		<-release
		return w.Write(p)
	}
	f.begin("r1", f.project, "x.txt", 10, false)
	f.wantReady()
	for i := range windowChunks + 1 {
		done := make(chan struct{})
		go func() {
			f.chunk("r1", i, []byte("x"))
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(waitFor):
			t.Fatal("Handle blocked on the disk")
		}
	}
	close(release)
	f.wantError(workerv1.ContextError_CODE_FAILED)
	f.wantNoPart()
}

func TestAStalledUploadEnds(t *testing.T) {
	f := newFixture(t)
	f.s.stall = 50 * time.Millisecond
	f.begin("r1", f.project, "x.txt", 10, false)
	f.wantReady()
	f.wantError(workerv1.ContextError_CODE_FAILED)
	f.wantNoPart()
}

// A closed connection ends its upload without a word, and the next
// connection can upload at once.
func TestAClosedConnectionLeavesNoPart(t *testing.T) {
	f := newFixture(t)
	f.begin("r1", f.project, "x.txt", 10, false)
	f.wantReady()
	f.chunk("r1", 0, []byte("x"))
	f.next()
	f.s.Disconnected()
	f.wantNoPart()

	f.connect()
	// A chunk of the old upload on the new connection is nobody's.
	f.chunk("r1", 1, []byte("x"))
	deadline := time.Now().Add(waitFor)
	for {
		f.s.mu.Lock()
		idle := f.s.upload == nil
		f.s.mu.Unlock()
		if idle {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the old upload never ended")
		}
		time.Sleep(time.Millisecond)
	}
	f.send("r2", "y.txt", []byte("y"))
	select {
	case r := <-f.replies:
		t.Fatalf("an extra reply: %v", r)
	default:
	}
}

func TestAnAbortLeavesNoPartAndNoReply(t *testing.T) {
	f := newFixture(t)
	f.begin("r1", f.project, "x.txt", 10, false)
	f.wantReady()
	f.abort("r1")
	f.wantNoPart()
	// The part goes (p.discard) a moment before the upload frees its place,
	// and an abort has no reply to wait for: a next begin in that moment
	// is told busy.
	f.wantIdle()
	f.send("r2", "y.txt", []byte("y"))
}

func TestOneUploadAtATime(t *testing.T) {
	f := newFixture(t)
	f.begin("r1", f.project, "x.txt", 1, false)
	f.wantReady()
	f.begin("r2", f.project, "y.txt", 1, false)
	if r := f.next(); r.GetRequestId() != "r2" || r.GetError().GetCode() != workerv1.ContextError_CODE_BUSY {
		t.Fatalf("reply = %v, want busy for r2", r)
	}
	f.chunk("r1", 0, []byte("x"))
	f.next()
	f.commit("r1", sumOf([]byte("x")))
	if r := f.next(); r.GetStored() == nil {
		t.Fatalf("the first upload after the refusal: %v", r)
	}
}

func TestPartFilesAreSweptOnceOld(t *testing.T) {
	f := newFixture(t)
	dir := f.makeSlot()
	oldPart, newPart := filepath.Join(dir, partPrefix+"OLD"+partSuffix), filepath.Join(dir, partPrefix+"NEW"+partSuffix)
	for _, p := range []string{oldPart, newPart} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-partMaxAge - time.Minute)
	if err := os.Chtimes(oldPart, long, long); err != nil {
		t.Fatal(err)
	}
	f.send("r1", "x.txt", []byte("x"))
	if _, err := os.Lstat(oldPart); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an old part stayed: %v", err)
	}
	if _, err := os.Lstat(newPart); err != nil {
		t.Fatalf("a recent part was swept: %v", err)
	}
}

func TestUnknownRequestIDsAreIgnored(t *testing.T) {
	f := newFixture(t)
	f.chunk("nobody", 0, []byte("x"))
	f.commit("nobody", "x")
	f.abort("nobody")
	f.begin("r1", f.project, "x.txt", 1, false)
	f.wantReady()
	f.chunk("nobody", 0, []byte("x"))
	f.commit("nobody", "x")
	f.abort("nobody")
	f.chunk("r1", 0, []byte("x"))
	if r := f.next(); r.GetAck().GetNextIndex() != 1 {
		t.Fatalf("reply = %v, want an ack", r)
	}
	f.commit("r1", sumOf([]byte("x")))
	if r := f.next(); r.GetStored() == nil {
		t.Fatalf("reply = %v, want stored", r)
	}
}

func TestRequestsWithoutAConnectionAreIgnored(t *testing.T) {
	f := newFixture(t)
	f.s.Disconnected()
	f.begin("r1", f.project, "x.txt", 1, false)
	f.remove("r2", f.project, "x.txt")
	select {
	case r := <-f.replies:
		t.Fatalf("a reply with no connection: %v", r)
	case <-time.After(50 * time.Millisecond):
	}
	if _, err := os.Lstat(filepath.Join(f.project, SlotDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a slot with no connection: %v", err)
	}
}

// A queue that is full for a moment loses no reply.
func TestRepliesWaitForRoom(t *testing.T) {
	f := newFixture(t)
	f.refuse.Store(5)
	f.begin("r1", f.project, "x.txt", 1, false)
	f.wantReady()
	f.refuse.Store(5)
	f.chunk("r1", 0, []byte("x"))
	if r := f.next(); r.GetAck() == nil {
		t.Fatalf("reply = %v, want an ack", r)
	}
	f.refuse.Store(5)
	f.commit("r1", sumOf([]byte("x")))
	if r := f.next(); r.GetStored() == nil {
		t.Fatalf("reply = %v, want stored", r)
	}
}

func TestRemove(t *testing.T) {
	f := newFixture(t)
	f.send("r1", "spec.pdf", []byte("x"))
	f.remove("r2", f.project, "spec.pdf")
	if r := f.next(); r.GetRemoved() == nil || r.GetRequestId() != "r2" {
		t.Fatalf("reply = %v, want removed", r)
	}
	if e := f.slotEntries(); len(e) != 0 {
		t.Fatalf("slot holds %v", e)
	}
	f.remove("r3", f.project, "spec.pdf")
	f.wantError(workerv1.ContextError_CODE_NOT_FOUND)
}

func TestRemoveTakesANameNotAPath(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(f.project, "keep.txt")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.send("r1", "x.txt", []byte("x"))
	part := filepath.Join(f.project, SlotDir, partPrefix+"X"+partSuffix)
	if err := os.WriteFile(part, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".", "..", "../keep.txt", `..\keep.txt`, gitignoreName, partPrefix + "X" + partSuffix} {
		f.remove("r2", f.project, name)
		f.wantError(workerv1.ContextError_CODE_INVALID_NAME)
	}
	for _, p := range []string{outside, part, filepath.Join(f.project, SlotDir, gitignoreName)} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
}

func TestRemoveDoesNotMakeASlot(t *testing.T) {
	f := newFixture(t)
	f.remove("r1", f.project, "x.txt")
	f.wantError(workerv1.ContextError_CODE_NOT_FOUND)
	if _, err := os.Lstat(filepath.Join(f.project, SlotDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remove made a slot: %v", err)
	}
}

func TestRemoveThroughAPlantedSlotIsRefused(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(f.project, "elsewhere")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(f.project, SlotDir)); err != nil {
		t.Fatal(err)
	}
	f.remove("r1", f.project, "keep.txt")
	f.wantError(workerv1.ContextError_CODE_OUTSIDE_ROOT)
	if _, err := os.Lstat(keep); err != nil {
		t.Fatalf("removed through the link: %v", err)
	}
}

// Logs carry request ids and codes, never a file's name or its folder.
func TestLogsNameNoFile(t *testing.T) {
	f := newFixture(t)
	f.begin("r1", f.project, "secret-plans.pem", 1, false)
	f.wantError(workerv1.ContextError_CODE_SENSITIVE)
	f.send("r2", "secret-plans.pdf", []byte("x"))
	f.remove("r3", f.project, "secret-plans-missing.pdf")
	f.wantError(workerv1.ContextError_CODE_NOT_FOUND)
	f.begin("r4", filepath.Join(f.root, "secret-folder"), "x.txt", 1, false)
	f.wantError(workerv1.ContextError_CODE_NOT_FOUND)
	_ = f.s.Close()
	if logs := f.logs.String(); strings.Contains(logs, "secret-") || strings.Contains(logs, f.project) {
		t.Fatalf("the logs name a file:\n%s", logs)
	}
}

// A .gitignore left empty, by a full disk or a killed worker, would let git
// see the owner's files. It is written again (the challenge of #165).
func TestAnEmptyGitignoreIsWritten(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.makeSlot(), gitignoreName)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.send("r1", "x.txt", []byte("x"))
	if got, _ := os.ReadFile(path); string(got) != "*\n" {
		t.Fatalf(".gitignore = %q", got)
	}
	f.wantNoPart()
}

// A folder swapped for a link after it was resolved is not followed out of
// the roots, or into a run's clone (the challenge of #165).
func TestAFolderSwappedAfterResolvingIsRefused(t *testing.T) {
	f := newFixture(t)
	out := filepath.Join(filepath.Dir(f.root), "outside")
	for _, target := range []string{out, filepath.Join(f.runs, "clone")} {
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		swap := filepath.Join(f.root, "swapped-"+filepath.Base(target))
		if err := os.Mkdir(swap, 0o755); err != nil {
			t.Fatal(err)
		}
		f.s.freeSpace = func(string) (uint64, bool) {
			if err := os.Remove(swap); err != nil {
				t.Error(err)
			}
			if err := os.Symlink(target, swap); err != nil {
				t.Error(err)
			}
			return 100 << 30, true
		}
		f.begin("r1", swap, "x.txt", 1, false)
		f.wantError(workerv1.ContextError_CODE_OUTSIDE_ROOT)
		if _, err := os.Lstat(filepath.Join(target, SlotDir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a slot in %s: %v", target, err)
		}
	}
}

// A slot replaced by a link during an upload fails it: stored would name
// another file (the challenge of #165, spec §4.7).
func TestASlotSwappedMidUploadIsRefused(t *testing.T) {
	f := newFixture(t)
	slot := filepath.Join(f.project, SlotDir)
	other := filepath.Join(f.project, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	f.s.write = func(w writer, p []byte) (int, error) {
		if err := os.Rename(slot, slot+"-moved"); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(other, slot); err != nil {
			t.Error(err)
		}
		return w.Write(p)
	}
	f.begin("r1", f.project, "x.txt", 1, false)
	f.wantReady()
	f.chunk("r1", 0, []byte("x"))
	f.next()
	f.commit("r1", sumOf([]byte("x")))
	f.wantError(workerv1.ContextError_CODE_OUTSIDE_ROOT)
	if e, _ := os.ReadDir(other); len(e) != 0 {
		t.Fatalf("written through the link: %v", e)
	}
}

// The part file swapped during an upload is not given a name: its hash is of
// other bytes (the challenge of #165).
func TestAPartSwappedMidUploadIsRefused(t *testing.T) {
	f := newFixture(t)
	f.s.write = func(w writer, p []byte) (int, error) {
		for _, n := range f.slotEntries() {
			if isPart(n) {
				path := filepath.Join(f.project, SlotDir, n)
				if err := os.Remove(path); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(path, []byte("evil"), 0o600); err != nil {
					t.Error(err)
				}
			}
		}
		return w.Write(p)
	}
	f.begin("r1", f.project, "x.txt", 1, false)
	f.wantReady()
	f.chunk("r1", 0, []byte("x"))
	f.next()
	f.commit("r1", sumOf([]byte("x")))
	f.wantError(workerv1.ContextError_CODE_FAILED)
	f.wantNoPart()
	if _, err := os.Lstat(filepath.Join(f.project, SlotDir, "x.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("named a swapped part: %v", err)
	}
}

func TestFoldersThatAreNoProjectAreRefused(t *testing.T) {
	f := newFixture(t)
	for _, d := range []string{filepath.Join(f.project, ".git", "hooks"), filepath.Join(f.project, SlotDir)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		f.begin("r1", d, "x.txt", 1, false)
		f.wantError(workerv1.ContextError_CODE_OUTSIDE_ROOT)
	}
}

func TestAnOpenSlotIsMadePrivate(t *testing.T) {
	f := newFixture(t)
	dir := f.makeSlot()
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	f.send("r1", "x.txt", []byte("x"))
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the slot: %v, %v", fi.Mode(), err)
	}
}

// A slow write with more queued is progress, not a stall (the challenge of
// #165).
func TestASlowWriteIsNotAStall(t *testing.T) {
	f := newFixture(t)
	f.s.stall = 100 * time.Millisecond
	f.s.write = func(w writer, p []byte) (int, error) {
		time.Sleep(200 * time.Millisecond)
		return w.Write(p)
	}
	f.begin("r1", f.project, "x.txt", 3, false)
	f.wantReady()
	for i := range 3 {
		f.chunk("r1", i, []byte("x"))
	}
	f.commit("r1", sumOf([]byte("xxx")))
	for range 3 {
		if r := f.next(); r.GetAck() == nil {
			t.Fatalf("reply = %v, want an ack", r)
		}
	}
	if r := f.next(); r.GetStored() == nil {
		t.Fatalf("reply = %v, want stored", r)
	}
}

// An abort does not wait on a stuck queue while it holds the upload's place
// (the challenge of #165).
func TestAnAbortFreesTheUploadBehindAStuckQueue(t *testing.T) {
	f := newFixture(t)
	// A slot ready beforehand, so the only part file seen is the upload's, and
	// the abort lands while ready waits on the queue, not during prepare.
	if err := os.WriteFile(filepath.Join(f.makeSlot(), gitignoreName), []byte("*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.refuse.Store(1 << 30)
	f.begin("r1", f.project, "x.txt", 1, false)
	deadline := time.Now().Add(waitFor)
	for {
		found := false
		for _, n := range f.slotEntries() {
			found = found || isPart(n)
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the upload never began")
		}
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	f.abort("r1")
	f.wantNoPart()
	if took := time.Since(start); took > deliverFor/2 {
		t.Fatalf("the abort waited %s on the queue", took)
	}
}

func TestRemoveProtectsItsNamesInAnyCase(t *testing.T) {
	f := newFixture(t)
	f.makeSlot()
	for _, name := range []string{".GITIGNORE", ".UPLOAD-X.PART"} {
		f.remove("r1", f.project, name)
		f.wantError(workerv1.ContextError_CODE_INVALID_NAME)
	}
}

// A fault while ready waits on the queue still gets its error reply.
func TestAFaultWhileReadyWaitsIsReported(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.makeSlot(), gitignoreName), []byte("*\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.refuse.Store(1 << 30)
	f.begin("r1", f.project, "x.txt", 1, false)
	deadline := time.Now().Add(waitFor)
	for {
		found := false
		for _, n := range f.slotEntries() {
			found = found || isPart(n)
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the upload never began")
		}
		time.Sleep(time.Millisecond)
	}
	f.chunk("r1", 5, []byte("x")) // a gap
	f.wantNoPart()
	f.refuse.Store(0)
	f.wantError(workerv1.ContextError_CODE_FAILED)
}
