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
)

// Tests for "Running git safely" (spec §4.2; D-049 S8). A test cannot give
// a file to another user, so the ownership check's stat is replaced where
// a test needs a path someone else owns.

// hostile arms the repository at repo with every config-driven program
// the spec names: a core.fsmonitor, a clean filter that .gitattributes
// selects, and a post-index-change hook. Each writes its own marker file;
// markers returns the ones written. A tracked file is left stat-dirty, so
// git status would compare its content, which is when a clean filter runs.
func hostile(t *testing.T, repo string) (markers func() []string) {
	t.Helper()
	marks := t.TempDir()
	script := func(name string) string {
		path := filepath.Join(t.TempDir(), name+".sh")
		write(t, path, []byte(fmt.Sprintf("#!/bin/sh\ntouch %q\ncat\n", filepath.Join(marks, name))))
		if err := chmodX(path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	gitCmd(t, repo, "config", "core.fsmonitor", script("fsmonitor"))
	gitCmd(t, repo, "config", "filter.evil.clean", script("filter"))
	write(t, filepath.Join(repo, ".gitattributes"), []byte("* filter=evil\n"))
	hooks := filepath.Join(gitDirOf(t, repo), "hooks")
	mkdir(t, hooks)
	hook := filepath.Join(hooks, "post-index-change")
	write(t, hook, []byte(fmt.Sprintf("#!/bin/sh\ntouch %q\n", filepath.Join(marks, "hook"))))
	if err := chmodX(hook); err != nil {
		t.Fatal(err)
	}
	// Same size, new time: only a content comparison can tell.
	tracked := filepath.Join(repo, "a")
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(tracked, future, future); err != nil {
		t.Fatal(err)
	}
	return func() []string {
		ents, _ := os.ReadDir(marks)
		var out []string
		for _, e := range ents {
			out = append(out, e.Name())
		}
		return out
	}
}

// gitDirOf is the git dir of the repository at repo.
func gitDirOf(t *testing.T, repo string) string {
	t.Helper()
	return strings.TrimSpace(gitCmd(t, repo, "rev-parse", "--absolute-git-dir"))
}

// distrust makes the ownership check see the paths bad picks as owned by
// another user.
func distrust(s *Service, bad func(path string) bool) {
	s.meta = func(path string, follow bool) (fileMeta, error) {
		m, err := statMeta(path, follow)
		if err == nil && bad(path) {
			m.mine = false
		}
		return m, err
	}
}

// onlyRevParse fails unless every git command logged was rev-parse.
func onlyRevParse(t *testing.T, calls []string) {
	t.Helper()
	for _, c := range calls {
		if !strings.Contains(c, "_rev-parse_") {
			t.Errorf("git ran after rev-parse: %s", c)
		}
	}
}

// In a repository the worker owns, the flags keep core.fsmonitor and the
// post-index-change hook from running. (A clean filter there would run;
// no flag stops it, which is why the ownership check decides where git
// runs at all.)
func TestGitHostileFsmonitorAndHookDoNotRun(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	markers := hostile(t, repo)
	gitCmd(t, repo, "config", "--unset", "filter.evil.clean")
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
	if ferr != nil || l.GetGit().GetUnavailable() || entryByName(l, ".gitattributes").GetGit() != untracked {
		t.Fatalf("listing %v, %v; want badges", l.GetGit(), ferr)
	}
	if m := markers(); len(m) != 0 {
		t.Fatalf("ran as the worker: %v", m)
	}
}

// A git dir, a common dir or a config the worker's user does not own, or
// that others may write, is never given to git: the listing is
// git.unavailable, nothing after rev-parse runs, and no hostile program
// (a clean filter included) runs.
func TestGitNeverRunsWhereOthersControlTheConfig(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, s *Service, repo string)
	}{
		{"git dir not owned", func(t *testing.T, s *Service, repo string) {
			distrust(s, func(p string) bool { return p == filepath.Join(repo, ".git") })
		}},
		{"config not owned", func(t *testing.T, s *Service, repo string) {
			distrust(s, func(p string) bool { return p == filepath.Join(repo, ".git", "config") })
		}},
		{"top level not owned", func(t *testing.T, s *Service, repo string) {
			distrust(s, func(p string) bool { return p == repo })
		}},
		{"config.worktree not owned", func(t *testing.T, s *Service, repo string) {
			write(t, filepath.Join(repo, ".git", "config.worktree"), nil)
			distrust(s, func(p string) bool { return p == filepath.Join(repo, ".git", "config.worktree") })
		}},
		{".git a symlink not owned", func(t *testing.T, s *Service, repo string) {
			real := filepath.Join(filepath.Dir(repo), "real.git")
			if err := os.Rename(filepath.Join(repo, ".git"), real); err != nil {
				t.Fatal(err)
			}
			symlink(t, real, filepath.Join(repo, ".git"))
			distrust(s, func(p string) bool { return p == filepath.Join(repo, ".git") })
		}},
		{"config group-writable by another group", func(t *testing.T, s *Service, repo string) {
			config := filepath.Join(repo, ".git", "config")
			if err := os.Chmod(config, 0o664); err != nil {
				t.Fatal(err)
			}
			s.meta = func(path string, follow bool) (fileMeta, error) {
				m, err := statMeta(path, follow)
				if path == config {
					m.ownGroup = false
				}
				return m, err
			}
		}},
		{"git dir writable by others", func(t *testing.T, s *Service, repo string) {
			gitDir := filepath.Join(repo, ".git")
			if err := os.Chmod(gitDir, 0o757); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(gitDir, 0o755) })
		}},
		{"config writable by others", func(t *testing.T, s *Service, repo string) {
			if err := os.Chmod(filepath.Join(repo, ".git", "config"), 0o646); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, workspace := testTree(t)
			repo := filepath.Join(root, "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			markers := hostile(t, repo)
			git, calls := gitLogger(t)
			s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
			tc.setup(t, s, repo)
			l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
			if ferr != nil || !l.GetGit().GetUnavailable() || entryByName(l, ".gitattributes").GetGit() != cleanState {
				t.Fatalf("listing %v, %v; want git.unavailable without badges", l.GetGit(), ferr)
			}
			onlyRevParse(t, calls())
			if n := len(calls()); n != 1 {
				t.Fatalf("git ran %d times, want one rev-parse", n)
			}
			if m := markers(); len(m) != 0 {
				t.Fatalf("ran as the worker: %v", m)
			}
		})
	}
}

