package git_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
)

// numstat is git's own count of the files changed and lines added and
// deleted between base and head.
func numstat(t *testing.T, repo, base, head string) (files int, added, deleted int64) {
	t.Helper()
	out := gittest.Run(t, repo, "-c", "core.bigFileThreshold=1m", "diff", "--numstat", "--find-renames=50%", base, head)
	for _, l := range strings.Split(out, "\n") {
		if l == "" {
			continue
		}
		f := strings.SplitN(l, "\t", 3)
		files++
		if a, err := strconv.ParseInt(f[0], 10, 64); err == nil {
			added += a
		}
		if d, err := strconv.ParseInt(f[1], 10, 64); err == nil {
			deleted += d
		}
	}
	return files, added, deleted
}

// branchWith commits files (path to content) on ro/exec_t, from main, and
// returns the base and the head.
func branchWith(t *testing.T, repo string, files map[string]string) (base, head string) {
	t.Helper()
	base = gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/exec_t")
	for p, c := range files {
		write(t, filepath.Join(repo, p), c, 0o644)
	}
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "work")
	head = gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "main")
	return base, head
}

func diffOf(t *testing.T, repo, base string) (string, git.DiffSummary) {
	t.Helper()
	var out bytes.Buffer
	s, err := git.Diff(context.Background(), repo, base, "refs/heads/ro/exec_t", &out)
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), s
}

// Content lines that look like a patch's own headers are counted as the
// content they are.
func TestDiffCountsLinesThatLookLikeHeaders(t *testing.T) {
	repo := gittest.NewRepo(t)
	base, head := branchWith(t, repo, map[string]string{
		"tricky.txt": "++ not a header\n-- nor this\ndiff --git a/x b/x\n@@ -1 +1 @@\n",
		"README.md":  "hello\n+++ b/README.md\n",
	})
	_, s := diffOf(t, repo, base)
	if files, added, deleted := numstat(t, repo, base, head); s.FilesChanged != files || s.LinesAdded != added || s.LinesDeleted != deleted {
		t.Fatalf("counts %d +%d -%d, numstat %d +%d -%d", s.FilesChanged, s.LinesAdded, s.LinesDeleted, files, added, deleted)
	}
}

// Whatever the repository's config or its working tree's attributes say,
// no driver, filter, fsmonitor or pager runs, and the output is the
// canonical one.
func TestDiffRunsNothingConfigured(t *testing.T) {
	repo := gittest.NewRepo(t)
	base, _ := branchWith(t, repo, map[string]string{"README.md": "hello\nworld\n"})
	plain, want := diffOf(t, repo, base)

	marker := filepath.Join(t.TempDir(), "fired")
	cmd := "touch " + marker
	for _, kv := range [][2]string{
		{"core.fsmonitor", cmd}, {"diff.evil.command", cmd}, {"diff.evil.textconv", cmd}, {"diff.evil.binary", "true"},
		{"filter.evil.clean", cmd}, {"filter.evil.smudge", cmd}, {"core.pager", cmd}, {"pager.diff", cmd},
		{"diff.external", cmd}, {"diff.noprefix", "true"}, {"diff.context", "9"}, {"diff.renames", "copies"},
		{"core.abbrev", "7"}, {"diff.algorithm", "patience"}, {"color.diff", "always"},
		{"core.bigFileThreshold", "1"},
	} {
		gittest.Run(t, repo, "config", kv[0], kv[1])
	}
	write(t, filepath.Join(repo, ".gitattributes"), "* diff=evil filter=evil -text\n", 0o644)
	t.Setenv("GIT_EXTERNAL_DIFF", cmd)
	t.Setenv("GIT_DIFF_OPTS", "--unified=9")

	got, s := diffOf(t, repo, base)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a configured command ran")
	}
	if s.SHA256 != want.SHA256 || got != plain {
		t.Fatalf("the config changed the diff:\n%s\nwant:\n%s", got, plain)
	}
}

