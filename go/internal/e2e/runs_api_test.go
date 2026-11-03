//go:build unix

package e2e

import (
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
)

// The runs API (plan task A9) end to end: the owner, signed in over HTTP,
// sees what the worker offers, creates a run of the mock agent on it,
// follows its timeline, cancels it twice, and reads how it ended, against
// the real control plane and a real worker (runs_test.go's setup).

type apiRun struct {
	ID              string  `json:"id"`
	State           string  `json:"state"`
	Outcome         *string `json:"outcome"`
	StopReason      *string `json:"stop_reason"`
	CancelRequested bool    `json:"cancel_requested"`
	Isolation       *struct {
		Mode     string `json:"mode"`
		Boundary bool   `json:"boundary"`
	} `json:"isolation"`
	Execution *struct {
		ID          string  `json:"id"`
		State       string  `json:"state"`
		Termination *string `json:"termination"`
		Branch      *string `json:"branch"`
		LastSeq     uint64  `json:"last_seq"`
	} `json:"execution"`
}

type apiEvent struct {
	ID   string  `json:"id"`
	Kind string  `json:"kind"`
	Seq  *uint64 `json:"seq"`
}

type apiEventPage struct {
	Events     []apiEvent `json:"events"`
	NextCursor *string    `json:"next_cursor"`
	HasMore    bool       `json:"has_more"`
}

// timelineAPI reads the run's whole timeline over the API, limit events a
// page.
func timelineAPI(t *testing.T, u *user, runID string, limit int) []apiEvent {
	t.Helper()
	var all []apiEvent
	cursor := ""
	for range 100 {
		path := "/api/v1/runs/" + runID + "/events?limit=" + strconv.Itoa(limit)
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		var p apiEventPage
		if code := u.call(http.MethodGet, path, nil, &p); code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, code)
		}
		all = append(all, p.Events...)
		if !p.HasMore {
			return all
		}
		cursor = *p.NextCursor
	}
	t.Fatal("the timeline did not end in 100 pages")
	return nil
}

func TestRunOverTheAPI(t *testing.T) {
	s := newRunsSetup(t, setupOpts{})
	u := s.owner
	workerID := s.w.proc.ID

	// The worker offers supervised runs, without a run user here.
	var w struct {
		SupervisedRuns *struct {
			Available bool `json:"available"`
			RunUser   bool `json:"run_user"`
		} `json:"supervised_runs"`
	}
	if code := u.call(http.MethodGet, "/api/v1/workers/"+workerID, nil, &w); code != http.StatusOK ||
		w.SupervisedRuns == nil || !w.SupervisedRuns.Available || w.SupervisedRuns.RunUser {
		t.Fatalf("GET worker = %d, supervised_runs %+v; want available without the run user", code, w.SupervisedRuns)
	}

	body := map[string]any{
		"worker_id": workerID, "agent_type": "claude-code", "repo_path": s.repo, "base_ref": "main",
		"task": "scenario:wait file=" + filepath.Join(t.TempDir(), "never"), "wall_clock_seconds": 60,
	}
	if code := u.call(http.MethodPost, "/api/v1/runs", body, nil); code != http.StatusConflict {
		t.Fatalf("a real agent without the run user = %d, want 409", code)
	}
	body["agent_type"] = execution.MockAgentType
	var run apiRun
	if code := u.call(http.MethodPost, "/api/v1/runs", body, &run); code != http.StatusCreated ||
		run.State != "queued" || run.Isolation == nil || run.Isolation.Mode != "host" || run.Isolation.Boundary {
		t.Fatalf("create = %d %+v", code, run)
	}

	waitFor(t, 30*time.Second, "the tool call in the timeline", func() bool {
		for _, e := range timelineAPI(t, u, run.ID, 2) {
			if e.Kind == "tool_call_started" {
				return true
			}
		}
		return false
	})
	var got apiRun
	if code := u.call(http.MethodGet, "/api/v1/runs/"+run.ID, nil, &got); code != http.StatusOK ||
		got.State != "running" || got.Execution == nil || got.Execution.State != "running" || got.Execution.Branch == nil {
		t.Fatalf("GET run while running = %d %+v %+v", code, got, got.Execution)
	}

	for range 2 {
		var c apiRun
		if code := u.call(http.MethodPost, "/api/v1/runs/"+run.ID+"/cancel", nil, &c); code != http.StatusAccepted ||
			!c.CancelRequested || (c.State != "stopping" && c.State != "ended") {
			t.Fatalf("cancel = %d %+v", code, c)
		}
	}
	waitFor(t, 30*time.Second, "the run to end", func() bool {
		got = apiRun{}
		u.call(http.MethodGet, "/api/v1/runs/"+run.ID, nil, &got)
		return got.State == "ended"
	})
	if got.Outcome == nil || *got.Outcome != "cancelled" || got.StopReason == nil || *got.StopReason != "cancel_requested" ||
		got.Execution.Termination == nil {
		t.Fatalf("ended %+v %+v", got, got.Execution)
	}

	// The whole timeline, three a page: the worker's seqs 1..n each once,
	// one cancel intent, the end last.
	evts := timelineAPI(t, u, run.ID, 3)
	var next uint64 = 1
	cancels := 0
	for _, e := range evts {
		if e.Seq != nil {
			if *e.Seq != next {
				t.Fatalf("seq %d where %d was due: %+v", *e.Seq, next, evts)
			}
			next++
		}
		if e.Kind == "cancel_requested" {
			cancels++
		}
	}
	if next-1 != got.Execution.LastSeq || cancels != 1 || evts[len(evts)-1].Kind != "ended" {
		t.Fatalf("timeline %+v: last seq %d of %d, %d cancel intents", evts, next-1, got.Execution.LastSeq, cancels)
	}
}
