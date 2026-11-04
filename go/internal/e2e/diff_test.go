//go:build unix

package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
)

// Run diffs (plan task A10) end to end: a run of the mock agent commits a
// file and leaves another uncommitted, which does not come back; its end report records the diff
// summary; the owner reads the diff over HTTP, pulled through the real
// control plane from the real worker and checked against that summary;
// another account gets 404; a branch moved since is a 409 the owner can
// override; an offline worker is a clear 409.
func TestRunDiffOverTheAPI(t *testing.T) {
	s := newRunsSetup(t, setupOpts{})
	u := s.owner

	var run apiRun
	if code := u.call(http.MethodPost, "/api/v1/runs", map[string]any{
		"worker_id": s.w.proc.ID, "agent_type": execution.MockAgentType, "repo_path": s.repo, "base_ref": "main",
		"task": "scenario:commit file=work.txt leave=left.txt", "wall_clock_seconds": 60,
	}, &run); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	var got struct {
		State     string `json:"state"`
		Execution struct {
			Branch       *string `json:"branch"`
			WorktreePath *string `json:"worktree_path"`
			Diff         *struct {
				BaseCommit   string `json:"base_commit"`
				HeadCommit   string `json:"head_commit"`
				FilesChanged int    `json:"files_changed"`
				LinesAdded   int    `json:"lines_added"`
				Bytes        int64  `json:"bytes"`
				SHA256       string `json:"sha256"`
			} `json:"diff"`
		} `json:"execution"`
	}
	waitFor(t, 30*time.Second, "the run to end", func() bool {
		u.call(http.MethodGet, "/api/v1/runs/"+run.ID, nil, &got)
		return got.State == "ended"
	})
	rec := got.Execution.Diff
	if rec == nil || rec.FilesChanged != 1 || rec.HeadCommit == rec.BaseCommit || len(rec.SHA256) != 64 || got.Execution.Branch == nil {
		t.Fatalf("the run's diff summary = %+v", rec)
	}
	path := "/api/v1/runs/" + run.ID + "/diff"

	resp := u.request(http.MethodGet, path, nil)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	sum := sha256.Sum256(body)
	h := resp.Header
	if resp.StatusCode != http.StatusOK || h.Get("Content-Type") != "text/x-diff" ||
		h.Get(runs.HeaderDiffCheck) != "matches" || h.Get(runs.HeaderDiffTruncated) != "false" ||
		h.Get(runs.HeaderDiffSHA256) != rec.SHA256 || hex.EncodeToString(sum[:]) != rec.SHA256 ||
		int64(len(body)) != rec.Bytes || h.Get(runs.HeaderDiffHeadCommit) != rec.HeadCommit {
		t.Fatalf("GET diff = %d %v\n%s", resp.StatusCode, h, body)
	}
	if !strings.Contains(string(body), "diff --git a/work.txt b/work.txt\nnew file mode 100644\n") || strings.Contains(string(body), "diff --git a/left.txt") {
		t.Errorf("the diff must hold the committed file and not the one left uncommitted:\n%s", body)
	}
	if h.Get("Content-Security-Policy") != "sandbox" || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") {
		t.Errorf("headers %v", h)
	}

	// Another account: not found, as every route of a run it does not own.
	if _, err := s.cp.stack.Accounts.CreateAccount(context.Background(), "second@example.com", password); err != nil {
		t.Fatal(err)
	}
	other := (&controlPlane{URL: s.cp.URL, stack: s.cp.stack}).logIn(t, "second@example.com")
	if code, p := problemOf(t, other, path); code != http.StatusNotFound || p != "not_found" {
		t.Fatalf("another account = %d %s", code, p)
	}

	// The branch moves after the run: the diff is not the recorded one.
	wt := *got.Execution.WorktreePath
	if err := os.WriteFile(filepath.Join(wt, "later.txt"), []byte("later\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Run(t, wt, "add", "later.txt")
	gittest.Run(t, wt, "commit", "-q", "-m", "after the run")
	if code, p := problemOf(t, u, path); code != http.StatusConflict || p != "diff_changed" {
		t.Fatalf("a moved branch = %d %s, want 409 diff_changed", code, p)
	}
	resp = u.request(http.MethodGet, path+"?allow_changed=true", nil)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get(runs.HeaderDiffCheck) != "changed" ||
		!strings.Contains(string(body), "diff --git a/later.txt b/later.txt\n") || resp.Header.Get(runs.HeaderDiffSHA256) == rec.SHA256 {
		t.Fatalf("a moved branch, allowed = %d %v\n%s", resp.StatusCode, resp.Header, body)
	}

	// The worker stops: its diff stays on it, and the reader is told so.
	s.w.proc.stop(t)
	waitFor(t, 10*time.Second, "the worker to go offline", func() bool { return !s.cp.managed(s.w.proc.ID) })
	if code, p := problemOf(t, u, path); code != http.StatusConflict || p != "worker_offline" {
		t.Fatalf("an offline worker = %d %s, want 409 worker_offline", code, p)
	}
	// The summary still stands.
	got.Execution.Diff = nil
	if u.call(http.MethodGet, "/api/v1/runs/"+run.ID, nil, &got); got.Execution.Diff == nil || got.Execution.Diff.SHA256 != rec.SHA256 {
		t.Fatalf("the summary after the worker left = %+v", got.Execution.Diff)
	}
}

// problemOf GETs path and returns the status and the problem's code.
func problemOf(t *testing.T, u *user, path string) (int, string) {
	t.Helper()
	resp := u.request(http.MethodGet, path, nil)
	defer resp.Body.Close()
	var p struct {
		Code string `json:"code"`
	}
	if resp.StatusCode >= 300 {
		_ = json.NewDecoder(resp.Body).Decode(&p)
	}
	return resp.StatusCode, p.Code
}
