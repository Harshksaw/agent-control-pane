package files

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

const (
	cleanState = workerv1.DirectoryListing_GIT_STATE_UNSPECIFIED
	modified   = workerv1.DirectoryListing_GIT_STATE_MODIFIED
	added      = workerv1.DirectoryListing_GIT_STATE_ADDED
	untracked  = workerv1.DirectoryListing_GIT_STATE_UNTRACKED
	renamedS   = workerv1.DirectoryListing_GIT_STATE_RENAMED
	conflicted = workerv1.DirectoryListing_GIT_STATE_CONFLICTED
)

// gitTry runs git for a test's setup and ignores its exit status (a merge
// that conflicts).
func gitTry(dir string, args ...string) {
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	_ = cmd.Run()
}

// newRepo makes a repository at dir with one commit holding files.
func newRepo(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	mkdir(t, dir)
	gitCmd(t, dir, "init", "-q")
	for name, data := range files {
		write(t, filepath.Join(dir, name), []byte(data))
	}
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-q", "-m", "first")
}

// A repository in every state a badge shows: each entry gets its own
// path's state, a folder gets changed_inside for any change below it,
// deletions included, and ignore rules set ignored.
func TestGitBadges(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{
		"mod.txt": "a\n", "del.txt": "d\n", "ren-old.txt": "same content for the rename\n",
		"conflict.txt": "base\n", "keep.txt": "k\n", ".gitignore": "*.log\nbuild/\n",
		"sub/inner.txt": "i\n", "sub/deep/x.txt": "x\n", "gone/only.txt": "o\n", "tracked.log": "t\n",
	})
	gitCmd(t, repo, "add", "-f", "tracked.log") // ignored by name, but tracked
	gitCmd(t, repo, "commit", "-q", "-m", "tracked.log")
	gitCmd(t, repo, "checkout", "-q", "-b", "other")
	write(t, filepath.Join(repo, "conflict.txt"), []byte("other\n"))
	gitCmd(t, repo, "commit", "-q", "-am", "other")
	gitCmd(t, repo, "checkout", "-q", "main")
	write(t, filepath.Join(repo, "conflict.txt"), []byte("main\n"))
	gitCmd(t, repo, "commit", "-q", "-am", "main")
	gitTry(repo, "merge", "-q", "other")

	write(t, filepath.Join(repo, "mod.txt"), []byte("b\n"))
	write(t, filepath.Join(repo, "added.txt"), []byte("new\n"))
	gitCmd(t, repo, "add", "added.txt")
	write(t, filepath.Join(repo, "untracked.txt"), nil)
	write(t, filepath.Join(repo, "caf\xe9"), nil)
	gitCmd(t, repo, "mv", "ren-old.txt", "ren-new.txt")
	if err := os.Remove(filepath.Join(repo, "del.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(repo, "gone")); err != nil {
		t.Fatal(err)
	}
	mkdir(t, filepath.Join(repo, "gone")) // empty now: its only file was deleted
	write(t, filepath.Join(repo, "sub/deep/x.txt"), []byte("y\n"))
	write(t, filepath.Join(repo, "newdir/f"), nil)
	write(t, filepath.Join(repo, "build/out.o"), nil)
	write(t, filepath.Join(repo, "app.log"), nil)
	write(t, filepath.Join(repo, "tracked.log"), []byte("changed\n"))

	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
	if ferr != nil {
		t.Fatal(ferr)
	}
	g := l.GetGit()
	head := strings.TrimSpace(gitCmd(t, repo, "rev-parse", "--short=7", "HEAD"))
	if g.GetRepoRoot() != repo || g.GetBranch() != "main" || g.GetHead() != head || g.GetUnavailable() || g.GetHasUpstream() || g.GetAhead() != 0 || g.GetBehind() != 0 {
		t.Fatalf("git = %v; want root %s, branch main, head %s, no upstream", g, repo, head)
	}
	if entryByName(l, ".git") != nil {
		t.Fatal(".git is listed")
	}
	type exp struct {
		state                  workerv1.DirectoryListing_GitState
		ignored, changedInside bool
	}
	for name, w := range map[string]exp{
		"mod.txt":       {state: modified},
		"added.txt":     {state: added},
		"untracked.txt": {state: untracked},
		"caf�":          {state: untracked}, // matched as bytes, sent cleaned
		"ren-new.txt":   {state: renamedS},
		"conflict.txt":  {state: conflicted},
		"keep.txt":      {},
		".gitignore":    {},
		"tracked.log":   {state: modified}, // tracked: never called ignored
		"app.log":       {ignored: true},
		"build":         {ignored: true},
		"sub":           {changedInside: true},
		"gone":          {changedInside: true}, // a deletion below
		"newdir":        {changedInside: true},
	} {
		e := entryByName(l, name)
		if e == nil {
			t.Fatalf("no entry %q", name)
		}
		if e.GetGit() != w.state || e.GetIgnored() != w.ignored || e.GetChangedInside() != w.changedInside {
			t.Errorf("%q = git %v ignored %v changed_inside %v; want %+v", name, e.GetGit(), e.GetIgnored(), e.GetChangedInside(), w)
		}
	}
	if !entryByName(l, "caf�").GetInvalidName() {
		t.Error("caf\\xe9 is not flagged invalid_name")
	}

	// A folder below the root: paths are matched relative to it.
	l, _, _ = ask(t, s, p, listMsg("req_2", filepath.Join(repo, "sub")))
	if l.GetGit().GetRepoRoot() != repo || l.GetGit().GetBranch() != "main" {
		t.Fatalf("git in sub = %v", l.GetGit())
	}
	if e := entryByName(l, "deep"); !e.GetChangedInside() || e.GetGit() != cleanState {
		t.Errorf("sub/deep = %v, want changed_inside", e)
	}
	if e := entryByName(l, "inner.txt"); e.GetGit() != cleanState || e.GetChangedInside() {
		t.Errorf("sub/inner.txt = %v, want clean", e)
	}
	l, _, _ = ask(t, s, p, listMsg("req_3", filepath.Join(repo, "sub", "deep")))
	if e := entryByName(l, "x.txt"); e.GetGit() != modified {
		t.Errorf("sub/deep/x.txt = %v, want modified", e)
	}
}

