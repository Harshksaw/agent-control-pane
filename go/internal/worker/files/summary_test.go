package files

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A summary of a repository with an upstream, changes of every kind and a
// commit: the counts and the last commit as git has them (D-046).
func TestSummaryOfARepository(t *testing.T) {
	root, workspace := testTree(t)
	origin := filepath.Join(root, "origin")
	newRepo(t, origin, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	repo := filepath.Join(root, "repo")
	gitCmd(t, root, "clone", "-q", origin, repo)
	write(t, filepath.Join(repo, "c.txt"), []byte("c\n"))
	gitCmd(t, repo, "add", "c.txt")
	gitCmd(t, repo, "commit", "-q", "-m", "add c, with a subject "+strings.Repeat("é", 150))
	gitCmd(t, origin, "commit", "-q", "--allow-empty", "-m", "upstream moves")
	gitCmd(t, repo, "fetch", "-q")
	write(t, filepath.Join(repo, "a.txt"), []byte("changed\n"))  // modified
	write(t, filepath.Join(repo, "new", "x.txt"), []byte("x\n")) // an untracked folder
	write(t, filepath.Join(repo, "new", "y.txt"), []byte("y\n")) // ...counted once
	gitCmd(t, repo, "mv", "b.txt", "b2.txt")                     // renamed
	s, _ := newService(t, Config{Roots: roots(t, root, workspace)})

	sum, ok := s.Summary(context.Background(), repo)
	if !ok || sum.Unavailable {
		t.Fatalf("Summary = %+v, %v", sum, ok)
	}
	if sum.Branch != "main" || !sum.HasUpstream || sum.Ahead != 1 || sum.Behind != 1 || sum.Changes != 3 {
		t.Fatalf("Summary = %+v", sum)
	}
	head := strings.TrimSpace(gitCmd(t, repo, "rev-parse", "--short=7", "HEAD"))
	c := sum.LastCommit
	if c == nil || c.Hash != head || len(c.Subject) > maxSubject || !strings.HasPrefix(c.Subject, "add c, with a subject é") ||
		time.Since(c.Time) > time.Minute || time.Since(c.Time) < -time.Minute {
		t.Fatalf("LastCommit = %+v, want %s", c, head)
	}
	if strings.ContainsRune(c.Subject, '�') {
		t.Fatalf("the cut split a character: %q", c.Subject)
	}
}

func TestSummaryBeforeTheFirstCommit(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "empty")
	mkdir(t, repo)
	gitCmd(t, repo, "init", "-q")
	write(t, filepath.Join(repo, "a.txt"), []byte("a\n"))
	s, _ := newService(t, Config{Roots: roots(t, root, workspace)})
	sum, ok := s.Summary(context.Background(), repo)
	if !ok || sum.Unavailable || sum.LastCommit != nil || sum.Changes != 1 || sum.Branch != "main" && sum.Branch != "master" {
		t.Fatalf("Summary = %+v, %v", sum, ok)
	}
}

// Only a repository's top level has a summary: not a folder in none, and
// not a folder inside one.
func TestSummaryIsForATopLevelOnly(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"sub/a.txt": "a\n"})
	plain := filepath.Join(root, "plain")
	mkdir(t, plain)
	s, _ := newService(t, Config{Roots: roots(t, root, workspace)})
	for _, dir := range []string{plain, filepath.Join(repo, "sub")} {
		if sum, ok := s.Summary(context.Background(), dir); ok {
			t.Errorf("%s: Summary = %+v, want none", dir, sum)
		}
	}
}

// The file browser's rules hold: no git under the runs folder, and none in
// a repository someone else could configure.
func TestSummaryRunsGitOnlyWhereTheFileBrowserWould(t *testing.T) {
	root, workspace := testTree(t)
	runs := filepath.Join(root, "runs")
	clone := filepath.Join(runs, "exec_1", "repo")
	newRepo(t, clone, map[string]string{"a": "a\n"})
	shared := filepath.Join(root, "shared")
	newRepo(t, shared, map[string]string{"a": "a\n"})
	if err := os.Chmod(filepath.Join(shared, ".git", "config"), 0o666); err != nil {
		t.Fatal(err)
	}
	git, calls := gitLogger(t)
	s, _ := newService(t, Config{Roots: roots(t, root, workspace), Git: git, RunsDir: runs})

	if sum, ok := s.Summary(context.Background(), clone); !ok || !sum.Unavailable {
		t.Fatalf("under the runs folder: %+v, %v", sum, ok)
	}
	if c := calls(); len(c) != 0 {
		t.Fatalf("git ran under the runs folder: %v", c)
	}
	if sum, ok := s.Summary(context.Background(), shared); !ok || !sum.Unavailable {
		t.Fatalf("a config others may write: %+v, %v", sum, ok)
	}
	onlyRevParse(t, calls())
}
