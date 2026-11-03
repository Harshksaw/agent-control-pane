package git_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
)

func TestAddWorktreeCreatesBranchAtBase(t *testing.T) {
	repo := gittest.NewRepo(t)
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	dir := filepath.Join(t.TempDir(), "wt")
	branch := git.BranchName("exec_01abc")

	wt, err := git.AddWorktree(context.Background(), repo, dir, branch, "main")
	if err != nil {
		t.Fatal(err)
	}
	if wt.BaseCommit != base || wt.Branch != "ro/exec_01abc" || wt.Dir != dir {
		t.Fatalf("worktree = %+v, want base %s", wt, base)
	}
	if got := gittest.Run(t, dir, "symbolic-ref", "HEAD"); got != "refs/heads/"+branch {
		t.Fatalf("HEAD = %s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal(err)
	}
}

func TestAddWorktreeReusesItsOwnWorktree(t *testing.T) {
	repo := gittest.NewRepo(t)
	dir := filepath.Join(t.TempDir(), "wt")
	branch := git.BranchName("exec_01abc")
	first, err := git.AddWorktree(context.Background(), repo, dir, branch, "main")
	if err != nil {
		t.Fatal(err)
	}
	// Partial work by the agent before the worker died.
	if err := os.WriteFile(filepath.Join(dir, "partial.txt"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, dir, "add", "partial.txt")
	gittest.Run(t, dir, "commit", "-q", "-m", "partial")

	again, err := git.AddWorktree(context.Background(), repo, dir, branch, "main")
	if err != nil {
		t.Fatal(err)
	}
	if again.BaseCommit != first.BaseCommit {
		t.Fatalf("base after reuse = %s, want %s", again.BaseCommit, first.BaseCommit)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "partial.txt")); err != nil || string(b) != "kept" {
		t.Fatalf("partial work lost: %q %v", b, err)
	}
}

func TestAddWorktreeRefusesForeignDirectoryAndBadRefs(t *testing.T) {
	repo := gittest.NewRepo(t)
	ctx := context.Background()

	occupied := filepath.Join(t.TempDir(), "occupied")
	if err := os.MkdirAll(occupied, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := git.AddWorktree(ctx, repo, occupied, "ro/x", "main"); err == nil {
		t.Fatal("reused a directory that is not this branch's worktree")
	}
	for _, base := range []string{"", "--orphan", "no-such-ref"} {
		if _, err := git.AddWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt"), "ro/y", base); err == nil {
			t.Fatalf("base %q accepted", base)
		}
	}
	if _, err := git.AddWorktree(ctx, t.TempDir(), filepath.Join(t.TempDir(), "wt"), "ro/z", "main"); err == nil {
		t.Fatal("accepted a directory that is not a repository")
	}
}

func TestAddWorktreeDoesNotRunHooks(t *testing.T) {
	repo := gittest.NewRepo(t)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := git.AddWorktree(context.Background(), repo, filepath.Join(t.TempDir(), "wt"), "ro/h", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("post-checkout hook ran")
	}
	// Sanity: the hook does run under plain git, so the test proves something.
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-q", "-b", "plain", filepath.Join(t.TempDir(), "plain"), "main")
	cmd.Env = gittest.Env()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("hook did not run under plain git either, so the test proves nothing: %v", err)
	}
}

// TreeHas looks at the base ref's committed tree, not the working tree: a
// directory only on disk, or only on another branch, is not there.
func TestTreeHasReadsTheBaseRef(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".codex", "config.toml"), []byte("x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mainCommit := gittest.Run(t, repo, "rev-parse", "main")
	if commit, got, err := git.TreeHas(ctx, repo, "main", []string{".codex", ".claude"}); err != nil || len(got) != 0 || commit != mainCommit {
		t.Fatalf("uncommitted .codex: %s %v, %v", commit, got, err)
	}
	gittest.Run(t, repo, "checkout", "-q", "-b", "with-codex")
	gittest.Run(t, repo, "add", ".codex")
	gittest.Run(t, repo, "commit", "-q", "-m", "codex config")
	if _, got, err := git.TreeHas(ctx, repo, "with-codex", []string{".codex", ".claude"}); err != nil || len(got) != 1 || got[0] != ".codex" {
		t.Fatalf("committed .codex: %v, %v", got, err)
	}
	if _, got, err := git.TreeHas(ctx, repo, "main", []string{".codex"}); err != nil || len(got) != 0 {
		t.Fatalf(".codex on another branch: %v, %v", got, err)
	}
	if _, _, err := git.TreeHas(ctx, repo, "nope", []string{".codex"}); err == nil {
		t.Fatal("an unknown base ref was read")
	}
}
