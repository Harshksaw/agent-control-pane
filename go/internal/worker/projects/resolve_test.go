package projects_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
)

// ResolvePath is Resolve without the directory requirement (D-047): files
// resolve, anything inside the workspace resolves, and each failure has its
// own error.
func TestResolvePath(t *testing.T) {
	root, workspace := tree(t)
	t.Setenv("HOME", root)
	r, err := projects.New(root, workspace)
	if err != nil {
		t.Fatal(err)
	}
	j := func(p string) string { return filepath.Join(root, p) }
	mustWrite(t, j("file"))
	mustWrite(t, j("tab\tname"))
	mustWrite(t, j("caf\xe9"))
	mustWrite(t, j("c1\u0085name")) // valid UTF-8, a C1 control character
	mustMkdir(t, root+"-sibling")   // shares the root's name as a prefix
	mustMkdir(t, filepath.Join(workspace, "sub"))
	for link, target := range map[string]string{
		"link":     j("a"),
		"filelink": j("file"),
		"escape":   "/",
		"dangling": j("missing"),
		"loop":     j("loop"),
		"badlink":  j("caf\xe9"),
		"wslink":   filepath.Join(workspace, "sub"),
	} {
		if err := os.Symlink(target, j(link)); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct{ in, want string }{
		{root, root},
		{j("a"), j("a")},
		{j("file"), j("file")}, // a file: Resolve refuses it
		{j("a") + "/../b/c/", j("b/c")},
		{j("link"), j("a")}, // resolved
		{j("filelink"), j("file")},
		{workspace, workspace},
		{filepath.Join(workspace, "sub"), filepath.Join(workspace, "sub")}, // inside the workspace
		{j("wslink"), filepath.Join(workspace, "sub")},
		{"~", root},
		{"~/a", j("a")},
	} {
		got, err := r.ResolvePath(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("ResolvePath(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		in   string
		want error
	}{
		{"", projects.ErrBadPath},
		{"relative/path", projects.ErrBadPath},
		{"~other/a", projects.ErrBadPath},
		{j("a") + "\x00", projects.ErrBadPath},
		{j("missing"), projects.ErrNotFound},
		{j("dangling"), projects.ErrNotFound},
		{j("loop"), projects.ErrOutsideRoot}, // a symlink loop (spec §4.2, "Opening")
		{j("loop") + "/x", projects.ErrOutsideRoot},
		{j("file") + "/x", projects.ErrNotFound}, // a file is not a folder
		{"/", projects.ErrOutsideRoot},
		{"/etc", projects.ErrOutsideRoot},
		{j("escape"), projects.ErrOutsideRoot}, // a link out of the root
		{filepath.Dir(root), projects.ErrOutsideRoot},
		{j("caf\xe9"), projects.ErrInvalidName},
		{j("tab\tname"), projects.ErrInvalidName}, // a control character
		{j("badlink"), projects.ErrInvalidName},   // resolves to a name that is not UTF-8
		{j("c1\u0085name"), projects.ErrInvalidName},
		{j("escape") + "/etc", projects.ErrOutsideRoot}, // below a link out of the root
		{j("a") + "/../../", projects.ErrOutsideRoot},   // ".." past the root
		{root + "-sibling", projects.ErrOutsideRoot},    // not inside, only a longer name
	} {
		if got, err := r.ResolvePath(tc.in); !errors.Is(err, tc.want) || got != "" {
			t.Errorf("ResolvePath(%q) = %q, %v; want %v", tc.in, got, err, tc.want)
		}
	}
}

func TestResolvePathReportsPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	root, _ := tree(t)
	r, err := projects.New(root, "")
	if err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(root, "locked")
	mustMkdir(t, locked)
	mustWrite(t, filepath.Join(locked, "x"))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if _, err := r.ResolvePath(filepath.Join(locked, "x")); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("ResolvePath in a folder the worker may not enter = %v; want fs.ErrPermission", err)
	}
}

// Parent goes up while the folder above is still inside the root or the
// workspace, and is empty at the top.
func TestParent(t *testing.T) {
	root, workspace := tree(t)
	j := func(p string) string { return filepath.Join(root, p) }
	outside, err := projects.New(root, workspace) // the workspace lies outside the root
	if err != nil {
		t.Fatal(err)
	}
	inside, err := projects.New(root, j("a")) // the workspace lies inside the root
	if err != nil {
		t.Fatal(err)
	}
	everything, err := projects.New("/", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		roots projects.Roots
		path  string
		want  string
	}{
		{"the root", outside, root, ""},
		{"a folder in the root", outside, j("a"), root},
		{"a folder two levels down", outside, j("b/c"), j("b")},
		{"the workspace outside the root", outside, workspace, ""},
		{"a folder in that workspace", outside, filepath.Join(workspace, "sub"), workspace},
		{"the workspace inside the root", inside, j("a"), root},
		{"the root inside the workspace", projectsWith(t, j("a"), root), j("a"), root},
		{"the file system root", everything, "/", ""},
	} {
		if got := tc.roots.Parent(tc.path); got != tc.want {
			t.Errorf("%s: Parent(%q) = %q, want %q", tc.name, tc.path, got, tc.want)
		}
	}
}

// projectsWith returns Roots for root and workspace, failing the test on an
// error.
func projectsWith(t *testing.T, root, workspace string) projects.Roots {
	t.Helper()
	r, err := projects.New(root, workspace)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mustWrite(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}