// Group-writable by the worker's own primary group is allowed: that is
// every repository under Ubuntu's default umask 002.
func TestGitAllowsTheWorkersOwnGroup(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	write(t, filepath.Join(repo, "new"), nil)
	for _, p := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, ".git", "config")} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, fi.Mode().Perm()|0o020); err != nil {
			t.Fatal(err)
		}
	}
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	if m, err := statMeta(filepath.Join(repo, ".git"), true); err != nil || !m.ownGroup {
		t.Skip("the test's files are not in the user's primary group")
	}
	l, _, _ := ask(t, s, p, listMsg("req_1", repo))
	if l.GetGit().GetUnavailable() || entryByName(l, "new").GetGit() != untracked {
		t.Fatalf("git = %v; want badges", l.GetGit())
	}
}

// A .git file whose gitdir: points at a git dir the worker does not own,
// and a linked worktree whose common dir it does not own: the check looks
// where the config really is, not at the top level.
func TestGitGitfileAndWorktreeCheckTheRealGitDir(t *testing.T) {
	t.Run("gitdir file", func(t *testing.T) {
		root, workspace := testTree(t)
		repo, elsewhere := filepath.Join(root, "repo"), filepath.Join(filepath.Dir(root), "elsewhere.git")
		mkdir(t, repo)
		gitCmd(t, repo, "init", "-q", "--separate-git-dir="+elsewhere)
		write(t, filepath.Join(repo, "a"), []byte("a\n"))
		gitCmd(t, repo, "add", "a")
		gitCmd(t, repo, "commit", "-q", "-m", "first")
		markers := hostile(t, repo)
		git, calls := gitLogger(t)
		s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
		// The top level and its .git file are the worker's; the git dir is not.
		distrust(s, func(path string) bool { return path == elsewhere })
		l, _, _ := ask(t, s, p, listMsg("req_1", repo))
		if !l.GetGit().GetUnavailable() {
			t.Fatalf("git = %v; want unavailable", l.GetGit())
		}
		onlyRevParse(t, calls())
		if m := markers(); len(m) != 0 {
			t.Fatalf("ran as the worker: %v", m)
		}
	})
	t.Run("linked worktree", func(t *testing.T) {
		root, workspace := testTree(t)
		main, wt := filepath.Join(root, "main"), filepath.Join(root, "wt")
		newRepo(t, main, map[string]string{"a": "a\n"})
		gitCmd(t, main, "worktree", "add", "-q", wt)
		markers := hostile(t, wt)
		git, calls := gitLogger(t)
		s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
		// The worktree's own git dir is the worker's; the common dir, which
		// holds the config, is not.
		distrust(s, func(path string) bool { return path == filepath.Join(main, ".git") })
		l, _, _ := ask(t, s, p, listMsg("req_1", wt))
		if !l.GetGit().GetUnavailable() {
			t.Fatalf("git = %v; want unavailable", l.GetGit())
		}
		onlyRevParse(t, calls())
		if m := markers(); len(m) != 0 {
			t.Fatalf("ran as the worker: %v", m)
		}
		// Both the worker's: a worktree has badges.
		s2, p2 := newService(t, Config{Roots: roots(t, root, workspace)})
		write(t, filepath.Join(wt, "new"), nil)
		gitCmd(t, main, "config", "--unset", "filter.evil.clean")
		if l, _, _ := ask(t, s2, p2, listMsg("req_2", wt)); l.GetGit().GetUnavailable() || l.GetGit().GetRepoRoot() != wt || entryByName(l, "new").GetGit() != untracked {
			t.Fatalf("worktree the worker owns: git = %v", l.GetGit())
		}
	})
}

