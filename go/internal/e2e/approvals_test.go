//go:build unix

package e2e

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
)

// Approvals end to end (plan task A7): the real control plane, a real
// worker running the mock ACP agent (runs_test.go's setup), and the owner
// over HTTP. The agent asks to run a command; under the run's "ask" policy
// the worker sends it to the owner, whose POST /api/v1/approvals/{id}
// answers it.

type apiApproval struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	Title     string  `json:"title"`
	Outcome   *string `json:"outcome"`
	DecidedBy *struct {
		Kind      string  `json:"kind"`
		AccountID *string `json:"account_id"`
	} `json:"decided_by"`
}

type apiRunWithApprovals struct {
	apiRun
	Approvals []apiApproval `json:"approvals"`
}

type apiDecided struct {
	ApprovalID string `json:"approval_id"`
	Decision   string `json:"decision"`
	Delivered  bool   `json:"delivered"`
}

const askTask = "scenario:permission kind=execute paths=build count=1"

// waitPendingAPI waits until the run has one pending approval request, and
// returns it.
func waitPendingAPI(t *testing.T, u *user, runID string) apiApproval {
	t.Helper()
	var got apiApproval
	waitFor(t, 30*time.Second, "a pending approval request", func() bool {
		var r apiRunWithApprovals
		if u.call(http.MethodGet, "/api/v1/runs/"+runID, nil, &r) != http.StatusOK {
			return false
		}
		for _, a := range r.Approvals {
			if a.Outcome == nil {
				got = a
				return true
			}
		}
		return false
	})
	return got
}

func waitRunEndedAPI(t *testing.T, u *user, runID string) apiRunWithApprovals {
	t.Helper()
	var got apiRunWithApprovals
	waitFor(t, 30*time.Second, "the run to end", func() bool {
		got = apiRunWithApprovals{}
		u.call(http.MethodGet, "/api/v1/runs/"+runID, nil, &got)
		return got.State == "ended"
	})
	return got
}

// Create a run over HTTP; the agent asks; the owner allows it over HTTP;
// the run finishes, and the request shows allowed by the owner.
func TestApprovalOverTheAPI(t *testing.T) {
	s := newRunsSetup(t, setupOpts{})
	u := s.owner
	var run apiRun
	body := map[string]any{
		"worker_id": s.w.proc.ID, "agent_type": execution.MockAgentType, "repo_path": s.repo, "base_ref": "main",
		"task": askTask, "wall_clock_seconds": 60, "policy": "ask",
	}
	if code := u.call(http.MethodPost, "/api/v1/runs", body, &run); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	pending := waitPendingAPI(t, u, run.ID)
	if pending.Kind != "execute" || pending.Title == "" {
		t.Fatalf("pending request %+v", pending)
	}

	var d apiDecided
	if code := u.call(http.MethodPost, "/api/v1/approvals/"+pending.ID, map[string]string{"decision": "allow_once"}, &d); code != http.StatusAccepted ||
		d.ApprovalID != pending.ID || d.Decision != "allow_once" || !d.Delivered {
		t.Fatalf("decide = %d %+v", code, d)
	}
	got := waitRunEndedAPI(t, u, run.ID)
	if got.Outcome == nil || *got.Outcome != "succeeded" {
		t.Fatalf("ended %+v", got.apiRun)
	}
	if len(got.Approvals) != 1 || got.Approvals[0].Outcome == nil || *got.Approvals[0].Outcome != "allowed" ||
		got.Approvals[0].DecidedBy == nil || got.Approvals[0].DecidedBy.Kind != "account" ||
		got.Approvals[0].DecidedBy.AccountID == nil || *got.Approvals[0].DecidedBy.AccountID != s.account {
		t.Fatalf("approvals %+v", got.Approvals)
	}
	if code := u.call(http.MethodPost, "/api/v1/approvals/"+pending.ID, map[string]string{"decision": "deny"}, nil); code != http.StatusConflict {
		t.Fatalf("deciding an answered request = %d, want 409", code)
	}

	// The timeline: asked, the owner's intent, the worker's answer, in that
	// order; the agent was allowed.
	var kinds []string
	for _, e := range timelineAPI(t, u, run.ID, 50) {
		switch e.Kind {
		case "approval_asked", "approval_decision_requested", "approval_answered":
			kinds = append(kinds, e.Kind)
		}
	}
	if want := []string{"approval_asked", "approval_decision_requested", "approval_answered"}; !slices.Equal(kinds, want) {
		t.Fatalf("approval events %v, want %v", kinds, want)
	}
	for _, e := range s.timeline(run.ID) {
		if e.Type == events.ExecutionMessageReported && e.Payload["final"] == true && e.Payload["text"] != "outcomes=selected:allow" {
			t.Fatalf("the agent saw %v", e.Payload["text"])
		}
	}
	waitFor(t, 15*time.Second, "the worker to forget the execution", func() bool { return len(s.w.held()) == 0 })
}