// has_upstream tells "in sync" from "no upstream", with ahead and behind.
func TestGitUpstreamAheadBehind(t *testing.T) {
	root, workspace := testTree(t)
	remote := filepath.Join(filepath.Dir(root), "remote.git")
	gitCmd(t, filepath.Dir(root), "init", "-q", "--bare", remote)
	repo, other := filepath.Join(root, "repo"), filepath.Join(filepath.Dir(root), "other")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	gitCmd(t, repo, "remote", "add", "origin", remote)
	gitCmd(t, repo, "push", "-q", "-u", "origin", "main")
	gitCmd(t, filepath.Dir(root), "clone", "-q", remote, other)

	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	l, _, _ := ask(t, s, p, listMsg("req_1", repo))
	if g := l.GetGit(); !g.GetHasUpstream() || g.GetAhead() != 0 || g.GetBehind() != 0 {
		t.Fatalf("in sync: git = %v", g)
	}

	write(t, filepath.Join(other, "b"), []byte("b\n"))
	gitCmd(t, other, "add", "b")
	gitCmd(t, other, "commit", "-q", "-m", "theirs")
	gitCmd(t, other, "push", "-q", "origin", "HEAD:main")
	gitCmd(t, repo, "fetch", "-q")
	write(t, filepath.Join(repo, "c"), []byte("c\n"))
	gitCmd(t, repo, "add", "c")
	gitCmd(t, repo, "commit", "-q", "-m", "ours")
	gitCmd(t, repo, "commit", "-q", "--allow-empty", "-m", "ours again")
	l, _, _ = ask(t, s, p, listMsg("req_2", repo))
	if g := l.GetGit(); !g.GetHasUpstream() || g.GetAhead() != 2 || g.GetBehind() != 1 {
		t.Fatalf("2 ahead, 1 behind: git = %v", g)
	}

	gitCmd(t, repo, "checkout", "-q", "--detach")
	l, _, _ = ask(t, s, p, listMsg("req_3", repo))
	if g := l.GetGit(); g.GetBranch() != "" || g.GetHead() == "" || g.GetHasUpstream() {
		t.Fatalf("detached: git = %v", g)
	}
}

