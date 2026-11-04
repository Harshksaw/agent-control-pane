package git_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	// The counts, taken from the patch in the same git run, are git's own.
	if files, added, deleted := numstat(t, repo, base, head); s.FilesChanged != files || s.LinesAdded != added || s.LinesDeleted != deleted {
		t.Fatalf("counts %d +%d -%d, numstat %d +%d -%d", s.FilesChanged, s.LinesAdded, s.LinesDeleted, files, added, deleted)
	}

	// The same two commits are the same bytes, and Summarize agrees.
	again, err := git.Summarize(ctx, repo, base, "ro/exec_kinds")
	if err != nil || again.BaseCommit != s.BaseCommit || again.HeadCommit != s.HeadCommit || again.Bytes != s.Bytes ||
		again.SHA256 != s.SHA256 || len(again.Omitted) != len(s.Omitted) {
		t.Fatalf("Summarize = %+v, %v; want %+v", again, err, s)
	}
}
