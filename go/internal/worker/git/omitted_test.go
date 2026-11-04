package git_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
)

// An added blob over the threshold is listed as omitted, with its size;
// one under it is not listed. The diff of both still shows the files as
// binary, and they are still counted and put in the sha256.
func TestDiffListsABigAddedFileAsOmitted(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	restore := git.SetOmitThreshold(int64(2) << 20) // tested in OmitThreshold below
	defer restore()

	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "start")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/omit-add")
	write(t, repo+"/down.txt", "hi\n", 0o644)
	write(t, repo+"/big.bin", strings.Repeat("\x00\x01", 1<<21), 0o644)   // 4 MiB, over
	write(t, repo+"/small.bin", strings.Repeat("\x00\x02", 1<<19), 0o644) // 1 MiB, under
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "add")

	var out bytes.Buffer
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/omit-add", &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Binary files /dev/null and b/big.bin differ") {
		t.Errorf("the diff does not mark big.bin:\n%s", out.String())
	}
	want := []git.OmittedFile{{Path: "big.bin", Bytes: int64(len(strings.Repeat("\x00\x01", 1<<21))), Added: true}}
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "big.bin" || s.Omitted[0].Bytes != want[0].Bytes || !s.Omitted[0].Added {
		t.Fatalf("omitted = %+v; want %+v", s.Omitted, want)
	}
	// Summarize, which the end report runs, lists the same file.
	sum, err := git.Summarize(ctx, repo, base, "ro/omit-add")
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Omitted) != 1 || sum.Omitted[0] != s.Omitted[0] {
		t.Fatalf("Summarize's omitted = %+v; want %+v", sum.Omitted, s.Omitted)
	}
}

// A deleted big file is listed too, with the blob it had at the base.
func TestDiffListsABigDeletedFileAsOmitted(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	restore := git.SetOmitThreshold(int64(2) << 20)
	defer restore()

	write(t, repo+"/gone.bin", strings.Repeat("\x00\x03", 1<<21), 0o644)
	write(t, repo+"/kept.bin", "\x00\x04\x00\x04\x00", 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "base")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/omit-del")
	gittest.Run(t, repo, "rm", "-q", "gone.bin")
	write(t, repo+"/added.txt", "x\n", 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "gone")

	var out bytes.Buffer
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/omit-del", &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Binary files a/gone.bin and /dev/null differ") {
		t.Errorf("the diff does not mark gone.bin:\n%s", out.String())
	}
	want := []git.OmittedFile{{Path: "gone.bin", Bytes: int64(len(strings.Repeat("\x00\x03", 1<<21))), Added: false}}
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "gone.bin" || s.Omitted[0].Bytes != want[0].Bytes || s.Omitted[0].Added {
		t.Fatalf("omitted = %+v; want %+v", s.Omitted, want)
	}
}

// A file the run rewrote (neither new nor deleted) is never listed, at
// any size: rewriting it is what the viewer is for.
func TestDiffDoesNotListAChangedBinaryFile(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	restore := git.SetOmitThreshold(int64(1) << 20)
	defer restore()

	write(t, repo+"/img.bin", strings.Repeat("\x0a\x0b", 1<<20), 0o644)
	write(t, repo+"/text.txt", "one\n", 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "base")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/omit-change")
	write(t, repo+"/img.bin", strings.Repeat("\x0a\x0c", (1<<20)+3), 0o644)
	write(t, repo+"/text.txt", "two\n", 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "rewrite")

	var out bytes.Buffer
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/omit-change", &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Binary files a/img.bin and b/img.bin differ") {
		t.Errorf("the diff does not mark img.bin:\n%s", out.String())
	}
	if len(s.Omitted) != 0 {
		t.Fatalf("omitted = %+v; want none", s.Omitted)
	}
}

// A quoted path (git's C-style quoting, over a control byte here) comes
// back unquoted in the list.
func TestDiffListsAQuotedPath(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	restore := git.SetOmitThreshold(int64(1) << 20)
	defer restore()

	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "start")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/omit-quote")
	name := repo + "/tab\tbig.bin" // the TAB is a control byte: git quotes the path
	write(t, name, strings.Repeat("\x00\x1e", 1<<20), 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "quoted")

	var out bytes.Buffer
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/omit-quote", &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"a/tab\tbig.bin"`) {
		t.Errorf("the diff does not quote the path:\n%s", out.String())
	}
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "tab\tbig.bin" {
		t.Fatalf("omitted = %+v; want the path unquoted", s.Omitted)
	}
}

// The third challenge pinned the real threshold: a file over 64 MiB is
// listed with the real limit in place. Written whole in one piece; the
// test runs only for its own git work.
func TestRealOmitThresholdListsA64MiBFile(t *testing.T) {
	if git.RealOmitThreshold() != 64<<20 {
		t.Fatalf("OmitThreshold = %d; want 67108864", git.RealOmitThreshold())
	}
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "start")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/omit-real")
	data := strings.Repeat("a", 65<<20)
	write(t, repo+"/huge.txt", data, 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "huge")

	var out bytes.Buffer
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/omit-real", &out)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "huge.txt" || s.Omitted[0].Bytes != int64(65<<20) {
		t.Fatalf("omitted = %+v; want huge.txt at 68157440 bytes", s.Omitted)
	}
	if !strings.Contains(out.String(), "Binary files /dev/null and b/huge.txt differ") {
		t.Errorf("the diff does not mark huge.txt:\n%.200s", out.String())
	}
}
