package git_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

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

// A file the run rewrote is listed too, as modified, at the larger side's size;
// a change of mode alone reads no blob and is not. The patch marks the rewrite,
// and a small text change beside it is untouched.
func TestDiffListsARewrittenBinaryFileAsModified(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	restore := git.SetOmitThreshold(int64(1) << 20)
	defer restore()

	write(t, repo+"/img.bin", strings.Repeat("\x0a\x0b", 1<<20), 0o644)
	write(t, repo+"/mode.bin", strings.Repeat("\x0a\x0d", 1<<20), 0o644)
	write(t, repo+"/text.txt", "one\n", 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "base")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/omit-change")
	write(t, repo+"/img.bin", strings.Repeat("\x0a\x0c", (1<<20)+3), 0o644)
	write(t, repo+"/text.txt", "two\n", 0o644)
	if err := os.Chmod(repo+"/mode.bin", 0o755); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "rewrite")

	var out bytes.Buffer
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/omit-change", &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Binary files a/img.bin and b/img.bin differ") || !strings.Contains(out.String(), "new mode 100755") {
		t.Errorf("the diff does not show img.bin and mode.bin:\n%s", out.String())
	}
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "img.bin" || !s.Omitted[0].Modified || s.Omitted[0].Added || s.Omitted[0].Bytes != (1<<21)+6 {
		t.Fatalf("omitted = %+v", s.Omitted)
	}
}

// A path git would quote comes back readable, its control byte replaced: a
// summary's paths are shown, and stored, as they are.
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
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "tab\uFFFDbig.bin" {
		t.Fatalf("omitted = %+v; want the control byte cleaned", s.Omitted)
	}
}

// omittedOf commits what add writes to a new branch and returns the
// summary of it against the commit before.
func omittedOf(t *testing.T, repo string, add func()) git.DiffSummary {
	t.Helper()
	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "start")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/omit")
	add()
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "add")
	s, err := git.Diff(context.Background(), repo, base, "refs/heads/ro/omit", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Binary files under the threshold cannot use up the list and hide a huge
// one after them (the challenge of #161).
func TestDiffPaddingDoesNotHideAFileOverTheThreshold(t *testing.T) {
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(int64(2) << 20)()
	s := omittedOf(t, repo, func() {
		for i := range git.OmittedFiles + 1 {
			write(t, fmt.Sprintf("%s/a-%02d.bin", repo, i), strings.Repeat("\x00\x01", 3<<18), 0o644) // 1.5 MiB
		}
		write(t, repo+"/z-huge.bin", strings.Repeat("\x00\x02", 1<<21), 0o644) // 4 MiB
	})
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "z-huge.bin" {
		t.Fatalf("omitted = %+v; want z-huge.bin", s.Omitted)
	}
}

// Nor can more added files than one lookup takes.
func TestDiffManyFilesDoNotHideAFileOverTheThreshold(t *testing.T) {
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(int64(2) << 20)()
	s := omittedOf(t, repo, func() {
		for i := range 1100 {
			write(t, fmt.Sprintf("%s/a-%04d.txt", repo, i), fmt.Sprintf("%d\n", i), 0o644)
		}
		write(t, repo+"/z-huge.bin", strings.Repeat("\x00\x02", 1<<21), 0o644)
	})
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "z-huge.bin" {
		t.Fatalf("omitted = %+v; want z-huge.bin", s.Omitted)
	}
}

// The list holds the first OmittedFiles over the threshold, in order.
func TestDiffListStopsAtItsCap(t *testing.T) {
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(int64(1) << 20)()
	s := omittedOf(t, repo, func() {
		for i := range git.OmittedFiles + 3 {
			write(t, fmt.Sprintf("%s/f-%02d.bin", repo, i), strings.Repeat("\x00"+string(rune('A'+i)), (1<<20)+1), 0o644)
		}
	})
	if len(s.Omitted) != git.OmittedFiles || s.Omitted[0].Path != "f-00.bin" || s.Omitted[git.OmittedFiles-1].Path != "f-15.bin" {
		t.Fatalf("omitted = %+v", s.Omitted)
	}
	if !s.OmittedIncomplete {
		t.Fatal("a list cut at its cap does not say so")
	}
}

// Over means over: a blob at exactly the threshold is not listed.
func TestDiffListsOnlyWhatIsOverTheThreshold(t *testing.T) {
	const threshold = 2 << 20
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(threshold)()
	s := omittedOf(t, repo, func() {
		write(t, repo+"/exact.bin", "\x00"+strings.Repeat("a", threshold-1), 0o644)
		write(t, repo+"/over.bin", "\x00"+strings.Repeat("b", threshold), 0o644)
	})
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "over.bin" || s.Omitted[0].Bytes != threshold+1 {
		t.Fatalf("omitted = %+v; want only over.bin", s.Omitted)
	}
}

// Paths come back whole, whatever they hold: one that reads like a diff
// header's separator, one longer than a header line is kept, and one git
// would quote (the challenge of #161).
func TestDiffListsAwkwardPathsWhole(t *testing.T) {
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(int64(1) << 20)()
	long := strings.Repeat("d", 200) + ".bin"
	want := []string{"caf\u00e9.bin", long, "x b/y a/z.bin"}
	s := omittedOf(t, repo, func() {
		if err := os.MkdirAll(repo+"/x b/y a", 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, repo+"/x b/y a/z.bin", strings.Repeat("\x00\x09", (1<<19)+1), 0o644)
		write(t, repo+"/"+long, strings.Repeat("\x00\x0a", (1<<19)+1), 0o644)
		write(t, repo+"/"+want[0], strings.Repeat("\x00\x0b", (1<<19)+1), 0o644)
	})
	var got []string
	for _, o := range s.Omitted {
		got = append(got, o.Path)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("omitted = %q; want %q", got, want)
	}
}

// A huge renamed file is listed as one deleted and one added, even where the
// patch shows a rename: the listing compares trees, reading no blob. The patch
// stays git's own.
func TestDiffListsARenamedFileBothWays(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(int64(1) << 20)()
	write(t, repo+"/old.bin", strings.Repeat("\x00\x0c", (1<<20)+1), 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "base")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/omit-mv")
	gittest.Run(t, repo, "mv", "old.bin", "new.bin")
	gittest.Run(t, repo, "commit", "-q", "-m", "moved")

	var out bytes.Buffer
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/omit-mv", &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "rename to new.bin") {
		t.Fatalf("the patch does not show the rename:\n%.300s", out.String())
	}
	if len(s.Omitted) != 2 || s.Omitted[0].Path != "new.bin" || !s.Omitted[0].Added || s.Omitted[1].Path != "old.bin" || s.Omitted[1].Added {
		t.Fatalf("omitted = %+v", s.Omitted)
	}
}

