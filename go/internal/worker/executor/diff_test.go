//go:build unix

package executor_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
)

// checkDiff compares the end report's summary with the canonical diff of
// the branch in the worker's repository now.
func checkDiff(t *testing.T, repo string, e *executor.EndReport, files int) {
	t.Helper()
	if e.Diff == nil {
		t.Fatalf("end report without a diff summary: %+v", e)
	}
	want, err := git.Summarize(context.Background(), repo, e.BaseCommit, e.Branch)
	if err != nil {
		t.Fatal(err)
	}
	got := *e.Diff
	if got.BaseCommit != want.BaseCommit || got.HeadCommit != want.HeadCommit || got.FilesChanged != want.FilesChanged ||
		got.LinesAdded != want.LinesAdded || got.LinesDeleted != want.LinesDeleted || got.Bytes != want.Bytes || got.SHA256 != want.SHA256 {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
	if got.FilesChanged != files || got.HeadCommit == got.BaseCommit || len(got.SHA256) != 64 {
		t.Fatalf("summary = %+v, want %d files on a new head", got, files)
	}
}

// promptSeen is the prompt the mock agent recorded in its committed file.
func promptSeen(t *testing.T, saw []string) string {
	t.Helper()
	for _, l := range saw {
		if q, ok := strings.CutPrefix(l, "prompt "); ok {
			p, err := strconv.Unquote(q)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
	}
	t.Fatalf("no prompt in %q", saw)
	return ""
}

// The run user's clone: the agent committed one file and left another
// untracked. Only the commit comes back; the worker ran no git in the
// clone after the agent started, as the run user or otherwise, and the
// agent was told to commit.
func TestRunUserEndReportSummarizesOnlyCommittedWork(t *testing.T) {
	ru, calls := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	task := "scenario:commit file=work.txt leave=left.txt"
	d := h.runUserDispatch(task)
	rec := h.runAs(d)
	e := rec.End
	if e.Outcome != executor.OutcomeSucceeded {
		t.Fatalf("end = %+v", e)
	}
	checkDiff(t, h.repo, e, 1)
	if out := gittest.Run(t, h.repo, "ls-tree", "--name-only", e.Branch); strings.Contains(out, "left.txt") {
		t.Fatalf("the uncommitted file came back: %q", out)
	}
	if p := promptSeen(t, agentSaw(t, h.repo, e.Branch, "work.txt")); p != task+"\n\n"+executor.CommitReminder {
		t.Fatalf("the agent's prompt = %q", p)
	}
	clone := filepath.Join(ru.RunsDir, d.ExecutionID, "repo")
	// The fetch back's upload-pack runs with pack limits the clone's own
	// config cannot override.
	var bounded bool
	for _, c := range sudoCalls(t, calls) {
		if slices.Contains(c, "upload-pack") {
			bounded = slices.Contains(c, "pack.threads=1") && slices.Contains(c, "pack.windowMemory=256m")
		}
	}
	if !bounded {
		t.Fatal("the fetch back's upload-pack runs without pack limits")
	}
	for _, c := range sudoCalls(t, calls) {
		// Only the clone's set-up (its clone, its remote's removal) and the
		// fetch back's upload-pack, all as the run user, name it.
		if slices.Contains(c, clone) && !slices.Contains(c, "clone") && !slices.Contains(c, "upload-pack") &&
			!slices.Equal(c[len(c)-3:], []string{"remote", "remove", "origin"}) {
			t.Fatalf("git ran in the agent's clone: %q", c)
		}
	}
}

// A host worktree: the same, and its leftovers stay in the worktree.
func TestHostEndReportSummarizesOnlyCommittedWork(t *testing.T) {
	h := newHarness(t)
	_, rec := h.run("scenario:commit file=work.txt leave=left.txt")
	e := rec.End
	if e.Outcome != executor.OutcomeSucceeded || e.Worktree == "" {
		t.Fatalf("end = %+v", e)
	}
	checkDiff(t, h.repo, e, 1)
	if status := gittest.Run(t, e.Worktree, "status", "--porcelain"); status != "?? left.txt" {
		t.Fatalf("worktree status %q, want left.txt left as it was", status)
	}
}

// Nothing done: the branch is at its base, and the summary says so.
func TestEndReportOfAnUnchangedBranch(t *testing.T) {
	h := newHarness(t)
	_, rec := h.run("scenario:reply chunks=1")
	e := rec.End
	if e.Diff == nil || e.Diff.HeadCommit != e.BaseCommit || e.Diff.FilesChanged != 0 || e.Diff.Bytes != 0 ||
		e.Diff.SHA256 != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("diff = %+v", e.Diff)
	}
}

// A summary git cannot make (here a repository with info/attributes)
// still names the head, without a sha256 to claim anything by.
//
// Here every one of the worker's diff slots is taken: the summary's wait
// for one is bounded by SummaryTimeout, so the end is not held up.
func TestEndReportNamesTheHeadWhenTheSummaryFails(t *testing.T) {
	h := newHarness(t, func(h *harness) { h.cfg.SummaryTimeout = 300 * time.Millisecond })
	for range git.DiffSlots {
		release, err := git.AcquireDiffSlot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	_, rec := h.run("scenario:commit file=work.txt")
	e := rec.End
	head := gittest.Run(t, h.repo, "rev-parse", e.Branch)
	if e.Diff == nil || e.Diff.BaseCommit != e.BaseCommit || e.Diff.HeadCommit != head || e.Diff.SHA256 != "" || head == e.BaseCommit || !e.Diff.OmittedIncomplete {
		t.Fatalf("diff = %+v, want base and head %s without a sha256, and a list that says it never ran", e.Diff, head)
	}
}

// A patch git cannot write costs the end report its sha256, not its list
// (D-068.4). A git in PATH fails the patch and calls every blob huge.
func TestEndReportKeepsTheListWhenThePatchFails(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shim := "#!/bin/sh\n" +
		"for a in \"$@\"; do case \"$a\" in\n" +
		"--full-index) echo 'Out of memory' >&2; exit 128;;\n" +
		"--batch-check) while read -r id; do echo \"$id blob 99999999999\"; done; exit 0;;\n" +
		"esac; done\n" +
		"exec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	h := newHarness(t)
	_, rec := h.run("scenario:commit file=work.txt")
	d := rec.End.Diff
	if d == nil || d.SHA256 != "" || d.HeadCommit == "" || d.OmittedIncomplete {
		t.Fatalf("diff = %+v, want a head, no sha256 and a whole list", d)
	}
	if len(d.OmittedFiles) != 1 || d.OmittedFiles[0].Path != "work.txt" || !d.OmittedFiles[0].Added {
		t.Fatalf("omitted = %+v, want work.txt", d.OmittedFiles)
	}
}

// The reminder is a paragraph of its own after the task, outside any code
// fence the task leaves open.
func TestPromptTextClosesAnOpenFence(t *testing.T) {
	for task, want := range map[string]string{
		"fix it":                              "fix it\n\n",
		"see:\n```go\nx := 1":                 "see:\n```go\nx := 1\n```\n\n",
		"a\n````\nb\n```\nstill open":         "a\n````\nb\n```\nstill open\n````\n\n",
		"done:\n```\ncode\n```":               "done:\n```\ncode\n```\n\n",
		"tilde:\n~~~\nx":                      "tilde:\n~~~\nx\n~~~\n\n",
		"    ```\nindented four is not fence": "    ```\nindented four is not fence\n\n",
	} {
		if got := executor.PromptText(task); got != want+executor.CommitReminder {
			t.Errorf("PromptText(%q) = %q", task, got)
		}
	}
}

// A fetch back that failed leaves the branch at its base while the agent's
// work is in the kept clone: the summary holds the base alone.
func TestRunUserEndReportClaimsNothingWhenTheFetchBackFails(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	rec := h.runAs(h.runUserDispatch("scenario:commit file=work.txt drop-branch=1"))
	e := rec.End
	if e.Worktree == "" || !sameSummaryBase(e.Diff, e.BaseCommit) {
		t.Fatalf("end = %+v, diff %+v; want the kept clone and the base alone", e, e.Diff)
	}
}

// sameSummaryBase says whether d is exactly the base-alone summary.
func sameSummaryBase(d *executor.DiffSummary, base string) bool {
	return d != nil && d.BaseCommit == base && d.HeadCommit == "" && d.FilesChanged == 0 &&
		d.LinesAdded == 0 && d.LinesDeleted == 0 && d.Bytes == 0 && d.SHA256 == "" && d.OmittedFiles == nil && d.OmittedIncomplete
}
