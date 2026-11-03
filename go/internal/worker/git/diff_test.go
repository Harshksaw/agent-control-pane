package git_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
)

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// A branch with every kind of change against its base: each shows in the
// canonical diff as git's patch format has it, a binary file marked
// without its content, and the summary counts them.
func TestDiffShowsEveryFileKind(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	long := strings.Repeat("a line that stays the same\n", 20)
	write(t, filepath.Join(repo, "modified.txt"), "one\ntwo\nthree\n", 0o644)
	write(t, filepath.Join(repo, "deleted.txt"), "gone\n", 0o644)
	write(t, filepath.Join(repo, "old-name.txt"), long, 0o644)
	write(t, filepath.Join(repo, "script.sh"), "#!/bin/sh\necho hi\n", 0o644)
	write(t, filepath.Join(repo, "image.bin"), "\x00\x01\x02binary", 0o644)
	if err := os.Symlink("modified.txt", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "base")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")

	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/exec_kinds")
	write(t, filepath.Join(repo, "added.txt"), "new\n", 0o644)
	write(t, filepath.Join(repo, "modified.txt"), "one\n2\nthree\nfour\n", 0o644)
	gittest.Run(t, repo, "rm", "-q", "deleted.txt")
	gittest.Run(t, repo, "mv", "old-name.txt", "new-name.txt")
	if err := os.Chmod(filepath.Join(repo, "script.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "image.bin"), "\x00\x09\x08other binary", 0o644)
	if err := os.Remove(filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("added.txt", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("README.md", filepath.Join(repo, "new-link")); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "every kind")
	head := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "main")

	var out bytes.Buffer
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/exec_kinds", &out)
	if err != nil {
		t.Fatal(err)
	}
	diff := out.String()
	for _, want := range []string{
		"diff --git a/added.txt b/added.txt\nnew file mode 100644\n",
		"diff --git a/deleted.txt b/deleted.txt\ndeleted file mode 100644\n",
		"-two\n+2\n three\n+four\n",
		"similarity index 100%\nrename from old-name.txt\nrename to new-name.txt\n",
		"diff --git a/script.sh b/script.sh\nold mode 100644\nnew mode 100755\n",
		"Binary files a/image.bin and b/image.bin differ\n",
		"diff --git a/link b/link\nindex ",
		"-modified.txt\n\\ No newline at end of file\n+added.txt\n\\ No newline at end of file\n",
		"diff --git a/new-link b/new-link\nnew file mode 120000\n",
	} {
		if !strings.Contains(diff, want) {
			t.Errorf("the diff lacks %q:\n%s", want, diff)
		}
	}
	if strings.Contains(diff, "other binary") {
		t.Error("the diff carries a binary file's content")
	}
	// Full object names: 40 hex digits on each side of an index line.
	if !strings.Contains(diff, "index 0000000000000000000000000000000000000000..") {
		t.Errorf("index lines are not full:\n%s", diff)
	}
	sum := sha256.Sum256(out.Bytes())
	if s.BaseCommit != base || s.HeadCommit != head || s.Bytes != int64(out.Len()) || s.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("summary = %+v; want base %s head %s, %d bytes", s, base, head, out.Len())
	}
	// added, modified, deleted, renamed, mode, binary, link, new link.
	if s.FilesChanged != 8 || s.LinesAdded != 5 || s.LinesDeleted != 3 {
		t.Fatalf("files %d, +%d -%d; want 8, +5 -3", s.FilesChanged, s.LinesAdded, s.LinesDeleted)
	}

	// The same two commits are the same bytes, and Summarize agrees.
	again, err := git.Summarize(ctx, repo, base, "ro/exec_kinds")
	if err != nil || again != s {
		t.Fatalf("Summarize = %+v, %v; want %+v", again, err, s)
	}
}

// Whatever the repository's config or attributes say, no driver, filter,
// fsmonitor or pager runs, and the output is the canonical one.
func TestDiffRunsNothingConfigured(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/exec_cfg")
	write(t, filepath.Join(repo, "README.md"), "hello\nworld\n", 0o644)
	gittest.Run(t, repo, "commit", "-q", "-am", "work")
	gittest.Run(t, repo, "checkout", "-q", "main")

	var plain bytes.Buffer
	want, err := git.Diff(ctx, repo, base, "refs/heads/ro/exec_cfg", &plain)
	if err != nil {
		t.Fatal(err)
	}

	marker := filepath.Join(t.TempDir(), "fired")
	cmd := "touch " + marker
	for _, kv := range [][2]string{
		{"core.fsmonitor", cmd}, {"diff.evil.command", cmd}, {"diff.evil.textconv", cmd},
		{"filter.evil.clean", cmd}, {"filter.evil.smudge", cmd}, {"core.pager", cmd}, {"pager.diff", cmd},
		{"diff.external", cmd}, {"diff.noprefix", "true"}, {"diff.context", "9"}, {"diff.renames", "copies"},
		{"core.abbrev", "7"}, {"diff.algorithm", "patience"}, {"color.diff", "always"},
	} {
		gittest.Run(t, repo, "config", kv[0], kv[1])
	}
	write(t, filepath.Join(repo, ".gitattributes"), "* diff=evil filter=evil -text\n", 0o644)
	write(t, filepath.Join(repo, ".git", "info", "attributes"), "* diff=evil\n", 0o644)
	t.Setenv("GIT_EXTERNAL_DIFF", cmd)
	t.Setenv("GIT_DIFF_OPTS", "--unified=9")

	var got bytes.Buffer
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/exec_cfg", &got)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a configured command ran")
	}
	// info/attributes is the repository owner's and still read: with
	// diff=evil and no driver it is ordinary text.
	if s.SHA256 != want.SHA256 || got.String() != plain.String() {
		t.Fatalf("the config changed the diff:\n%s\nwant:\n%s", got.String(), plain.String())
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

// A host execution's worktree: what is left uncommitted, untracked files
// included and ignored ones not, becomes one commit on its branch, with
// no filter run; a clean worktree and one on another branch get none.
func TestSnapshotCommitsLeftoverWork(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	write(t, filepath.Join(repo, ".gitignore"), "*.log\n", 0o644)
	gittest.Run(t, repo, "add", ".gitignore")
	gittest.Run(t, repo, "commit", "-q", "-m", "ignore logs")
	wt, err := git.AddWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt"), "ro/exec_snap", "main")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := git.Snapshot(ctx, wt.Dir, wt.Branch, "exec_snap"); err != nil || ok {
		t.Fatalf("clean worktree: Snapshot = %v, %v; want nothing committed", ok, err)
	}

	marker := filepath.Join(t.TempDir(), "fired")
	gittest.Run(t, repo, "config", "filter.evil.clean", "touch "+marker)
	gittest.Run(t, repo, "config", "core.fsmonitor", "touch "+marker)
	write(t, filepath.Join(wt.Dir, ".gitattributes"), "* filter=evil\n", 0o644)
	write(t, filepath.Join(wt.Dir, "README.md"), "changed\r\n", 0o644)
	write(t, filepath.Join(wt.Dir, "dir", "untracked.txt"), "new\n", 0o644)
	write(t, filepath.Join(wt.Dir, "debug.log"), "ignored\n", 0o644)

	ok, err := git.Snapshot(ctx, wt.Dir, wt.Branch, "exec_snap")
	if err != nil || !ok {
		t.Fatalf("Snapshot = %v, %v; want a commit", ok, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a configured filter or fsmonitor ran")
	}
	files := gittest.Run(t, repo, "diff", "--name-only", base, "ro/exec_snap")
	if files != ".gitattributes\n.gitignore\nREADME.md\ndir/untracked.txt" {
		t.Fatalf("the snapshot holds %q", files)
	}
	if got := gittest.Run(t, repo, "show", "ro/exec_snap:README.md"); got != "changed" { // trimmed
		t.Fatalf("README.md = %q", got)
	}
	if raw := gittest.Run(t, repo, "cat-file", "-s", "ro/exec_snap:README.md"); raw != "9" {
		t.Fatalf("README.md is %s bytes in the commit, want its 9 bytes as they are", raw)
	}
	msg := gittest.Run(t, repo, "log", "-1", "--format=%an <%ae> %s", "ro/exec_snap")
	if msg != git.SnapshotName+" <"+git.SnapshotEmail+"> "+git.SnapshotMessage("exec_snap") {
		t.Fatalf("snapshot commit = %q", msg)
	}

	// On another branch: left alone.
	gittest.Run(t, wt.Dir, "checkout", "-q", "-b", "elsewhere")
	write(t, filepath.Join(wt.Dir, "more.txt"), "more\n", 0o644)
	before := gittest.Run(t, repo, "rev-parse", "elsewhere")
	if ok, err := git.Snapshot(ctx, wt.Dir, wt.Branch, "exec_snap"); err != nil || ok {
		t.Fatalf("another branch: Snapshot = %v, %v; want nothing", ok, err)
	}
	if after := gittest.Run(t, repo, "rev-parse", "elsewhere"); after != before {
		t.Fatal("a snapshot landed on another branch")
	}
}