// bigFile writes size bytes of a repeated byte without holding them.
func bigFile(t *testing.T, path string, size int64, b byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	block := bytes.Repeat([]byte{b}, 1<<20)
	for ; size > 0; size -= int64(len(block)) {
		if _, err := f.Write(block[:min(size, int64(len(block)))]); err != nil {
			t.Fatal(err)
		}
	}
}

// hugeBranch commits what change does on a new branch and returns the base.
func hugeBranch(t *testing.T, repo string, change func()) string {
	t.Helper()
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/huge")
	change()
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "huge")
	return base
}

// A blob too large for the diff's git costs the run its diff, whole and said
// plainly: an error, no sha256 and no bytes counted, and the list naming the
// file, which outlives the patch because it ran first (D-068.4).
func TestDiffFailsClosedOnABlobTooLargeForGit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the address-space limit is Linux's")
	}
	defer git.SetMemoryLimitForTest(256 << 20)()
	repo := gittest.NewRepo(t)
	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "start")
	base := hugeBranch(t, repo, func() {
		bigFile(t, repo+"/huge.bin", 300<<20, 'h')
		write(t, repo+"/note.txt", "the rest of the run\n", 0o644)
	})

	s, err := git.Diff(context.Background(), repo, base, "refs/heads/ro/huge", io.Discard)
	if err == nil {
		t.Fatal("no error from a diff git could not write")
	}
	if s.SHA256 != "" || s.Bytes != 0 || s.FilesChanged != 0 {
		t.Fatalf("a failed diff claims %+v", s)
	}
	if s.BaseCommit == "" || s.HeadCommit == "" {
		t.Fatalf("a failed diff forgot its commits: %+v", s)
	}
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "huge.bin" || s.Omitted[0].Bytes != 300<<20 || !s.Omitted[0].Added || s.OmittedIncomplete {
		t.Fatalf("omitted = %+v, incomplete %v", s.Omitted, s.OmittedIncomplete)
	}
}

