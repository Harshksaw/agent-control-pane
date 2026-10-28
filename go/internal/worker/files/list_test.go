package files

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// A listing: folders first, then everything else, case-insensitively;
// dot-files shown; symlinks followed only inside the root
// or the workspace; sensitive and unreadable names flagged.
func TestListShowsAFolder(t *testing.T) {
	root, workspace := testTree(t)
	outside := filepath.Join(filepath.Dir(root), "outside")
	write(t, filepath.Join(outside, "secret.txt"), []byte("s"))
	j := func(p string) string { return filepath.Join(root, "p", p) }
	mkdir(t, j("src"))
	mkdir(t, j("Docs"))
	write(t, j("b.txt"), []byte("hello"))
	write(t, j("A.md"), []byte("x"))
	write(t, j(".env"), []byte("KEY=1"))
	write(t, j(".github/ci.yml"), nil)
	write(t, j("caf\xe9\xe8"), []byte("x"))
	write(t, j("tab\tname"), []byte("x"))
	write(t, filepath.Join(workspace, "ws.txt"), []byte("w"))
	symlink(t, j("src"), j("srclink"))                          // a folder inside: shown as a folder
	symlink(t, j("b.txt"), j("blink"))                          // a file inside: shown as a file
	symlink(t, j(".env"), j("notes"))                           // a file inside, with a sensitive target
	symlink(t, filepath.Join(workspace, "ws.txt"), j("wslink")) // into the workspace: followed
	symlink(t, outside, j("out"))                               // outside both: a symlink, not followed
	symlink(t, filepath.Join(outside, "secret.txt"), j("outfile"))
	symlink(t, j("missing"), j("dangling"))
	symlink(t, j("loop"), j("loop"))
	if err := syscall.Mkfifo(j("fifo"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	l, _, ferr := ask(t, s, p, listMsg("req_1", filepath.Join(root, "p")))
	if ferr != nil {
		t.Fatalf("error %v", ferr)
	}
	if l.GetPath() != filepath.Join(root, "p") || l.GetRoot() != root || l.GetParent() != root || l.GetTruncated() {
		t.Fatalf("listing header = path %q root %q parent %q truncated %v", l.GetPath(), l.GetRoot(), l.GetParent(), l.GetTruncated())
	}
	if l.GetGit() != nil {
		t.Fatalf("git = %v outside any repository", l.GetGit())
	}
	var names []string
	for _, e := range l.GetEntries() {
		names = append(names, e.GetName())
	}
	want := []string{
		".github", "Docs", "src", "srclink", // folders
		".env", "A.md", "b.txt", "blink", "caf�", "dangling", "fifo", "loop", "notes", "out", "outfile", "tab�name", "wslink",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("names = %q\nwant    %q", names, want)
	}

	type exp struct {
		kind                        workerv1.DirectoryListing_Kind
		size                        uint64
		sensitive, outside, invalid bool
	}
	D, F, S, O := workerv1.DirectoryListing_KIND_DIRECTORY, workerv1.DirectoryListing_KIND_FILE, workerv1.DirectoryListing_KIND_SYMLINK, workerv1.DirectoryListing_KIND_OTHER
	for name, w := range map[string]exp{
		"src":      {kind: D},
		"srclink":  {kind: D},
		".env":     {kind: F, size: 5, sensitive: true},
		"b.txt":    {kind: F, size: 5},
		"blink":    {kind: F, size: 5},
		"notes":    {kind: F, size: 5, sensitive: true},
		"wslink":   {kind: F, size: 1},
		"out":      {kind: S, outside: true},
		"outfile":  {kind: S, outside: true},
		"dangling": {kind: S},
		"loop":     {kind: S},
		"fifo":     {kind: O},
		"caf�":     {kind: F, size: 1, invalid: true},
		"tab�name": {kind: F, size: 1, invalid: true},
	} {
		e := entryByName(l, name)
		if e == nil {
			t.Fatalf("no entry %q", name)
		}
		if e.GetKind() != w.kind || e.GetSize() != w.size || e.GetSensitive() != w.sensitive || e.GetOutsideRoot() != w.outside || e.GetInvalidName() != w.invalid {
			t.Errorf("%q = kind %v size %d sensitive %v outside %v invalid %v; want %+v", name,
				e.GetKind(), e.GetSize(), e.GetSensitive(), e.GetOutsideRoot(), e.GetInvalidName(), w)
		}
		if e.GetModifiedUnixMs() <= 0 && e.GetKind() != S {
			t.Errorf("%q has no modified time", name)
		}
		if e.GetGit() != workerv1.DirectoryListing_GIT_STATE_UNSPECIFIED || e.GetIgnored() || e.GetChangedInside() {
			t.Errorf("%q has git badges outside a repository", name)
		}
	}
}

// The root is listed for an empty path, has no parent, and the workspace
// outside the root is its own top.
func TestListTheTops(t *testing.T) {
	root, workspace := testTree(t)
	mkdir(t, filepath.Join(workspace, "w"))
	t.Setenv("HOME", root)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	for i, tc := range []struct{ path, want, parent string }{
		{"", root, ""},
		{"~", root, ""},
		{root + "/./", root, ""},
		{workspace, workspace, ""},
		{filepath.Join(workspace, "w"), filepath.Join(workspace, "w"), workspace},
	} {
		l, _, ferr := ask(t, s, p, listMsg(fmt.Sprintf("req_%d", i), tc.path))
		if ferr != nil || l.GetPath() != tc.want || l.GetParent() != tc.parent || l.GetRoot() != root {
			t.Errorf("list %q = path %q parent %q root %q, %v; want %q, %q", tc.path, l.GetPath(), l.GetParent(), l.GetRoot(), ferr, tc.want, tc.parent)
		}
	}
}

func TestListRefusals(t *testing.T) {
	root, workspace := testTree(t)
	write(t, filepath.Join(root, "file"), []byte("x"))
	mkdir(t, filepath.Join(root, "caf\xe9"))
	mkdir(t, filepath.Join(root, "real"))
	symlink(t, "/etc", filepath.Join(root, "etc"))
	symlink(t, filepath.Join(root, "loop"), filepath.Join(root, "loop"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	for i, tc := range []struct {
		path string
		want workerv1.FilesError_Code
	}{
		{filepath.Join(root, "missing"), workerv1.FilesError_CODE_NOT_FOUND},
		{filepath.Join(root, "file", "x"), workerv1.FilesError_CODE_NOT_FOUND},
		{filepath.Join(root, "file"), workerv1.FilesError_CODE_NOT_A_DIRECTORY},
		{"/", workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{"/etc", workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{filepath.Join(root, "etc"), workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{filepath.Join(root, "loop"), workerv1.FilesError_CODE_OUTSIDE_ROOT}, // a symlink loop
		{filepath.Join(root, "real", "..", ".."), workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{"relative", workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{filepath.Join(root, "caf\xe9"), workerv1.FilesError_CODE_INVALID_NAME},
	} {
		_, _, ferr := ask(t, s, p, listMsg(fmt.Sprintf("req_%d", i), tc.path))
		if ferr.GetCode() != tc.want {
			t.Errorf("list %q = %v, want %v", tc.path, ferr, tc.want)
		}
		if strings.Contains(ferr.GetDetail(), root) {
			t.Errorf("list %q: detail %q names a path", tc.path, ferr.GetDetail())
		}
	}
}

func TestListPermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	root, workspace := testTree(t)
	locked := filepath.Join(root, "locked")
	mkdir(t, filepath.Join(locked, "inner"))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	for i, path := range []string{locked, filepath.Join(locked, "inner")} {
		if _, _, ferr := ask(t, s, p, listMsg(fmt.Sprintf("req_%d", i), path)); ferr.GetCode() != workerv1.FilesError_CODE_PERMISSION_DENIED {
			t.Errorf("list %q = %v, want CODE_PERMISSION_DENIED", path, ferr)
		}
	}
}

// A folder with more than MaxEntries entries is cut after sorting, read in
// batches whose survivors are cut as they go: the entries kept are the
// first of the whole folder, not of the first batch.
func TestListTruncatesAfterSorting(t *testing.T) {
	root, workspace := testTree(t)
	dir := filepath.Join(root, "big")
	var all []string
	for i := range 2600 { // more than two batches
		name := fmt.Sprintf("f%04d", (i*7919)%2600) // created out of order
		write(t, filepath.Join(dir, name), nil)
		all = append(all, name)
	}
	mkdir(t, filepath.Join(dir, "zz-folder")) // a folder still comes first
	slices.Sort(all)
	s, p := newService(t, Config{Roots: roots(t, root, workspace), MaxEntries: 10})
	l, _, ferr := ask(t, s, p, listMsg("req_1", dir))
	if ferr != nil {
		t.Fatal(ferr)
	}
	var names []string
	for _, e := range l.GetEntries() {
		names = append(names, e.GetName())
	}
	want := append([]string{"zz-folder"}, all[:9]...)
	if !l.GetTruncated() || !slices.Equal(names, want) {
		t.Fatalf("truncated %v, names %v; want true, %v", l.GetTruncated(), names, want)
	}

	s2, p2 := newService(t, Config{Roots: roots(t, root, workspace), MaxEntries: 2601})
	if l, _, _ := ask(t, s2, p2, listMsg("req_2", dir)); l.GetTruncated() || len(l.GetEntries()) != 2601 {
		t.Fatalf("at the cap: truncated %v with %d entries; want false, 2601", l.GetTruncated(), len(l.GetEntries()))
	}
}

// The default cap holds a full listing of long names in several parts, each
// within the frame budget (checked by checkParts).
func TestListOfLongNamesComesInParts(t *testing.T) {
	root, workspace := testTree(t)
	dir := filepath.Join(root, strings.Repeat("d", 200))
	for i := range MaxEntries + 5 {
		write(t, filepath.Join(dir, fmt.Sprintf("%05d-%s", i, strings.Repeat("n", 240))), nil)
	}
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	s.Handle(listMsg("req_1", dir))
	rs := p.wait(t, "req_1")
	l, _, ferr := checkParts(t, rs)
	if ferr != nil {
		t.Fatal(ferr)
	}
	if len(rs) < 10 || len(l.GetEntries()) != MaxEntries || !l.GetTruncated() {
		t.Fatalf("%d parts, %d entries, truncated %v; want many parts, %d entries, truncated", len(rs), len(l.GetEntries()), l.GetTruncated(), MaxEntries)
	}
	for i, e := range l.GetEntries() {
		if !strings.HasPrefix(e.GetName(), fmt.Sprintf("%05d-", i)) {
			t.Fatalf("entry %d is %q: parts out of order", i, e.GetName())
		}
	}
}

// An entry's time is its own, or its target's when a link is followed.
func TestListTimes(t *testing.T) {
	root, workspace := testTree(t)
	f := filepath.Join(root, "f")
	write(t, f, nil)
	when := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(f, when, when); err != nil {
		t.Fatal(err)
	}
	symlink(t, f, filepath.Join(root, "l"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	l, _, _ := ask(t, s, p, listMsg("req_1", root))
	for _, name := range []string{"f", "l"} {
		if got := entryByName(l, name).GetModifiedUnixMs(); got != when.UnixMilli() {
			t.Errorf("%s modified = %d, want %d", name, got, when.UnixMilli())
		}
	}
}

// A symlink or a file swapped in for a folder after its path was resolved
// is refused: the open is O_DIRECTORY|O_NOFOLLOW.
func TestListRefusesWhatIsSwappedInAfterResolving(t *testing.T) {
	root, workspace := testTree(t)
	elsewhere := filepath.Join(filepath.Dir(root), "elsewhere")
	write(t, filepath.Join(elsewhere, "secret"), []byte("s"))
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	for i, tc := range []struct {
		swap func(path string) error
		want workerv1.FilesError_Code
	}{
		{func(path string) error { return os.Symlink(elsewhere, path) }, workerv1.FilesError_CODE_OUTSIDE_ROOT},
		{func(path string) error { return os.WriteFile(path, nil, 0o644) }, workerv1.FilesError_CODE_NOT_A_DIRECTORY},
		{func(path string) error { return syscall.Mkfifo(path, 0o644) }, workerv1.FilesError_CODE_NOT_A_DIRECTORY},
	} {
		d := filepath.Join(root, fmt.Sprintf("d%d", i))
		mkdir(t, d)
		s.openHook = func(path string) {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			if err := tc.swap(path); err != nil {
				t.Error(err)
			}
		}
		l, _, ferr := ask(t, s, p, listMsg(fmt.Sprintf("req_%d", i), d))
		if ferr.GetCode() != tc.want || l != nil {
			t.Errorf("swap %d: %v, want %v", i, ferr, tc.want)
		}
	}
}

// A symlink swapped in for a folder after its path was resolved, before
// the first lstat, is refused as outside the root, as the open would
// refuse it.
func TestListRefusesASymlinkSwappedInBeforeTheLstat(t *testing.T) {
	root, workspace := testTree(t)
	elsewhere := filepath.Join(filepath.Dir(root), "elsewhere")
	mkdir(t, elsewhere)
	d := filepath.Join(root, "d")
	mkdir(t, d)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	s.resolvedHook = func(path string) {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(elsewhere, path); err != nil {
			t.Error(err)
		}
	}
	l, _, ferr := ask(t, s, p, listMsg("req_1", d))
	if ferr.GetCode() != workerv1.FilesError_CODE_OUTSIDE_ROOT || l != nil {
		t.Fatalf("%v, want CODE_OUTSIDE_ROOT", ferr)
	}
}