// The working tree's .gitattributes counts for nothing: its "-diff" would
// turn every file binary unless the attributes come from the empty tree
// (--attr-source).
func TestDiffIgnoresTheWorkingTreesAttributes(t *testing.T) {
	repo := gittest.NewRepo(t)
	base, _ := branchWith(t, repo, map[string]string{"README.md": "hello\nworld\n"})
	write(t, filepath.Join(repo, ".gitattributes"), "* -diff\n", 0o644)
	got, _ := diffOf(t, repo, base)
	if strings.Contains(got, "Binary files") || !strings.Contains(got, "+world\n") {
		t.Fatalf("the working tree's attributes changed the diff:\n%s", got)
	}
}

// The source's info/attributes, which git reads whatever the attribute
// source, is never read: the diff runs in a scratch repository on the
// source's objects. A repository that uses it (git-annex does) diffs as
// any other.
func TestDiffIgnoresTheRepositorysInfoAttributes(t *testing.T) {
	repo := gittest.NewRepo(t)
	base, _ := branchWith(t, repo, map[string]string{"README.md": "hello\nworld\n"})
	want, _ := diffOf(t, repo, base)
	gittest.Run(t, repo, "config", "diff.evil.binary", "true")
	write(t, filepath.Join(repo, ".git", "info", "attributes"), "* diff=evil\n", 0o644)
	if got, _ := diffOf(t, repo, base); got != want {
		t.Fatalf("info/attributes changed the diff:\n%s\nwant:\n%s", got, want)
	}
	write(t, filepath.Join(repo, ".git", "info", "attributes"), "* -diff\n", 0o644)
	if got, _ := diffOf(t, repo, base); got != want {
		t.Fatalf("info/attributes changed the diff:\n%s\nwant:\n%s", got, want)
	}
}

// A worktree's path finds the objects in its common directory.
func TestDiffFromAWorktree(t *testing.T) {
	repo := gittest.NewRepo(t)
	base, _ := branchWith(t, repo, map[string]string{"README.md": "hello\nworld\n"})
	want, _ := diffOf(t, repo, base)
	wt, err := git.AddWorktree(context.Background(), repo, filepath.Join(t.TempDir(), "wt"), "ro/exec_wt", "main")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := git.Diff(context.Background(), wt.Dir, base, "refs/heads/ro/exec_t", &out); err != nil || out.String() != want {
		t.Fatalf("from the worktree: %v\n%s\nwant:\n%s", err, out.String(), want)
	}
}

// Every git that writes a diff takes one of the worker's DiffSlots, and
// waits for one only while its context lasts.
func TestDiffWaitsForASlot(t *testing.T) {
	repo := gittest.NewRepo(t)
	base, _ := branchWith(t, repo, map[string]string{"README.md": "hello\nworld\n"})
	var held []func()
	for range git.DiffSlots {
		release, err := git.AcquireDiffSlot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, release)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := git.Summarize(ctx, repo, base, "ro/exec_t"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("with every slot taken: err = %v, want the wait to time out", err)
	}
	held[0]()
	held[0]() // harmless
	if _, err := git.Summarize(context.Background(), repo, base, "ro/exec_t"); err != nil {
		t.Fatalf("with a slot free: %v", err)
	}
	for _, r := range held[1:] {
		r()
	}
}

// refs/replace/ cannot make the branch show other content.
func TestDiffIgnoresReplaceRefs(t *testing.T) {
	repo := gittest.NewRepo(t)
	base, head := branchWith(t, repo, map[string]string{"README.md": "hello\nreal\n"})
	want, _ := diffOf(t, repo, base)
	gittest.Run(t, repo, "checkout", "-q", "-b", "decoy", base)
	write(t, filepath.Join(repo, "README.md"), "hello\ndecoy\n", 0o644)
	gittest.Run(t, repo, "commit", "-q", "-am", "decoy")
	decoy := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "main")
	gittest.Run(t, repo, "replace", head, decoy)
	if got, _ := diffOf(t, repo, base); got != want {
		t.Fatalf("a replace ref changed the diff:\n%s\nwant:\n%s", got, want)
	}
}

