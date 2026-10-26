package projects_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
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

// notUTF8 is "café" in Latin-1: a valid Linux file name, but not UTF-8.
const notUTF8 = "caf\xe9"

// A folder name that is not UTF-8 would fail the whole ProjectsReport frame,
// and with it the worker's connection, on every connect.
func TestListSkipsNamesThatAreNotUTF8(t *testing.T) {
	root, workspace := tree(t)
	if err := os.Mkdir(filepath.Join(root, notUTF8), 0o755); err != nil {
		t.Skipf("this file system refuses a name that is not UTF-8: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "b", notUTF8), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := projects.New(root, workspace)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := r.List()
	report := &workerv1.ProjectsReport{Root: r.Root()}
	for _, p := range list {
		report.Projects = append(report.Projects, &workerv1.ProjectsReport_Project{Path: p.Path, Git: p.Git})
	}
	if _, err := proto.Marshal(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ProjectsReport{ProjectsReport: report}}); err != nil {
		t.Fatalf("the project list cannot be sent: %v", err)
	}
	if len(list) != 4 {
		t.Fatalf("List = %v; want the four folders of TestList, nothing else", list)
	}
}

func TestResolveRefusesATargetThatIsNotUTF8(t *testing.T) {
	root, workspace := tree(t)
	target := filepath.Join(root, notUTF8)
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Skipf("this file system refuses a name that is not UTF-8: %v", err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	r, err := projects.New(root, workspace)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Resolve(link)
	if !errors.Is(err, projects.ErrBadDirectory) {
		t.Fatalf("Resolve(link to %q) = %v; want ErrBadDirectory", notUTF8, err)
	}
	// The error becomes a refusal's detail, another protobuf string.
	refused := &workerv1.SessionCommandRefused{Reason: workerv1.SessionCommandRefused_REASON_BAD_DIRECTORY, Detail: err.Error()}
	if _, err := proto.Marshal(refused); err != nil {
		t.Fatalf("the refusal cannot be sent: %v", err)
	}
}

func TestNewRefusesARootThatIsNotUTF8(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, notUTF8)
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Skipf("this file system refuses a name that is not UTF-8: %v", err)
	}
	if _, err := projects.New(root, ""); !errors.Is(err, projects.ErrBadDirectory) {
		t.Fatalf("New(%q) = %v; want ErrBadDirectory", root, err)
	}
}
