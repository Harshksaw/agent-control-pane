package files

import (
	"fmt"
	"io/fs"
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
	s.meta = func(path string) (fileMeta, error) {
		m, err := statMeta(path)
		if err == nil && bad(path) {
			m.mine, m.root = false, false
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
			s.meta = func(path string) (fileMeta, error) {
				m, err := statMeta(path)
				if path == config {
					m.gid = s.group + 1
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

// groupWritable adds group-write to each path.
func groupWritable(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, fi.Mode().Perm()|0o020); err != nil {
			t.Fatal(err)
		}
	}
}

// Group-write is allowed only for the worker's private group (D-050): its
// primary group, when no other account has it as primary and its group
// line lists no member but the worker. That is every repository under
// Ubuntu's default umask 002. A shared group, or account files that cannot
// be read, refuse it.
func TestGitGroupWriteOnlyForAPrivateGroup(t *testing.T) {
	other := fmt.Sprintf("other:x:%d:%d::/home/other:/bin/sh\n", os.Getuid()+1, os.Getgid())
	for _, tc := range []struct {
		name               string
		otherUsers, member string
		unreadable, badges bool
	}{
		{name: "private", badges: true},
		{name: "the worker listed as a member", member: "worker", badges: true},
		{name: "another account's primary group", otherUsers: other},
		{name: "another user listed as a member", member: "worker,other"},
		{name: "account files unreadable", unreadable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, workspace := testTree(t)
			repo := filepath.Join(root, "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			markers := hostile(t, repo)
			gitCmd(t, repo, "config", "--unset", "filter.evil.clean")
			write(t, filepath.Join(repo, "new"), nil)
			groupWritable(t, root, repo, filepath.Join(repo, ".git"), filepath.Join(repo, ".git", "config"))
			passwd, group := accounts(t, tc.otherUsers, tc.member)
			if tc.unreadable {
				passwd = filepath.Join(t.TempDir(), "missing")
			}
			git, calls := gitLogger(t)
			s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git, PasswdFile: passwd, GroupFile: group})
			l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
			if ferr != nil {
				t.Fatal(ferr)
			}
			if tc.badges {
				if l.GetGit().GetUnavailable() || entryByName(l, "new").GetGit() != untracked {
					t.Fatalf("git = %v; want badges", l.GetGit())
				}
				return
			}
			if !l.GetGit().GetUnavailable() || entryByName(l, "new").GetGit() != cleanState {
				t.Fatalf("git = %v; want unavailable", l.GetGit())
			}
			onlyRevParse(t, calls())
			if m := markers(); len(m) != 0 {
				t.Fatalf("ran as the worker: %v", m)
			}
		})
	}
}

// The private group is decided from the two files alone: anything that
// leaves a doubt refuses it.
func TestPrivateGroupReadsTheAccountFiles(t *testing.T) {
	const uid, gid = 1000, 1000
	for _, tc := range []struct {
		name, passwd, group string
		want                int
	}{
		{"private", "me:x:1000:1000::/:/bin/sh\n", "me:x:1000:\n", gid},
		{"two names for the worker's uid", "me:x:1000:1000::/:/bin/sh\nalias:x:1000:1000::/:/bin/sh\n", "me:x:1000:alias,me\n", gid},
		{"another account's primary group", "me:x:1000:1000::/:/bin/sh\nyou:x:1001:1000::/:/bin/sh\n", "me:x:1000:\n", -1},
		{"another member", "me:x:1000:1000::/:/bin/sh\n", "me:x:1000:me,you\n", -1},
		{"a second line for the group", "me:x:1000:1000::/:/bin/sh\n", "me:x:1000:\nshared:x:1000:you\n", -1},
		{"no line for the group", "me:x:1000:1000::/:/bin/sh\n", "users:x:100:\n", -1},
		{"no account for the worker", "you:x:1001:1001::/:/bin/sh\n", "me:x:1000:\n", -1},
		{"accounts kept elsewhere (NIS)", "me:x:1000:1000::/:/bin/sh\n+::::::\n", "me:x:1000:\n", -1},
		{"a line that does not parse", "me:x:1000:1000::/:/bin/sh\nbroken\n", "me:x:1000:\n", -1},
	} {
		dir := t.TempDir()
		passwd, group := filepath.Join(dir, "passwd"), filepath.Join(dir, "group")
		write(t, passwd, []byte(tc.passwd))
		write(t, group, []byte(tc.group))
		if got := privateGroup(passwd, group, uid, gid); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
	if got := privateGroup(filepath.Join(t.TempDir(), "missing"), "/dev/null", uid, gid); got != -1 {
		t.Errorf("no passwd file: %d, want -1", got)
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
	s.meta = func(path string) (fileMeta, error) {
		once.Do(func() {
			if err := os.Rename(filepath.Join(staged, ".git"), filepath.Join(planted, ".git")); err != nil {
				t.Error(err)
			}
			future := time.Now().Add(10 * time.Second)
			_ = os.Chtimes(filepath.Join(planted, "a"), future, future)
		})
		return statMeta(path)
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

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// swapForLink moves path aside and puts a symlink to it in its place at
// the check's first lstat, after rev-parse resolved the paths. The link is
// given mode 0755, as some systems allow, so that only its being a link
// refuses it: a Linux link's 0777 would fail the mode check anyway.
func swapForLink(t *testing.T, s *Service, path string) {
	var once sync.Once
	s.meta = func(p string) (fileMeta, error) {
		once.Do(func() {
			if err := os.Rename(path, path+"2"); err != nil {
				t.Error(err)
			}
			if err := os.Symlink(path+"2", path); err != nil {
				t.Error(err)
			}
		})
		m, err := statMeta(p)
		if m.mode&fs.ModeSymlink != 0 {
			m.mode = fs.ModeSymlink | 0o755
		}
		return m, err
	}
}

// Every folder from / down to the top level, the git dir, the common dir
// and the config files, and those paths themselves, must be the worker's
// or root's, and writable by no one else (D-050). The pinned calls name
// them by path, so another user who could rename anything on them could
// swap .git for a planted git dir between the checks and the calls. Each
// setup makes a repository, returns its top level, and spoils one path.
func TestGitRefusesPathsOthersCanWrite(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, s *Service, root string) string
	}{
		{"top level writable by others", func(t *testing.T, s *Service, root string) string {
			// The git dir is elsewhere, so the top level is not above it.
			repo := filepath.Join(root, "repo")
			mkdir(t, repo)
			gitCmd(t, repo, "init", "-q", "--separate-git-dir="+filepath.Join(filepath.Dir(root), "x.git"))
			write(t, filepath.Join(repo, "a"), []byte("a\n"))
			gitCmd(t, repo, "add", "a")
			gitCmd(t, repo, "commit", "-q", "-m", "first")
			chmod(t, repo, 0o777)
			return repo
		}},
		{"worktree's own git dir writable by others", func(t *testing.T, s *Service, root string) string {
			// It holds no config, but anyone could add a commondir file
			// pointing git at a config of their own.
			main, wt := filepath.Join(root, "main"), filepath.Join(root, "wt")
			newRepo(t, main, map[string]string{"a": "a\n"})
			gitCmd(t, main, "worktree", "add", "-q", wt)
			chmod(t, filepath.Join(main, ".git", "worktrees", "wt"), 0o777)
			return wt
		}},
		{"folder above writable by others", func(t *testing.T, s *Service, root string) string {
			repo := filepath.Join(root, "open", "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			chmod(t, filepath.Dir(repo), 0o777)
			return repo
		}},
		{"folder above group-writable by another group", func(t *testing.T, s *Service, root string) string {
			repo := filepath.Join(root, "shared", "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			chmod(t, filepath.Dir(repo), 0o775)
			s.meta = func(path string) (fileMeta, error) {
				m, err := statMeta(path)
				if path == filepath.Dir(repo) {
					m.gid = s.group + 1
				}
				return m, err
			}
			return repo
		}},
		{"folder above owned by another user", func(t *testing.T, s *Service, root string) string {
			repo := filepath.Join(root, "theirs", "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			distrust(s, func(p string) bool { return p == filepath.Dir(repo) })
			return repo
		}},
		{"symlink swapped in above after rev-parse", func(t *testing.T, s *Service, root string) string {
			repo := filepath.Join(root, "mid", "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			swapForLink(t, s, filepath.Dir(repo))
			return repo
		}},
		{"git dir swapped for a symlink after rev-parse", func(t *testing.T, s *Service, root string) string {
			repo, gitDir := filepath.Join(root, "repo"), filepath.Join(filepath.Dir(root), "x.git")
			mkdir(t, repo)
			gitCmd(t, repo, "init", "-q", "--separate-git-dir="+gitDir)
			write(t, filepath.Join(repo, "a"), []byte("a\n"))
			gitCmd(t, repo, "add", "a")
			gitCmd(t, repo, "commit", "-q", "-m", "first")
			swapForLink(t, s, gitDir)
			return repo
		}},
		{"git dir under a folder others can write", func(t *testing.T, s *Service, root string) string {
			repo, open := filepath.Join(root, "repo"), filepath.Join(filepath.Dir(root), "open")
			mkdir(t, repo)
			mkdir(t, open)
			gitCmd(t, repo, "init", "-q", "--separate-git-dir="+filepath.Join(open, "x.git"))
			write(t, filepath.Join(repo, "a"), []byte("a\n"))
			gitCmd(t, repo, "add", "a")
			gitCmd(t, repo, "commit", "-q", "-m", "first")
			chmod(t, open, 0o777)
			return repo
		}},
		{"common dir under a folder others can write", func(t *testing.T, s *Service, root string) string {
			// A linked worktree whose own git dir is in a safe folder, while
			// its common dir, the main repository's, is not.
			base := filepath.Dir(root)
			main, wt, admin := filepath.Join(base, "open", "main"), filepath.Join(root, "wt"), filepath.Join(base, "safe", "wt")
			newRepo(t, main, map[string]string{"a": "a\n"})
			gitCmd(t, main, "worktree", "add", "-q", wt)
			mkdir(t, filepath.Dir(admin))
			if err := os.Rename(filepath.Join(main, ".git", "worktrees", "wt"), admin); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(admin, "commondir"), []byte(filepath.Join(main, ".git")+"\n"))
			write(t, filepath.Join(wt, ".git"), []byte("gitdir: "+admin+"\n"))
			chmod(t, filepath.Dir(main), 0o777)
			return wt
		}},
		{"config's target under a folder others can write", func(t *testing.T, s *Service, root string) string {
			repo, open := filepath.Join(root, "repo"), filepath.Join(filepath.Dir(root), "open")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			config := filepath.Join(repo, ".git", "config")
			mkdir(t, open)
			if err := os.Rename(config, filepath.Join(open, "config")); err != nil {
				t.Fatal(err)
			}
			symlink(t, filepath.Join(open, "config"), config)
			chmod(t, open, 0o777)
			return repo
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, workspace := testTree(t)
			git, calls := gitLogger(t)
			s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
			repo := tc.setup(t, s, root)
			markers := hostile(t, repo)
			l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
			if ferr != nil || !l.GetGit().GetUnavailable() || entryByName(l, ".gitattributes").GetGit() != cleanState {
				t.Fatalf("listing %v, %v; want git.unavailable without badges", l.GetGit(), ferr)
			}
			onlyRevParse(t, calls())
			if m := markers(); len(m) != 0 {
				t.Fatalf("ran as the worker: %v", m)
			}
		})
	}
}

// A sticky folder above (/tmp), which anyone may write but in which no one
// may rename the worker's entries, and a folder above that root owns, are
// allowed.
func TestGitAllowsStickyAndRootOwnedFoldersAbove(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, s *Service, above string)
	}{
		{"sticky", func(t *testing.T, s *Service, above string) { chmod(t, above, 0o777|os.ModeSticky) }},
		{"root's", func(t *testing.T, s *Service, above string) {
			s.meta = func(path string) (fileMeta, error) {
				m, err := statMeta(path)
				if path == above {
					m.mine, m.root = false, true
				}
				return m, err
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, workspace := testTree(t)
			repo := filepath.Join(root, "above", "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			write(t, filepath.Join(repo, "new"), nil)
			s, p := newService(t, Config{Roots: roots(t, root, workspace)})
			tc.setup(t, s, filepath.Dir(repo))
			l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
			if ferr != nil || l.GetGit().GetUnavailable() || entryByName(l, "new").GetGit() != untracked {
				t.Fatalf("git = %v, %v; want badges", l.GetGit(), ferr)
			}
		})
	}
}

// trustRepo checks the runs folder itself, besides gitFor's check of the
// listed folder: a git dir under it, with no config there for the config
// check to catch, and a config that is a symlink into it, from a git dir
// outside.
func TestGitRefusesAGitDirOrConfigUnderTheRunsDir(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, runs, outside string)
	}{
		{"git dir, no config", func(t *testing.T, runs, outside string) {
			clone := filepath.Join(runs, "exec_1", "repo")
			newRepo(t, clone, map[string]string{"a": "a\n"})
			if err := os.Remove(filepath.Join(clone, ".git", "config")); err != nil {
				t.Fatal(err)
			}
			mkdir(t, outside)
			write(t, filepath.Join(outside, ".git"), []byte("gitdir: "+filepath.Join(clone, ".git")+"\n"))
			write(t, filepath.Join(outside, "new"), nil)
		}},
		{"config a symlink into it", func(t *testing.T, runs, outside string) {
			newRepo(t, outside, map[string]string{"a": "a\n"})
			write(t, filepath.Join(outside, "new"), nil)
			config := filepath.Join(outside, ".git", "config")
			target := filepath.Join(runs, "exec_1", "config")
			mkdir(t, filepath.Dir(target))
			if err := os.Rename(config, target); err != nil {
				t.Fatal(err)
			}
			symlink(t, target, config)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, workspace := testTree(t)
			runs, outside := filepath.Join(root, "runs"), filepath.Join(root, "outside")
			tc.setup(t, runs, outside)
			git, calls := gitLogger(t)
			s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git, RunsDir: runs})
			l, _, ferr := ask(t, s, p, listMsg("req_1", outside))
			if ferr != nil || !l.GetGit().GetUnavailable() || entryByName(l, "new").GetGit() != cleanState {
				t.Fatalf("git = %v, %v; want unavailable", l.GetGit(), ferr)
			}
			onlyRevParse(t, calls())
		})
	}
}

// A folder inside a .git folder is no repository's work tree: git is
// unset, and git is not even asked.
func TestGitDoesNotRunInsideAGitDir(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	git, calls := gitLogger(t)
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
	for i, dir := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, ".git", "refs")} {
		l, _, ferr := ask(t, s, p, listMsg(fmt.Sprintf("req_%d", i), dir))
		if ferr != nil || l.GetGit() != nil {
			t.Fatalf("%s: git = %v, %v; want unset", dir, l.GetGit(), ferr)
		}
	}
	if c := calls(); len(c) != 0 {
		t.Fatalf("git ran inside a .git folder: %v", c)
	}
}

