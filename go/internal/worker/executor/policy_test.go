//go:build unix

package executor_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
)

// TestClassifyFollowsSymlinks: the worktree check is made on where a path
// leads on this host, not on how it is written (review of #43, A2).
func TestClassifyFollowsSymlinks(t *testing.T) {
	base := t.TempDir()
	wt := filepath.Join(base, "worktree")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{filepath.Join(wt, "src", "sub"), filepath.Join(outside, "deep")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(wt, "src", "main.go"), filepath.Join(outside, "secret")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(wt, name)); err != nil {
			t.Fatal(err)
		}
	}
	// As a repository can commit them.
	link(outside, "out")                                  // a directory outside
	link(filepath.Join(outside, "secret"), "secret")      // a file outside
	link("src", "inner")                                  // a directory inside, relative
	link(filepath.Join(wt, "src", "main.go"), "main.go")  // a file inside
	link(filepath.Join(outside, "new-file"), "dangling")  // a file not created yet, outside
	link("../outside/deep", "rel-out")                    // relative, leading out
	link("loop-b", "loop-a")                              // a loop
	link("loop-a", "loop-b")                              //
	link(filepath.Join(wt, "src"), "src-link")            // inside, then `..` from there
	link(filepath.Join(outside, "deep"), "deep-link")     // outside, then `..` back "in" as written
	link(filepath.Join(base, "worktree", "src"), "alias") // inside through an absolute path
	link(filepath.Join(wt, "src", "sub"), "sub-link")     // inside, two levels down

	A, D, H := approval.VerdictAllow, approval.VerdictDeny, approval.VerdictAsk
	cases := map[string]struct {
		kind    approval.ToolKind
		path    string
		ro, ask approval.Verdict
	}{
		"edit inside":                      {approval.KindEdit, "src/main.go", D, A},
		"edit a new file inside":           {approval.KindEdit, "src/new/dir/file.go", D, A},
		"edit through a dir link inside":   {approval.KindEdit, "inner/main.go", D, A},
		"edit a file link inside":          {approval.KindEdit, "main.go", D, A},
		"edit through an absolute alias":   {approval.KindEdit, filepath.Join(wt, "alias", "x.go"), D, A},
		"edit through a dir link outside":  {approval.KindEdit, "out/secret", D, H},
		"edit a new file via link outside": {approval.KindEdit, "out/new.txt", D, H},
		"edit a file link outside":         {approval.KindEdit, "secret", D, H},
		"edit a dangling link outside":     {approval.KindEdit, "dangling", D, H},
		"edit through a relative link out": {approval.KindEdit, "rel-out/x", D, H},
		"edit through a loop":              {approval.KindEdit, "loop-a/x", D, H},
		"edit `..` after a link inside":    {approval.KindEdit, "src-link/../src/main.go", D, A},
		"edit `..` after a link outside":   {approval.KindEdit, "deep-link/../worktree/src/main.go", D, H},
		"edit `..` past a missing dir":     {approval.KindEdit, "src/missing/../main.go", D, H},
		// Inside as the kernel walks it, outside once an adapter cleans it.
		"edit `..` out, cleaned first":      {approval.KindEdit, "sub-link/../../outside/secret", D, H},
		"edit `..` out, written":            {approval.KindEdit, "../outside/secret", D, H},
		"read through a dir link outside":   {approval.KindRead, "out/secret", H, H},
		"read inside":                       {approval.KindRead, "src/main.go", A, A},
		"search through a dir link outside": {approval.KindSearch, filepath.Join(wt, "out"), H, H},
		"search inside":                     {approval.KindSearch, wt, A, A},
		// Joined to the worktree, these would be new files inside it; a tool
		// that expands them writes outside.
		"edit under ~":         {approval.KindEdit, "~/.bashrc", D, H},
		"edit through $HOME":   {approval.KindEdit, "$HOME/.ssh/authorized_keys", D, H},
		"edit past PATH_MAX":   {approval.KindEdit, strings.Repeat("src/", 1100) + "x.go", D, H},
		"edit a long new file": {approval.KindEdit, strings.Repeat("d/", 1000) + "x.go", D, A},
	}
	for name, c := range cases {
		call := approval.ToolCall{Kind: c.kind, Paths: []string{c.path}}
		for _, p := range []struct {
			name approval.PolicyName
			want approval.Verdict
		}{{approval.PolicyReadOnly, c.ro}, {approval.PolicyAsk, c.ask}} {
			if got := executor.Classify(approval.Policy{Name: p.name, Worktree: wt}, call); got != p.want {
				t.Errorf("%s under %s: got %s, want %s", name, p.name, got, p.want)
			}
		}
		// Trusted allows what it is asked about, resolvable or not.
		if got := executor.Classify(approval.Policy{Name: approval.PolicyTrusted, Worktree: wt}, call); got != A {
			t.Errorf("%s under trusted: got %s", name, got)
		}
	}
}

// TestClassifyResolvesTheWorktree: a worktree reached through a symlink
// (e.g. a state directory under a linked home) still holds its own paths,
// and a worktree that cannot be resolved holds none.
func TestClassifyResolvesTheWorktree(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real", "worktree")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "real"), filepath.Join(base, "linked")); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(base, "linked", "worktree")
	edit := func(paths ...string) approval.ToolCall {
		return approval.ToolCall{Kind: approval.KindEdit, Paths: paths}
	}
	ask := approval.Policy{Name: approval.PolicyAsk, Worktree: linked}
	for _, path := range []string{"a.go", filepath.Join(linked, "a.go"), filepath.Join(real, "a.go")} {
		if got := executor.Classify(ask, edit(path)); got != approval.VerdictAllow {
			t.Errorf("worktree through a link, edit %s: got %s, want allow", path, got)
		}
	}
	gone := approval.Policy{Name: approval.PolicyAsk, Worktree: filepath.Join(base, "missing")}
	if got := executor.Classify(gone, edit("a.go")); got != approval.VerdictAsk {
		t.Errorf("missing worktree: got %s, want ask", got)
	}
	// Path-less calls stay path-less: they go to a human (D-042).
	if got := executor.Classify(ask, approval.ToolCall{Kind: approval.KindSearch}); got != approval.VerdictAsk {
		t.Errorf("path-less search: got %s, want ask", got)
	}
}
