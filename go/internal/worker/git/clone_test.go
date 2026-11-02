package git_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
)

// The run user's path, with one user: the branch is made at the base, the
// seed holds it alone, a clone of the seed commits, and the commit comes
// back on the branch.
func TestSeedAndFetchBackCarryOnlyTheRunsBranch(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "branch", "other")
	gittest.Run(t, repo, "tag", "v1")
	branch := git.BranchName("exec_01abc")

	got, err := git.CreateBranch(ctx, repo, branch, "main")
	if err != nil || got != base {
		t.Fatalf("CreateBranch = %q, %v; want %s", got, err, base)
	}
	if _, err := git.CreateBranch(ctx, repo, branch, "main"); err == nil {
		t.Fatal("an existing branch was created again")
	}

	run := t.TempDir()
	seed := filepath.Join(run, "seed.git")
	if err := git.Seed(ctx, repo, branch, seed); err != nil {
		t.Fatal(err)
	}
	if err := git.Seed(ctx, repo, branch, seed); err == nil {
		t.Fatal("seeded over an existing folder")
	}
	if refs := gittest.Run(t, seed, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/"+branch {
		t.Fatalf("seed refs = %q, want only the run's branch", refs)
	}

	clone := filepath.Join(run, "repo")
	gittest.Run(t, run, "clone", "-q", "--no-local", seed, clone)
	if err := os.WriteFile(filepath.Join(clone, "work.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, clone, "add", "work.txt")
	gittest.Run(t, clone, "commit", "-q", "-m", "work")
	head := gittest.Run(t, clone, "rev-parse", "HEAD")
	// What the agent may leave in its clone runs as whoever runs git
	// there; the fetch does not run git there, only upload-pack.
	marker := filepath.Join(t.TempDir(), "fired")
	gittest.Run(t, clone, "config", "core.fsmonitor", "touch "+marker)

	got, err = git.FetchBack(ctx, repo, clone, branch, "git upload-pack")
	if err != nil || got != head {
		t.Fatalf("FetchBack = %q, %v; want %s", got, err, head)
	}
	if b := gittest.Run(t, repo, "rev-parse", branch); b != head {
		t.Fatalf("branch = %s, want %s", b, head)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the clone's core.fsmonitor ran")
	}
}

func TestFetchBackFailsWithoutTheBranch(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	clone := filepath.Join(t.TempDir(), "repo")
	gittest.Run(t, filepath.Dir(clone), "clone", "-q", "--no-local", repo, clone)
	if _, err := git.FetchBack(ctx, repo, clone, git.BranchName("exec_01abc"), "git upload-pack"); err == nil ||
		!strings.Contains(err.Error(), "fetch the run's branch back") {
		t.Fatalf("FetchBack = %v", err)
	}
}

func TestCreateBranchRefusesBadRefs(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	for _, base := range []string{"", "-x", "nope"} {
		if _, err := git.CreateBranch(ctx, repo, "ro/exec_1", base); err == nil {
			t.Fatalf("CreateBranch(base %q) passed", base)
		}
	}
	if _, err := git.CreateBranch(ctx, repo, "-bad", "main"); err == nil {
		t.Fatal("CreateBranch(-bad) passed")
	}
}