// The pin is what keeps git on the checked repository. Here the top
// level's .git file is pointed at a planted git dir once the checks have
// begun: git left to find the repository from the top level would read the
// planted config and run its clean filter; pinned, it uses the git dir
// that was checked. With the common dir pinned alone, git would still
// read the planted git dir's index, where b, tracked in the checked
// repository, is missing: b would show as untracked.
func TestGitPinnedCallsIgnoreARepointedGitfile(t *testing.T) {
	root, workspace := testTree(t)
	repo, gitDir := filepath.Join(root, "repo"), filepath.Join(filepath.Dir(root), "checked.git")
	mkdir(t, repo)
	gitCmd(t, repo, "init", "-q", "--separate-git-dir="+gitDir)
	write(t, filepath.Join(repo, "a"), []byte("a\n"))
	write(t, filepath.Join(repo, ".gitattributes"), []byte("* filter=evil\n"))
	write(t, filepath.Join(repo, "b"), []byte("b\n"))
	gitCmd(t, repo, "add", "a", "b", ".gitattributes")
	gitCmd(t, repo, "commit", "-q", "-m", "first")
	write(t, filepath.Join(repo, "new"), nil)
	staged := filepath.Join(filepath.Dir(root), "staged")
	newRepo(t, staged, map[string]string{"a": "a\n", ".gitattributes": "* filter=evil\n"})
	markers := hostile(t, staged)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	var once sync.Once
	s.meta = func(path string) (fileMeta, error) {
		once.Do(func() {
			if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: "+filepath.Join(staged, ".git")+"\n"), 0o644); err != nil {
				t.Error(err)
			}
		})
		return statMeta(path)
	}
	l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
	if ferr != nil || l.GetGit().GetUnavailable() || entryByName(l, "new").GetGit() != untracked || entryByName(l, "b").GetGit() != cleanState {
		t.Fatalf("git = %v, %v, b %v; want the checked repository's badges", l.GetGit(), ferr, entryByName(l, "b"))
	}
	if m := markers(); len(m) != 0 {
		t.Fatalf("the planted repository's programs ran: %v", m)
	}
}