// A text file over 1 MiB shows as binary: git's diff of a large blob takes
// many times its size in memory.
func TestDiffShowsALargeTextFileAsBinary(t *testing.T) {
	repo := gittest.NewRepo(t)
	big := strings.Repeat("a text line of the large file\n", (2<<20)/30)
	small := strings.Repeat("a text line\n", 1000)
	base, _ := branchWith(t, repo, map[string]string{"big.txt": big, "small.txt": small})
	got, s := diffOf(t, repo, base)
	if !strings.Contains(got, "Binary files /dev/null and b/big.txt differ\n") || strings.Contains(got, "+a text line of the large file") ||
		!strings.Contains(got, "+a text line\n") || s.FilesChanged != 2 || s.LinesAdded != 1000 {
		t.Fatalf("summary %+v, diff of %d bytes", s, len(got))
	}
}

// On Linux the git that writes a diff runs under an address-space limit.
func TestDiffRunsUnderAMemoryLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("RLIMIT_AS is set on Linux only")
	}
	repo := gittest.NewRepo(t)
	base, _ := branchWith(t, repo, map[string]string{"a.txt": strings.Repeat("line\n", 150000)})
	defer git.SetMemoryLimitForTest(16 << 20)()
	if _, err := git.Summarize(context.Background(), repo, base, "ro/exec_t"); err == nil {
		t.Fatal("a diff ran in 16 MiB of address space: the limit is not applied")
	}
}

// The limit is 1 GiB, and it is set before git runs: a program started the
// way the diff's git is sees it from its first instruction.
func TestDiffMemoryLimitIsSetBeforeExec(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("RLIMIT_AS is set on Linux only")
	}
	if git.MemoryLimit() != 1<<30 {
		t.Fatalf("limit %d, want 1 GiB", git.MemoryLimit())
	}
	for range 5 {
		cmd, err := git.LimitedCommandForTest(context.Background(), git.MemoryLimit(), "cat", "/proc/self/limits")
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		want := strconv.FormatUint(git.MemoryLimit(), 10)
		var line string
		for _, l := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(l, "Max address space") {
				line = l
			}
		}
		if f := strings.Fields(line); len(f) < 5 || f[3] != want || f[4] != want {
			t.Fatalf("the program saw %q, want %s", line, want)
		}
	}
}

// git's environment is built from an allowlist: none of the worker's
// credentials, sockets or GIT_ variables reach it.
func TestDiffEnvironmentIsAnAllowlist(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	t.Setenv("GH_TOKEN", "gh-secret")
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret")
	t.Setenv("GIT_DIR", "/elsewhere")
	t.Setenv("GIT_EXTERNAL_DIFF", "evil")
	allowed := map[string]bool{"PATH": true, "HOME": true, "TMPDIR": true, "GIT_CONFIG_NOSYSTEM": true, "GIT_CONFIG_GLOBAL": true,
		"GIT_ATTR_NOSYSTEM": true, "GIT_NO_REPLACE_OBJECTS": true, "GIT_TERMINAL_PROMPT": true, "GIT_PAGER": true, "PAGER": true,
		"LC_ALL": true, "GIT_OPTIONAL_LOCKS": true}
	for _, kv := range git.HardenedEnvForTest() {
		k, _, _ := strings.Cut(kv, "=")
		if !allowed[k] {
			t.Errorf("git gets %s", kv)
		}
	}
}

func TestDiffWithoutTheBranch(t *testing.T) {
	repo := gittest.NewRepo(t)
	_, err := git.Summarize(context.Background(), repo, "HEAD", "ro/exec_missing")
	if !errors.Is(err, git.ErrNoBranch) {
		t.Fatalf("err = %v, want ErrNoBranch", err)
	}
	if _, err := git.Head(context.Background(), repo, "ro/exec_missing"); !errors.Is(err, git.ErrNoBranch) {
		t.Fatalf("Head err = %v, want ErrNoBranch", err)
	}
}