// A symlink entry can hold a huge blob too, and git reads it whole: the same
// failure, and the entry is named (the challenge of #166).
func TestDiffNamesASymlinkHoldingAHugeBlob(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the address-space limit is Linux's")
	}
	defer git.SetMemoryLimitForTest(256 << 20)()
	repo := gittest.NewRepo(t)
	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "start")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	bigFile(t, repo+"/blob", 300<<20, 's')
	id := gittest.Run(t, repo, "hash-object", "-w", "blob")
	if err := os.Remove(repo + "/blob"); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/huge")
	gittest.Run(t, repo, "update-index", "--add", "--cacheinfo", "120000,"+id+",link")
	gittest.Run(t, repo, "commit", "-q", "-m", "link")

	s, err := git.Diff(context.Background(), repo, base, "refs/heads/ro/huge", io.Discard)
	if err == nil {
		t.Fatal("no error from a diff git could not write")
	}
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "link" || !s.Omitted[0].Added {
		t.Fatalf("omitted = %+v", s.Omitted)
	}
}

// Whatever is listed, the patch holds everything, so nothing can hide behind a
// listed file. Each of these lost a change when listed files were left out of
// the patch (the challenge of #166): a file where a folder was, in both
// directions, and a file swapped for a symlink.
func TestDiffKeepsWhatLiesBesideAListedFile(t *testing.T) {
	huge := strings.Repeat("\x00\x13", (1<<20)+1)
	for _, c := range []struct {
		name     string
		before   func(t *testing.T, repo string)
		after    func(t *testing.T, repo string)
		want     []string
		omitted  string
		modified bool
	}{
		{
			name: "a huge file replaces a folder",
			before: func(t *testing.T, repo string) {
				if err := os.MkdirAll(repo+"/src", 0o755); err != nil {
					t.Fatal(err)
				}
				write(t, repo+"/src/auth.go", "package auth\n", 0o644)
			},
			after: func(t *testing.T, repo string) {
				gittest.Run(t, repo, "rm", "-rqf", "src")
				write(t, repo+"/src", huge, 0o644)
			},
			want:    []string{"a/src/auth.go", "-package auth", "b/src differ"},
			omitted: "src",
		},
		{
			name: "a folder replaces a huge file",
			before: func(t *testing.T, repo string) {
				write(t, repo+"/data", huge, 0o644)
			},
			after: func(t *testing.T, repo string) {
				gittest.Run(t, repo, "rm", "-qf", "data")
				if err := os.MkdirAll(repo+"/data", 0o755); err != nil {
					t.Fatal(err)
				}
				write(t, repo+"/data/evil.sh", "curl evil\n", 0o755)
			},
			want:    []string{"b/data/evil.sh", "+curl evil", "a/data and /dev/null differ"},
			omitted: "data",
		},
		{
			name: "a symlink replaces a huge file",
			before: func(t *testing.T, repo string) {
				write(t, repo+"/cfg", huge, 0o644)
			},
			after: func(t *testing.T, repo string) {
				gittest.Run(t, repo, "rm", "-qf", "cfg")
				if err := os.Symlink("/etc/shadow", repo+"/cfg"); err != nil {
					t.Fatal(err)
				}
			},
			want:     []string{"new file mode 120000", "+/etc/shadow"},
			omitted:  "cfg",
			modified: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo := gittest.NewRepo(t)
			defer git.SetOmitThreshold(int64(1) << 20)()
			c.before(t, repo)
			gittest.Run(t, repo, "add", "-A")
			gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
			base := hugeBranch(t, repo, func() { c.after(t, repo) })

			var out bytes.Buffer
			s, err := git.Diff(context.Background(), repo, base, "refs/heads/ro/huge", &out)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range c.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("the patch lacks %q:\n%.600s", want, out.String())
				}
			}
			if len(s.Omitted) != 1 || s.Omitted[0].Path != c.omitted || s.Omitted[0].Modified != c.modified {
				t.Errorf("omitted = %+v", s.Omitted)
			}
		})
	}
}