// fake makes the checks see the path picked by bad with change applied
// to its lstat.
func fake(s *Service, bad func(path string) bool, change func(m *fileMeta)) {
	s.meta = func(path string) (fileMeta, error) {
		m, err := statMeta(path)
		if err == nil && bad(path) {
			change(&m)
		}
		return m, err
	}
}

func rootOwned(m *fileMeta) { m.mine, m.root = false, true }

// refused lists repo and wants git.unavailable, nothing run after
// rev-parse, and none of the hostile programs run.
func refused(t *testing.T, s *Service, p *peer, calls func() []string, markers func() []string, repo string) {
	t.Helper()
	l, _, ferr := ask(t, s, p, listMsg("req_1", repo))
	if ferr != nil || !l.GetGit().GetUnavailable() || entryByName(l, ".gitattributes").GetGit() != cleanState {
		t.Fatalf("listing %v, %v; want git.unavailable without badges", l.GetGit(), ferr)
	}
	onlyRevParse(t, calls())
	if m := markers(); len(m) != 0 {
		t.Fatalf("ran as the worker: %v", m)
	}
}

// moveAside moves path to a new name in dir and returns where it went.
func moveAside(t *testing.T, path, dir string) string {
	t.Helper()
	mkdir(t, dir)
	to := filepath.Join(dir, filepath.Base(path))
	if err := os.Rename(path, to); err != nil {
		t.Fatal(err)
	}
	return to
}