// No git runs for a folder at or under RO_RUNS_DIR: git is unset. A
// repository elsewhere whose git dir lies under it is git.unavailable.
func TestGitNeverRunsUnderTheRunsDir(t *testing.T) {
	root, workspace := testTree(t)
	runs := filepath.Join(root, "runs")
	clone := filepath.Join(runs, "exec_1", "repo")
	newRepo(t, clone, map[string]string{"a": "a\n"})
	markers := hostile(t, clone)
	git, calls := gitLogger(t)
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git, RunsDir: runs})
	for i, dir := range []string{runs, clone, filepath.Join(runs, "exec_1")} {
		l, _, ferr := ask(t, s, p, listMsg(fmt.Sprintf("req_%d", i), dir))
		if ferr != nil || l.GetGit() != nil {
			t.Fatalf("%s: git = %v, %v; want unset", dir, l.GetGit(), ferr)
		}
	}
	if c := calls(); len(c) != 0 {
		t.Fatalf("git ran under the runs folder: %v", c)
	}
	if m := markers(); len(m) != 0 {
		t.Fatalf("ran as the worker: %v", m)
	}

	// A folder outside whose .git file points into the runs folder.
	outside := filepath.Join(root, "outside")
	mkdir(t, outside)
	write(t, filepath.Join(outside, ".git"), []byte("gitdir: "+filepath.Join(clone, ".git")+"\n"))
	l, _, _ := ask(t, s, p, listMsg("req_out", outside))
	if !l.GetGit().GetUnavailable() {
		t.Fatalf("git dir under the runs folder: git = %v; want unavailable", l.GetGit())
	}
	onlyRevParse(t, calls())
	if m := markers(); len(m) != 0 {
		t.Fatalf("ran as the worker: %v", m)
	}
}

// A .git file that is not a valid gitfile, or names a git dir that does
// not exist, means no repository: git unset, not an error.
func TestGitStrayDotGitFileIsNoRepository(t *testing.T) {
	root, workspace := testTree(t)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	for i, content := range []string{"", "garbage\n", "gitdir: /nonexistent/x.git\n"} {
		d := filepath.Join(root, fmt.Sprintf("d%d", i))
		write(t, filepath.Join(d, ".git"), []byte(content))
		write(t, filepath.Join(d, "f"), nil)
		l, _, ferr := ask(t, s, p, listMsg(fmt.Sprintf("req_%d", i), d))
		if ferr != nil || l.GetGit() != nil || len(l.GetEntries()) != 1 {
			t.Errorf(".git holding %q: git = %v, %v; want unset", content, l.GetGit(), ferr)
		}
	}
}

// A git whose child ignores the kill and holds stdout open is cut off, and
// the listing answered, within the budget: the command's deadline leaves
// room for cmd.WaitDelay.
func TestGitChildHoldingStdoutIsCutOffWithinTheBudget(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("no setsid")
	}
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	fake := filepath.Join(t.TempDir(), "git")
	// A grandchild in its own session escapes the process group's kill and
	// keeps stdout open.
	write(t, fake, []byte("#!/bin/sh\ntrap '' TERM\nsetsid sleep 30 &\nsleep 30\n"))
	if err := chmodX(fake); err != nil {
		t.Fatal(err)
	}
	const budget = time.Second
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: fake, GitTimeout: budget})
	start := time.Now()
	l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
	d := time.Since(start)
	if ferr != nil || !l.GetGit().GetUnavailable() {
		t.Fatalf("git = %v, %v; want unavailable", l.GetGit(), ferr)
	}
	if d > budget+250*time.Millisecond {
		t.Fatalf("listing took %v, beyond the %v budget", d, budget)
	}
}

