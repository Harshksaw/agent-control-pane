//go:build unix

package executor_test

import (
	"context"
	"testing"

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

// The run user's clone: the agent committed one file and left another
// untracked. The run user commits the leftover in its clone before the
// fetch back, so both are on the branch and in the summary.
func TestRunUserEndReportSummarizesTheDiffWithLeftovers(t *testing.T) {
	ru, _ := fakeSudo(t)
	h := newHarness(t, withRunUser(ru))
	d := h.runUserDispatch("scenario:commit file=work.txt leave=left.txt")
	rec := h.runAs(d)
	e := rec.End
	if e.Outcome != executor.OutcomeSucceeded {
		t.Fatalf("end = %+v", e)
	}
	checkDiff(t, h.repo, e, 2)
	if got := gittest.Run(t, h.repo, "show", e.Branch+":left.txt"); got != "left.txt" {
		t.Fatalf("left.txt on the branch = %q", got)
	}
	if subject := gittest.Run(t, h.repo, "log", "-1", "--format=%s", e.Branch); subject != git.SnapshotMessage(d.ExecutionID) {
		t.Fatalf("the branch's last commit is %q, want the snapshot", subject)
	}
}

// A host worktree: the same, with the worker committing in its own
// worktree; the worktree is kept.
func TestHostEndReportSummarizesTheDiffWithLeftovers(t *testing.T) {
	h := newHarness(t)
	_, rec := h.run("scenario:commit file=work.txt leave=left.txt")
	e := rec.End
	if e.Outcome != executor.OutcomeSucceeded || e.Worktree == "" {
		t.Fatalf("end = %+v", e)
	}
	checkDiff(t, h.repo, e, 2)
	if status := gittest.Run(t, e.Worktree, "status", "--porcelain"); status != "" {
		t.Fatalf("the worktree still holds uncommitted work: %q", status)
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