// A repository before its first commit has a branch and no head.
func TestGitBeforeTheFirstCommit(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	mkdir(t, repo)
	gitCmd(t, repo, "init", "-q")
	write(t, filepath.Join(repo, "f"), nil)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	l, _, _ := ask(t, s, p, listMsg("req_1", repo))
	if g := l.GetGit(); g.GetBranch() != "main" || g.GetHead() != "" || g.GetUnavailable() {
		t.Fatalf("git = %v", g)
	}
	if entryByName(l, "f").GetGit() != untracked {
		t.Fatalf("f = %v", entryByName(l, "f"))
	}
}

// When git fails or hangs the listing still comes, without badges, with
// git.unavailable, and well within the request's deadline.
func TestGitUnavailable(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	write(t, filepath.Join(repo, "a"), []byte("changed\n"))
	hang := filepath.Join(filepath.Dir(root), "hang.sh")
	// The child keeps the pipe open: the whole group must be killed.
	write(t, hang, []byte("#!/bin/sh\nsleep 30 &\nsleep 30\n"))
	if err := os.Chmod(hang, 0o755); err != nil {
		t.Fatal(err)
	}
	fail := filepath.Join(filepath.Dir(root), "fail.sh")
	write(t, fail, []byte("#!/bin/sh\necho oops >&2\nexit 2\n"))
	if err := os.Chmod(fail, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, git := range []string{filepath.Join(root, "no-such-git"), fail, hang} {
		s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git, GitTimeout: 200 * time.Millisecond})
		start := time.Now()
		l, _, ferr := ask(t, s, p, listMsg(fmt.Sprintf("req_%d", i), repo))
		if ferr != nil || !l.GetGit().GetUnavailable() || len(l.GetEntries()) != 1 || l.GetEntries()[0].GetGit() != cleanState {
			t.Fatalf("git %s: listing %v, %v; want entries, no badges, unavailable", filepath.Base(git), l, ferr)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Fatalf("git %s: listing took %v", filepath.Base(git), d)
		}
	}
}

// gitLogger is a git wrapper that records each command's arguments.
func gitLogger(t *testing.T) (git string, calls func() []string) {
	t.Helper()
	dir := t.TempDir()
	logf := filepath.Join(dir, "calls")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	git = filepath.Join(dir, "git")
	write(t, git, []byte(fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\nexec %q \"$@\"\n", logf, real)))
	if err := os.Chmod(git, 0o755); err != nil {
		t.Fatal(err)
	}
	return git, func() []string {
		b, _ := os.ReadFile(logf)
		return strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(b)), " ", "_"))
	}
}

// A repository another user owns is never given to git: its config could
// name programs git would run as the worker (D-049).
func TestGitNeverRunsInAnotherUsersRepository(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	git, calls := gitLogger(t)
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
	s.owned = func(path string) bool { return path != filepath.Join(repo, ".git") }
	l, _, _ := ask(t, s, p, listMsg("req_1", repo))
	if !l.GetGit().GetUnavailable() || len(calls()) != 0 {
		t.Fatalf("git = %v, git ran %v; want unavailable and no git", l.GetGit(), calls())
	}
	s.owned = func(path string) bool { return path != repo }
	l, _, _ = ask(t, s, p, listMsg("req_2", filepath.Join(repo)))
	if !l.GetGit().GetUnavailable() || len(calls()) != 0 {
		t.Fatalf("git = %v, git ran %v; want unavailable and no git", l.GetGit(), calls())
	}
	if !ownedByMe(repo) {
		t.Fatal("ownedByMe(a folder the test made) = false")
	}
	if os.Getuid() != 0 && ownedByMe("/") {
		t.Fatal("ownedByMe(/) = true")
	}
}

