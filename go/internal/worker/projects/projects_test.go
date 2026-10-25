package projects_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
)

// tree makes root/{a/.git, a/x, b/c/.git, b/c/d, .hidden/e, b/node_modules/f}
// and a workspace outside root. Paths are resolved, since TempDir may sit
// behind a symlink (macOS).
func tree(t *testing.T) (root, workspace string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(base, "root")
	workspace = filepath.Join(base, "workspace")
	for _, d := range []string{"a/.git", "a/x", "b/c/.git", "b/c/d", ".hidden/e", "b/node_modules/f"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, workspace
}

func TestResolve(t *testing.T) {
	root, workspace := tree(t)
	r, err := projects.New(root, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		in, want string
	}{
		{root, root},
		{filepath.Join(root, "a"), filepath.Join(root, "a")},
		{filepath.Join(root, "a") + "/../b/c/", filepath.Join(root, "b", "c")},
		{filepath.Join(root, "link"), filepath.Join(root, "a")}, // resolved
		{workspace, workspace}, // outside root, but the workspace
	} {
		got, err := r.Resolve(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("Resolve(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{
		"", "relative/path", "/", "/etc",
		filepath.Join(root, "missing"),
		filepath.Join(root, "file"),
		filepath.Join(root, "escape"), // a link out of the root
		filepath.Join(root, "a") + "\n",
		filepath.Dir(root), // the root's parent
	} {
		if got, err := r.Resolve(bad); !errors.Is(err, projects.ErrBadDirectory) {
			t.Errorf("Resolve(%q) = %q, %v; want ErrBadDirectory", bad, got, err)
		}
	}
}

func TestResolveExpandsHome(t *testing.T) {
	root, _ := tree(t)
	t.Setenv("HOME", root)
	r, err := projects.New(root, "")
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"~": root, "~/a": filepath.Join(root, "a"), "~/b/c": filepath.Join(root, "b", "c")} {
		if got, err := r.Resolve(in); err != nil || got != want {
			t.Errorf("Resolve(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := r.Resolve("~other/a"); !errors.Is(err, projects.ErrBadDirectory) {
		t.Errorf("Resolve(~other/a) = %v; want ErrBadDirectory", err)
	}
}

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
		{j("loop"), projects.ErrNotFound},
		{j("file") + "/x", projects.ErrNotFound}, // a file is not a folder
		{"/", projects.ErrOutsideRoot},
		{"/etc", projects.ErrOutsideRoot},
		{j("escape"), projects.ErrOutsideRoot}, // a link out of the root
		{filepath.Dir(root), projects.ErrOutsideRoot},
		{j("caf\xe9"), projects.ErrInvalidName},
		{j("tab\tname"), projects.ErrInvalidName}, // a control character
		{j("badlink"), projects.ErrInvalidName}, // resolves to a name that is not UTF-8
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

func TestNewRefusesAMissingRoot(t *testing.T) {
	if _, err := projects.New(filepath.Join(t.TempDir(), "missing"), ""); !errors.Is(err, projects.ErrBadDirectory) {
		t.Fatalf("New with a missing root = %v; want ErrBadDirectory", err)
	}
}

func TestOverlaps(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"/h/p", "/h/p", true},
		{"/h/p", "/h/p/sub", true},
		{"/h/p/sub", "/h/p", true},
		{"/h", "/h/p/sub", true},
		{"/h/p", "/h/q", false},
		{"/h/p", "/h/p2", false}, // a prefix of the name is not a parent
		{"/h/..p", "/h/p", false},
	} {
		if got := projects.Overlaps(tc.a, tc.b); got != tc.want {
			t.Errorf("Overlaps(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestList(t *testing.T) {
	root, workspace := tree(t)
	if err := os.Symlink(filepath.Join(root, "b"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	r, err := projects.New(root, workspace)
	if err != nil {
		t.Fatal(err)
	}
	list, truncated := r.List()
	if truncated {
		t.Fatal("truncated with a handful of folders")
	}
	j := func(p string) string { return filepath.Join(root, p) }
	want := []projects.Project{
		{Path: workspace},
		{Path: j("a"), Git: true},
		{Path: j("b/c"), Git: true},
		{Path: j("b")},
	}
	// a/x is inside a repository, b/c/d below listDepth's repository, and
	// .hidden, node_modules and the symlink are skipped.
	if !slices.Equal(list, want) {
		t.Fatalf("List =\n%v\nwant\n%v", list, want)
	}
}

func TestListTruncates(t *testing.T) {
	root, _ := tree(t)
	for i := range projects.MaxListed + 5 {
		if err := os.MkdirAll(filepath.Join(root, "many", fmt.Sprintf("d%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r, err := projects.New(root, "")
	if err != nil {
		t.Fatal(err)
	}
	list, truncated := r.List()
	if !truncated || len(list) != projects.MaxListed {
		t.Fatalf("List = %d folders, truncated %v; want %d and true", len(list), truncated, projects.MaxListed)
	}
}