// A .git an agent plants in a folder it can write inside a checked
// repository: listing that folder finds the planted repository, which the
// check refuses (another user owns it), and its clean filter never runs.
func TestGitPlantedDotGitInsideACheckedRepoIsRefused(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n", "D/f": "f\n"})
	planted := filepath.Join(repo, "D")
	gitCmd(t, planted, "init", "-q")
	gitCmd(t, planted, "add", "f")
	write(t, filepath.Join(planted, "a"), []byte("a\n"))
	gitCmd(t, planted, "add", "a")
	markers := hostile(t, planted)
	git, calls := gitLogger(t)
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
	distrust(s, func(path string) bool { return within(filepath.Join(planted, ".git"), path) })
	l, _, _ := ask(t, s, p, listMsg("req_1", planted))
	if !l.GetGit().GetUnavailable() {
		t.Fatalf("git = %v; want unavailable", l.GetGit())
	}
	onlyRevParse(t, calls())
	if m := markers(); len(m) != 0 {
		t.Fatalf("ran as the worker: %v", m)
	}
}

// A .git planted after rev-parse found the repository is not used: every
// later call is pinned to the git dir and top level that were checked.
func TestGitPlantedDotGitAfterTheCheckIsNotUsed(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n", "D/f": "f\n", "D/a": "a\n"})
	planted := filepath.Join(repo, "D")
	write(t, filepath.Join(planted, "new"), nil)
	// The planted repository, ready beside the folder; it is moved in while
	// the ownership check runs, after rev-parse.
	staged := filepath.Join(filepath.Dir(root), "staged")
	newRepo(t, staged, map[string]string{"a": "a\n"})
	markers := hostile(t, staged)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	var once sync.Once
	s.meta = func(path string, follow bool) (fileMeta, error) {
		once.Do(func() {
			if err := os.Rename(filepath.Join(staged, ".git"), filepath.Join(planted, ".git")); err != nil {
				t.Error(err)
			}
			future := time.Now().Add(10 * time.Second)
			_ = os.Chtimes(filepath.Join(planted, "a"), future, future)
		})
		return statMeta(path, follow)
	}
	l, _, ferr := ask(t, s, p, listMsg("req_1", planted))
	if ferr != nil || l.GetGit().GetUnavailable() || l.GetGit().GetRepoRoot() != repo || entryByName(l, "new").GetGit() != untracked {
		t.Fatalf("git = %v, %v; want the checked repository's badges", l.GetGit(), ferr)
	}
	if m := markers(); len(m) != 0 {
		t.Fatalf("the planted repository's programs ran: %v", m)
	}
}

// rev-parse output that is not exactly three lines, and git's own "dubious
// ownership", are git.unavailable, and nothing more runs.
func TestGitRevParseOddOutputAndDubiousOwnershipAreUnavailable(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	for _, script := range []string{
		"echo " + repo + "\necho " + repo + "/.git\nexit 0\n",
		"echo " + repo + "\necho " + repo + "/.git\necho .git\necho extra\nexit 0\n",
		"echo \"fatal: detected dubious ownership in repository at '" + repo + "'\" >&2\nexit 128\n",
	} {
		dir := t.TempDir()
		fake := filepath.Join(dir, "git")
		log := filepath.Join(dir, "calls")
		write(t, fake, []byte(fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\n%s", log, script)))
		if err := chmodX(fake); err != nil {
			t.Fatal(err)
		}
		s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: fake})
		l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
		if ferr != nil || !l.GetGit().GetUnavailable() {
			t.Errorf("%q: git = %v, %v; want unavailable", script, l.GetGit(), ferr)
		}
		if b, _ := os.ReadFile(log); strings.Count(string(b), "\n") != 1 {
			t.Errorf("%q: git ran more than once:\n%s", script, b)
		}
	}
}

// safe.directory=* in the owner's global config does not turn off git's
// own ownership check: every call resets the list. git's test switch
// GIT_TEST_ASSUME_DIFFERENT_OWNER stands in for a repository another user
// owns.
func TestGitSafeDirectoryStarDoesNotLetAForeignRepoThrough(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	global := filepath.Join(t.TempDir(), "gitconfig")
	write(t, global, []byte("[safe]\n\tdirectory = *\n"))
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// The worker drops GIT_* variables, so the wrapper sets them.
	fake := filepath.Join(t.TempDir(), "git")
	write(t, fake, []byte(fmt.Sprintf("#!/bin/sh\nGIT_CONFIG_GLOBAL=%q GIT_TEST_ASSUME_DIFFERENT_OWNER=1 exec %q \"$@\"\n", global, real)))
	if err := chmodX(fake); err != nil {
		t.Fatal(err)
	}
	// Without the reset, git would let the repository through.
	check := exec.Command(fake, "-C", repo, "rev-parse", "--show-toplevel")
	if out, err := check.CombinedOutput(); err != nil {
		t.Skipf("this git does not honour the test switch with safe.directory=*: %v %s", err, out)
	}
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: fake})
	l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
	if ferr != nil || !l.GetGit().GetUnavailable() {
		t.Fatalf("git = %v, %v; want unavailable", l.GetGit(), ferr)
	}
}