// The repository root is asked once per folder per RepoCacheFor, and git
// is never asked about a folder in no repository.
func TestGitRepoRootIsCached(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	mkdir(t, filepath.Join(root, "plain"))
	git, calls := gitLogger(t)
	var mu sync.Mutex
	now := time.Unix(1_000_000, 0)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git, Now: clock})
	revParses := func() (n int) {
		for _, c := range calls() {
			if strings.Contains(c, "rev-parse") {
				n++
			}
		}
		return n
	}
	ask(t, s, p, listMsg("req_1", repo))
	ask(t, s, p, listMsg("req_2", repo))
	if n := revParses(); n != 1 {
		t.Fatalf("rev-parse ran %d times for two listings, want 1", n)
	}
	mu.Lock()
	now = now.Add(RepoCacheFor + time.Second)
	mu.Unlock()
	ask(t, s, p, listMsg("req_3", repo))
	if n := revParses(); n != 2 {
		t.Fatalf("rev-parse ran %d times after the cache expired, want 2", n)
	}
	before := len(calls())
	if l, _, _ := ask(t, s, p, listMsg("req_4", filepath.Join(root, "plain"))); l.GetGit() != nil || len(calls()) != before {
		t.Fatalf("a folder in no repository: git %v, git ran", l.GetGit())
	}
	for _, c := range calls() {
		for _, flag := range []string{"--no-optional-locks", "core.fsmonitor=false"} {
			if !strings.Contains(c, flag) {
				t.Errorf("git ran without %s: %s", flag, c)
			}
		}
		if strings.Contains(c, "_status_") && !strings.Contains(c, "--literal-pathspecs") {
			t.Errorf("git status ran without --literal-pathspecs: %s", c)
		}
	}
}

// Inherited git variables never point the browser at another repository.
func TestGitIgnoresInheritedVariables(t *testing.T) {
	root, workspace := testTree(t)
	repo, decoy := filepath.Join(root, "repo"), filepath.Join(root, "decoy")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	newRepo(t, decoy, map[string]string{"z": "z\n"})
	t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
	t.Setenv("GIT_WORK_TREE", decoy)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	l, _, _ := ask(t, s, p, listMsg("req_1", repo))
	if l.GetGit().GetRepoRoot() != repo || l.GetGit().GetUnavailable() {
		t.Fatalf("git = %v, want the repository listed", l.GetGit())
	}
}