// The owner decides while the worker cannot reach the control plane: the
// decision is recorded but not delivered, and reaches the worker after its
// next hello. The outage denied nothing.
func TestApprovalDecidedWhileTheWorkerIsAway(t *testing.T) {
	s := newRunsSetup(t, setupOpts{proxy: true})
	u := s.owner
	v := s.create(askTask, time.Minute)
	pending := waitPendingAPI(t, u, v.Run.ID)

	s.proxy.Pause()
	s.proxy.Cut()
	waitFor(t, 10*time.Second, "the worker's connection to end", func() bool { return !s.cp.managed(s.w.proc.ID) })
	var d apiDecided
	if code := u.call(http.MethodPost, "/api/v1/approvals/"+pending.ID, map[string]string{"decision": "allow_once"}, &d); code != http.StatusAccepted || d.Delivered {
		t.Fatalf("decide while the worker is away = %d %+v, want 202 not delivered", code, d)
	}
	if r := s.get(v.Run.ID); len(r.Approvals) != 1 || !r.Approvals[0].Pending() {
		t.Fatalf("the outage answered the request: %+v", r.Approvals)
	}
	// Only the first decision counts: a different one is refused, the same
	// one again is taken (and records nothing new).
	if code := u.call(http.MethodPost, "/api/v1/approvals/"+pending.ID, map[string]string{"decision": "deny"}, nil); code != http.StatusConflict {
		t.Fatalf("a different decision = %d, want 409 already_decided", code)
	}
	if code := u.call(http.MethodPost, "/api/v1/approvals/"+pending.ID, map[string]string{"decision": "allow_once"}, nil); code != http.StatusAccepted {
		t.Fatalf("the same decision again = %d, want 202", code)
	}
	s.proxy.Resume()
	got := s.waitEnded(v.Run.ID)
	if got.Run.Outcome != execution.OutcomeSucceeded || len(got.Approvals) != 1 ||
		got.Approvals[0].Outcome != approval.OutcomeAllowed || got.Approvals[0].DecidedBy != approval.ByAccount(s.account) {
		t.Fatalf("after the hello: %+v, approvals %+v", got.Run, got.Approvals)
	}
	checkSeqs(t, s.timeline(v.Run.ID))
}

// The worker restarts while a request is pending: the old process's stop
// answers it cancelled but cannot deliver that; the new process relays the
// end as the recovery end report, and the control plane closes the request
// as cancelled, since nobody can answer it any more. A decision then is
// refused.
func TestApprovalPendingAcrossAWorkerRestart(t *testing.T) {
	s := newRunsSetup(t, setupOpts{proxy: true})
	u := s.owner
	v := s.create(askTask, time.Minute)
	pending := waitPendingAPI(t, u, v.Run.ID)

	s.proxy.Pause()
	s.proxy.Cut()
	s.w.proc.stop(t) // stops the agent; the pending request is answered cancelled, not delivered
	s.w.start()      // the same state, a new instance
	waitFor(t, 10*time.Second, "the restarted worker to hold the ended execution", func() bool {
		h := s.w.held()
		return len(h) == 1 && h[0].State == executor.StateEnded
	})
	s.proxy.Resume()
	got := s.waitEnded(v.Run.ID)
	if got.Execution.RecoveringInstanceID == "" || len(got.Approvals) != 1 || got.Approvals[0].ID != pending.ID ||
		got.Approvals[0].Outcome != approval.OutcomeCancelled || got.Approvals[0].DecidedBy != (approval.Decider{}) {
		t.Fatalf("after the recovery end: %+v, approvals %+v", got.Execution, got.Approvals)
	}
	if code := u.call(http.MethodPost, "/api/v1/approvals/"+pending.ID, map[string]string{"decision": "allow_once"}, nil); code != http.StatusConflict {
		t.Fatalf("deciding a closed request = %d, want 409", code)
	}
}