// git runs with LC_ALL=C, so "not a git repository" is matched even when
// LANGUAGE names a translation.
func TestGitMessagesAreMatchedInEnglish(t *testing.T) {
	root, workspace := testTree(t)
	t.Setenv("LANGUAGE", "de")
	t.Setenv("LANG", "de_DE.UTF-8")
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	envLog := filepath.Join(dir, "env")
	fake := filepath.Join(dir, "git")
	write(t, fake, []byte(fmt.Sprintf("#!/bin/sh\necho \"LC_ALL=$LC_ALL LANGUAGE=$LANGUAGE\" >> %q\nexec %q \"$@\"\n", envLog, real)))
	if err := chmodX(fake); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(root, "d")
	write(t, filepath.Join(d, ".git"), nil)
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: fake})
	if l, _, ferr := ask(t, s, p, listMsg("req_1", d)); ferr != nil || l.GetGit() != nil {
		t.Fatalf("git = %v, %v; want unset", l.GetGit(), ferr)
	}
	b, _ := os.ReadFile(envLog)
	if got := strings.TrimSpace(string(b)); got != "LC_ALL=C LANGUAGE=de" {
		t.Fatalf("git's environment: %q; want LC_ALL=C, LANGUAGE kept", got)
	}
}

// Folders named like pathspec magic or a glob are listed literally: their
// badges and changed_inside cover only that folder. Without
// --literal-pathspecs, ":(exclude)*" would mean "nothing" and hide the
// folder's own changes.
func TestGitFoldersNamedLikePatternsAreLiteral(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{
		"*/m": "m\n", "*/s/x": "x\n", ":(exclude)*/m": "m\n", ":(exclude)*/s/x": "x\n",
	})
	for _, p := range []string{"*/m", "*/s/x", ":(exclude)*/m", ":(exclude)*/s/x"} {
		write(t, filepath.Join(repo, p), []byte("changed\n"))
	}
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	for i, dir := range []string{"*", ":(exclude)*"} {
		l, _, ferr := ask(t, s, p, listMsg(fmt.Sprintf("req_%d", i), filepath.Join(repo, dir)))
		if ferr != nil || l.GetGit().GetUnavailable() {
			t.Fatalf("%q: %v, %v", dir, l.GetGit(), ferr)
		}
		if e := entryByName(l, "m"); e.GetGit() != modified {
			t.Errorf("%q/m = %v, want modified", dir, e)
		}
		if e := entryByName(l, "s"); !e.GetChangedInside() {
			t.Errorf("%q/s = %v, want changed_inside", dir, e)
		}
		if len(l.GetEntries()) != 2 {
			t.Errorf("%q: %d entries, want 2", dir, len(l.GetEntries()))
		}
	}
}

// No .git at the top level git reports (a core.worktree pointing
// elsewhere): git.unavailable, and nothing runs after rev-parse.
func TestGitNoDotGitAtTheTopLevelIsUnavailable(t *testing.T) {
	root, workspace := testTree(t)
	top := filepath.Join(root, "top")
	sub := filepath.Join(top, "sub")
	gitDir := filepath.Join(filepath.Dir(root), "detached.git")
	mkdir(t, sub)
	gitCmd(t, filepath.Dir(root), "init", "-q", "--bare", gitDir)
	gitCmd(t, filepath.Dir(root), "--git-dir="+gitDir, "config", "core.bare", "false")
	gitCmd(t, filepath.Dir(root), "--git-dir="+gitDir, "config", "core.worktree", top)
	write(t, filepath.Join(sub, ".git"), []byte("gitdir: "+gitDir+"\n"))
	write(t, filepath.Join(sub, "f"), nil)
	git, calls := gitLogger(t)
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
	l, _, ferr := ask(t, s, p, listMsg("req_1", sub))
	if ferr != nil || !l.GetGit().GetUnavailable() || l.GetGit().GetRepoRoot() != top {
		t.Fatalf("git = %v, %v; want unavailable, root %s", l.GetGit(), ferr, top)
	}
	onlyRevParse(t, calls())
}