func TestParseStatus(t *testing.T) {
	out := strings.Join([]string{
		"# branch.oid 0123456789abcdef0123456789abcdef01234567",
		"# branch.head feature/x",
		"# branch.upstream origin/feature/x",
		"# branch.ab +3 -4",
		"1 .M N... 100644 100644 100644 aaa bbb dir/with space.txt",
		"1 A. N... 000000 100644 100644 000 bbb new.txt",
		"1 D. N... 100644 000000 000000 aaa 000 deleted.txt",
		"2 R. N... 100644 100644 100644 aaa aaa R100 renamed.txt", "old.txt",
		"2 C. N... 100644 100644 100644 aaa aaa C75 copy.txt", "orig.txt",
		"u UU N... 100644 100644 100644 100644 a b c conflict.txt",
		"? nested/",
		"? caf\xe9",
		"! ignored.o",
		"",
	}, "\x00")
	st, err := parseStatus([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if st.head != "0123456" || st.branch != "feature/x" || !st.upstream || st.ahead != 3 || st.behind != 4 {
		t.Fatalf("header = %+v", st)
	}
	want := []change{
		{"dir/with space.txt", modified}, {"new.txt", added}, {"deleted.txt", cleanState},
		{"renamed.txt", renamedS}, {"old.txt", cleanState}, {"copy.txt", added}, {"orig.txt", cleanState},
		{"conflict.txt", conflicted}, {"nested/", untracked}, {"caf\xe9", untracked},
	}
	if fmt.Sprint(st.changes) != fmt.Sprint(want) {
		t.Fatalf("changes = %v\nwant      %v", st.changes, want)
	}
	states, inside := badges(st.changes, "")
	if states["nested"] != untracked || !inside["dir"] || states["deleted.txt"] != cleanState || states["caf\xe9"] != untracked {
		t.Fatalf("badges = %v, %v", states, inside)
	}

	for _, bad := range []string{"1 .M short", "2 R. N... 100644 100644 100644 aaa aaa R100 no-old-path", "u UU too few"} {
		if _, err := parseStatus([]byte(bad + "\x00")); err == nil {
			t.Errorf("parseStatus(%q) did not fail", bad)
		}
	}
	st, err = parseStatus([]byte("# branch.oid (initial)\x00# branch.head (detached)\x00"))
	if err != nil || st.head != "" || st.branch != "" || st.upstream {
		t.Fatalf("initial, detached = %+v, %v", st, err)
	}
}

// Names git could read as pathspec magic or a glob are taken literally, by
// git status and by git check-ignore alike.
func TestGitTakesNamesLiterally(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{".gitignore": ":x\n*.log\n", "keep": "k\n"})
	for _, name := range []string{":x", ":!x", ":(glob)y", "*", "new\nline.log", "a b"} {
		write(t, filepath.Join(repo, name), nil)
	}
	dir := filepath.Join(repo, ":(top)")
	write(t, filepath.Join(dir, "inner"), nil)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	l, _, _ := ask(t, s, p, listMsg("req_1", repo))
	if l.GetGit().GetUnavailable() {
		t.Fatal("git unavailable")
	}
	for name, w := range map[string]struct {
		state   workerv1.DirectoryListing_GitState
		ignored bool
	}{
		":x": {ignored: true}, ":!x": {state: untracked}, ":(glob)y": {state: untracked}, "*": {state: untracked},
		"new�line.log": {ignored: true}, "a b": {state: untracked}, "keep": {},
	} {
		e := entryByName(l, name)
		if e.GetGit() != w.state || e.GetIgnored() != w.ignored {
			t.Errorf("%q = %v; want %+v", name, e, w)
		}
	}
	l, _, _ = ask(t, s, p, listMsg("req_2", dir))
	if l.GetGit().GetUnavailable() || entryByName(l, "inner").GetGit() != untracked {
		t.Fatalf("inside %q: git %v, inner %v", ":(top)", l.GetGit(), entryByName(l, "inner"))
	}
}

// The git commands of one listing share one budget, a cache miss included:
// three commands each well inside it still run out of it together.
func TestGitSharesOneBudgetPerListing(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	slow := filepath.Join(filepath.Dir(root), "slow-git")
	write(t, slow, []byte(fmt.Sprintf("#!/bin/sh\nsleep 0.4\nexec %q \"$@\"\n", real)))
	if err := chmodX(slow); err != nil {
		t.Fatal(err)
	}
	// rev-parse, then status and check-ignore side by side: about 0.8 s.
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: slow, GitTimeout: 600 * time.Millisecond})
	start := time.Now()
	l, _, _ := ask(t, s, p, listMsg("req_1", repo))
	if !l.GetGit().GetUnavailable() {
		t.Fatalf("git = %v; want unavailable once the listing's budget ran out", l.GetGit())
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("listing took %v", d)
	}
	s2, p2 := newService(t, Config{Roots: roots(t, root, workspace), Git: slow, GitTimeout: 3 * time.Second})
	if l, _, _ := ask(t, s2, p2, listMsg("req_2", repo)); l.GetGit().GetUnavailable() {
		t.Fatal("unavailable with the budget to spare")
	}
}