// More of D-050, as amended: the checked paths themselves, a POSIX ACL,
// symlink chains, and commondir. Each setup makes a repository and spoils
// one thing; base is the folder that holds the projects root, and others
// is a folder in it that anyone may write.
func TestGitRefusesMoreThatOthersCouldChange(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, s *Service, root, others string) string
		// late, if set, spoils the repository after hostile has armed it,
		// for a config that git config could not write.
		late func(t *testing.T, repo, others string)
	}{
		{"git dir sticky and writable by others", func(t *testing.T, s *Service, root, others string) string {
			// config.worktree and commondir ("." is the git dir itself)
			// exist, so no missing file's folder is what refuses it.
			repo := filepath.Join(root, "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			write(t, filepath.Join(repo, ".git", "config.worktree"), nil)
			write(t, filepath.Join(repo, ".git", "commondir"), []byte(".\n"))
			chmod(t, filepath.Join(repo, ".git"), 0o777|os.ModeSticky)
			return repo
		}, nil},
		{"top level root's", func(t *testing.T, s *Service, root, others string) string {
			repo := filepath.Join(root, "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			fake(s, func(p string) bool { return p == repo }, rootOwned)
			return repo
		}, nil},
		{"git dir root's", func(t *testing.T, s *Service, root, others string) string {
			// The git dir is elsewhere, so .git at the top level, which
			// must be the worker's, is another path.
			repo, gitDir := filepath.Join(root, "repo"), filepath.Join(filepath.Dir(root), "x.git")
			mkdir(t, repo)
			gitCmd(t, repo, "init", "-q", "--separate-git-dir="+gitDir)
			write(t, filepath.Join(repo, "a"), []byte("a\n"))
			gitCmd(t, repo, "add", "a")
			gitCmd(t, repo, "commit", "-q", "-m", "first")
			fake(s, func(p string) bool { return p == gitDir }, rootOwned)
			return repo
		}, nil},
		{"config root's", func(t *testing.T, s *Service, root, others string) string {
			repo := filepath.Join(root, "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			fake(s, func(p string) bool { return p == filepath.Join(repo, ".git", "config") }, rootOwned)
			return repo
		}, nil},
		{"folder above with an ACL", func(t *testing.T, s *Service, root, others string) string {
			repo := filepath.Join(root, "acl", "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			groupWritable(t, filepath.Dir(repo))
			fake(s, func(p string) bool { return p == filepath.Dir(repo) }, func(m *fileMeta) { m.acl = true })
			return repo
		}, nil},
		{"config with an ACL", func(t *testing.T, s *Service, root, others string) string {
			repo := filepath.Join(root, "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			config := filepath.Join(repo, ".git", "config")
			groupWritable(t, config)
			fake(s, func(p string) bool { return p == config }, func(m *fileMeta) { m.acl = true })
			return repo
		}, nil},
		{"config through a link in a folder others can write", func(t *testing.T, s *Service, root, others string) string {
			// config -> others/hop -> safe/config: the last target is safe,
			// the middle link is not.
			repo := filepath.Join(root, "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			config := filepath.Join(repo, ".git", "config")
			real := moveAside(t, config, filepath.Join(filepath.Dir(root), "safe"))
			symlink(t, real, filepath.Join(others, "hop"))
			symlink(t, filepath.Join(others, "hop"), config)
			return repo
		}, nil},
		{"config through a relative link", func(t *testing.T, s *Service, root, others string) string {
			// Resolved against the link's own folder, the target is in
			// the folder others can write.
			repo := filepath.Join(root, "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			config := filepath.Join(repo, ".git", "config")
			moveAside(t, config, others)
			symlink(t, "../../../others/config", config)
			return repo
		}, nil},
		{"config through a name then ..", func(t *testing.T, s *Service, root, others string) string {
			// safe/d/../config is others/config to the kernel, since d is
			// a link into others, and safe/config once cleaned.
			repo := filepath.Join(root, "repo")
			newRepo(t, repo, map[string]string{"a": "a\n"})
			config := filepath.Join(repo, ".git", "config")
			safe := filepath.Join(filepath.Dir(root), "safe")
			mkdir(t, filepath.Join(others, "inner"))
			b, err := os.ReadFile(config)
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(safe, "config"), b)
			moveAside(t, config, others)
			symlink(t, filepath.Join(others, "inner"), filepath.Join(safe, "d"))
			symlink(t, safe+"/d/../config", config)
			return repo
		}, nil},
		{"config.worktree a link loop", plainRepo, func(t *testing.T, repo, others string) {
			// git reads config.worktree only with extensions.worktreeConfig,
			// so rev-parse does not trip on the loop; the check must.
			config := filepath.Join(repo, ".git", "config.worktree")
			safe := filepath.Join(filepath.Dir(filepath.Dir(repo)), "safe")
			mkdir(t, safe)
			symlink(t, filepath.Join(safe, "b"), filepath.Join(safe, "a"))
			symlink(t, filepath.Join(safe, "a"), filepath.Join(safe, "b"))
			symlink(t, filepath.Join(safe, "a"), config)
		}},
		{"config a dangling link into a sticky folder", plainRepo, func(t *testing.T, repo, others string) {
			// Anyone may create the missing target there.
			config := filepath.Join(repo, ".git", "config")
			if err := os.Remove(config); err != nil {
				t.Fatal(err)
			}
			chmod(t, others, 0o777|os.ModeSticky)
			symlink(t, filepath.Join(others, "config"), config)
		}},
		{"commondir writable by others", func(t *testing.T, s *Service, root, others string) string {
			wt := worktree(t, root)
			chmod(t, commondirOf(t, root), 0o666)
			return wt
		}, nil},
		{"commondir root's", func(t *testing.T, s *Service, root, others string) string {
			wt := worktree(t, root)
			commondir := commondirOf(t, root)
			fake(s, func(p string) bool { return p == commondir }, rootOwned)
			return wt
		}, nil},
		{"commondir through a link in a folder others can write", func(t *testing.T, s *Service, root, others string) string {
			wt := worktree(t, root)
			commondir := commondirOf(t, root)
			real := moveAside(t, commondir, filepath.Join(filepath.Dir(root), "safe"))
			symlink(t, real, filepath.Join(others, "hop"))
			symlink(t, filepath.Join(others, "hop"), commondir)
			return wt
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, workspace := testTree(t)
			others := filepath.Join(filepath.Dir(root), "others")
			mkdir(t, others)
			chmod(t, others, 0o777)
			git, calls := gitLogger(t)
			s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
			repo := tc.setup(t, s, root, others)
			markers := hostile(t, repo)
			if tc.late != nil {
				tc.late(t, repo, others)
			}
			refused(t, s, p, calls, markers, repo)
		})
	}
}

func plainRepo(t *testing.T, s *Service, root, others string) string {
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	return repo
}

// worktree makes a repository at root/main and a linked worktree of it at
// root/wt, and returns the worktree. Its commondir is written absolute, so
// it reads the same wherever the file is moved.
func worktree(t *testing.T, root string) string {
	t.Helper()
	main, wt := filepath.Join(root, "main"), filepath.Join(root, "wt")
	newRepo(t, main, map[string]string{"a": "a\n"})
	gitCmd(t, main, "worktree", "add", "-q", wt)
	write(t, commondirOf(t, root), []byte(filepath.Join(main, ".git")+"\n"))
	return wt
}

func commondirOf(t *testing.T, root string) string {
	return filepath.Join(root, "main", ".git", "worktrees", "wt", "commondir")
}

// The same chains, kept to folders only the worker can write, are fine:
// git has badges.
func TestGitAllowsSafeSymlinkChains(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	write(t, filepath.Join(repo, "new"), nil)
	safe := filepath.Join(filepath.Dir(root), "safe")
	config := filepath.Join(repo, ".git", "config")
	moveAside(t, config, safe)
	symlink(t, "config", filepath.Join(safe, "hop"))
	symlink(t, "../../../safe/hop", config)
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	if l, _, ferr := ask(t, s, p, listMsg("req_1", repo)); ferr != nil || l.GetGit().GetUnavailable() || entryByName(l, "new").GetGit() != untracked {
		t.Fatalf("git = %v, %v; want badges", l.GetGit(), ferr)
	}
}

// The common dir is pinned too. A linked worktree's commondir file names
// its common dir through a link in a folder others can write; the checks
// see where the link points, and git would read the file and follow the
// link again on every call. Here the link is repointed once the checks
// have begun, at a copy of the common dir whose config defines the clean
// filter: pinned, git keeps to the common dir that was checked.
func TestGitPinnedCallsKeepTheCheckedCommonDir(t *testing.T) {
	root, workspace := testTree(t)
	main, wt := filepath.Join(root, "main"), filepath.Join(root, "wt")
	newRepo(t, main, map[string]string{"a": "a\n"})
	gitCmd(t, main, "worktree", "add", "-q", wt)
	others := filepath.Join(filepath.Dir(root), "others")
	mkdir(t, others)
	chmod(t, others, 0o777)
	link := filepath.Join(others, "cdlink")
	symlink(t, filepath.Join(main, ".git"), link)
	write(t, filepath.Join(main, ".git", "worktrees", "wt", "commondir"), []byte(link+"\n"))
	// The planted common dir: a copy of the real one, armed.
	staged := filepath.Join(filepath.Dir(root), "staged")
	if out, err := exec.Command("cp", "-a", main, staged).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v %s", err, out)
	}
	markers := hostile(t, staged)
	write(t, filepath.Join(wt, ".gitattributes"), []byte("* filter=evil\n"))
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(filepath.Join(wt, "a"), future, future); err != nil {
		t.Fatal(err)
	}
	s, p := newService(t, Config{Roots: roots(t, root, workspace)})
	var once sync.Once
	s.meta = func(path string) (fileMeta, error) {
		once.Do(func() {
			// Swapped in by rename, as another user would.
			tmp := link + ".new"
			if err := os.Symlink(filepath.Join(staged, ".git"), tmp); err != nil {
				t.Error(err)
			}
			if err := os.Rename(tmp, link); err != nil {
				t.Error(err)
			}
		})
		return statMeta(path)
	}
	l, _, ferr := ask(t, s, p, listMsg("req_1", wt))
	if ferr != nil || l.GetGit().GetUnavailable() || l.GetGit().GetRepoRoot() != wt || entryByName(l, ".gitattributes").GetGit() != untracked {
		t.Fatalf("git = %v, %v; want the checked repository's badges", l.GetGit(), ferr)
	}
	if m := markers(); len(m) != 0 {
		t.Fatalf("the planted common dir's programs ran: %v", m)
	}
}
