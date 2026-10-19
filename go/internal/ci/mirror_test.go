package ci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newOrigin makes a repository with main and a GitHub-style pull request
// ref, and returns its path and main's commit.
func newOrigin(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "a")
	gitIn(t, dir, "commit", "-q", "-m", "a")
	sha := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "update-ref", "refs/pull/7/head", sha)
	return dir, sha
}

func TestMirrorClonesThenFetchesPullRequestRefs(t *testing.T) {
	origin, first := newOrigin(t)
	m := Mirror{Dir: filepath.Join(t.TempDir(), "repo.git"), URL: origin, TokenFile: "/nonexistent"}
	ctx := context.Background()
	if err := m.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, m.Dir, "rev-parse", "refs/pull/7/head"); got != first {
		t.Errorf("pull ref = %s, want %s", got, first)
	}
	if got := gitIn(t, m.Dir, "config", "core.sharedRepository"); got != "group" {
		t.Errorf("core.sharedRepository = %q, want group (ro-ci-run reads the mirror)", got)
	}

	gitIn(t, origin, "commit", "-q", "--allow-empty", "-m", "b")
	second := gitIn(t, origin, "rev-parse", "HEAD")
	gitIn(t, origin, "update-ref", "refs/pull/8/head", second)
	if err := m.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, m.Dir, "rev-parse", "main"); got != second {
		t.Errorf("main after fetch = %s, want %s", got, second)
	}
	if got := gitIn(t, m.Dir, "rev-parse", "refs/pull/8/head"); got != second {
		t.Errorf("new pull ref = %s, want %s", got, second)
	}

	bad := Mirror{Dir: filepath.Join(t.TempDir(), "repo.git"), URL: filepath.Join(t.TempDir(), "missing")}
	if err := bad.Fetch(ctx); err == nil || !strings.Contains(err.Error(), "git clone") {
		t.Errorf("a missing origin = %v, want a git clone error", err)
	}
}

func TestMirrorGivesGitTheTokenFromItsFile(t *testing.T) {
	token := filepath.Join(t.TempDir(), "github token") // a space, to check the quoting
	if err := os.WriteFile(token, []byte("ghp_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := Mirror{TokenFile: token}.command(context.Background(), "", "credential", "fill")
	cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
	b, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	if !strings.Contains(out, "username=x-access-token\n") || !strings.Contains(out, "password=ghp_secret\n") {
		t.Errorf("credential fill = %q", out)
	}
}