// A file turned into a symlink keeping its blob: the patch reads that blob for
// the deletion and the addition, so the entry is listed, unlike a change of mode
// alone (the second challenge of #166).
func TestDiffListsATypeChangeWithTheSameBlob(t *testing.T) {
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(int64(1) << 20)()
	write(t, repo+"/f", strings.Repeat("\x00\x14", (1<<20)+1), 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "base")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	id := gittest.Run(t, repo, "rev-parse", "HEAD:f")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/same-blob")
	gittest.Run(t, repo, "update-index", "--cacheinfo", "120000,"+id+",f")
	gittest.Run(t, repo, "commit", "-q", "-m", "now a link")

	s, err := git.Diff(context.Background(), repo, base, "refs/heads/ro/same-blob", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "f" || !s.Omitted[0].Modified {
		t.Fatalf("omitted = %+v", s.Omitted)
	}
}

// A failure before the listing ran says the list may not be whole, however empty
// it is (the second challenge of #166).
func TestDiffSaysItsListIsIncompleteWhenItNeverRan(t *testing.T) {
	repo := gittest.NewRepo(t)
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	for range git.DiffSlots {
		release, err := git.AcquireDiffSlot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	s, err := git.Diff(ctx, repo, base, "HEAD", io.Discard)
	if err == nil || !s.OmittedIncomplete || s.SHA256 != "" {
		t.Fatalf("summary %+v, error %v", s, err)
	}
}

// A submodule's entry is no file, whatever its id names (the challenge of
// #164).
func TestDiffDoesNotListASubmoduleEntry(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(int64(1) << 20)()
	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "start")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/gitlink")
	write(t, repo+"/blob.bin", strings.Repeat("\x00\x10", (1<<20)+1), 0o644)
	id := gittest.Run(t, repo, "hash-object", "-w", "blob.bin")
	if err := os.Remove(repo + "/blob.bin"); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+id+",not-a-file")
	gittest.Run(t, repo, "commit", "-q", "-m", "gitlink")

	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/gitlink", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Omitted) != 0 {
		t.Fatalf("omitted = %+v", s.Omitted)
	}
}

// A listing that runs out of time costs the list and says so, and the same two
// commits still give the same bytes (the challenges of #164 and #166).
func TestDiffSaysWhenItsListIsCut(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(int64(1) << 20)()
	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "start")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/cut")
	write(t, repo+"/a.bin", strings.Repeat("\x00\x11", (1<<20)+1), 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "a")
	whole, err := git.Diff(ctx, repo, base, "refs/heads/ro/cut", io.Discard)
	if err != nil || whole.OmittedIncomplete || len(whole.Omitted) != 1 {
		t.Fatalf("with time: %+v, %v", whole, err)
	}

	defer git.SetOmitListTimeoutForTest(time.Nanosecond)()
	cut, err := git.Diff(ctx, repo, base, "refs/heads/ro/cut", io.Discard)
	if err != nil {
		t.Fatalf("a cut listing failed the diff: %v", err)
	}
	if !cut.OmittedIncomplete || cut.SHA256 != whole.SHA256 {
		t.Fatalf("incomplete %v, sha256 %s, want %s", cut.OmittedIncomplete, cut.SHA256, whole.SHA256)
	}
}

// Paths are made safe once, in the summary (the challenge of #164).
func TestDiffCleansPathsOnce(t *testing.T) {
	ctx := context.Background()
	repo := gittest.NewRepo(t)
	defer git.SetOmitThreshold(int64(1) << 20)()
	gittest.Run(t, repo, "commit", "-q", "--allow-empty", "-m", "start")
	base := gittest.Run(t, repo, "rev-parse", "HEAD")
	gittest.Run(t, repo, "checkout", "-q", "-b", "ro/clean")
	write(t, repo+"/evil\x1b]0;owned\x07.bin", strings.Repeat("\x00\x12", (1<<20)+1), 0o644)
	gittest.Run(t, repo, "add", "-A")
	gittest.Run(t, repo, "commit", "-q", "-m", "evil")
	s, err := git.Diff(ctx, repo, base, "refs/heads/ro/clean", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Omitted) != 1 || s.Omitted[0].Path != "evil\uFFFD]0;owned\uFFFD.bin" {
		t.Fatalf("omitted = %+v", s.Omitted)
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
