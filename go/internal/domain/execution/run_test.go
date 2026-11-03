package execution

import (
	"errors"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

var t0 = time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)

func spec() RunSpec {
	return RunSpec{
		AccountID: ids.New(ids.Account), WorkerID: ids.New(ids.Worker), AgentType: "claude-code",
		Workspace: Workspace{RepoPath: "/srv/repo", BaseRef: "main"}, Task: "fix the flaky test",
		Limits: Limits{WallClock: 30 * time.Minute, Policy: approval.PolicyAsk},
	}
}

func newRun(t *testing.T) AgentRun {
	t.Helper()
	r, err := NewAgentRun(spec(), t0)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNewAgentRun(t *testing.T) {
	r := newRun(t)
	if !ids.Valid(ids.AgentRun, r.ID) || r.State != RunQueued || !r.CreatedAt.Equal(t0) || r.Outcome != "" {
		t.Fatalf("got %+v", r)
	}
	bad := map[string]func(*RunSpec){
		"account":         func(s *RunSpec) { s.AccountID = "harsh" },
		"worker":          func(s *RunSpec) { s.WorkerID = ids.New(ids.Account) },
		"agent type":      func(s *RunSpec) { s.AgentType = "" },
		"repo path":       func(s *RunSpec) { s.Workspace.RepoPath = "" },
		"task":            func(s *RunSpec) { s.Task = "" },
		"zero wall clock": func(s *RunSpec) { s.Limits.WallClock = 0 },
		"negative tokens": func(s *RunSpec) { s.Limits.TokenLimit = -1 },
		"no policy":       func(s *RunSpec) { s.Limits.Policy = "" },
		"unknown policy":  func(s *RunSpec) { s.Limits.Policy = "yolo" },
	}
	for name, mutate := range bad {
		s := spec()
		mutate(&s)
		if _, err := NewAgentRun(s, t0); !errors.Is(err, ErrInvalidRun) {
			t.Errorf("%s: err = %v, want ErrInvalidRun", name, err)
		}
	}
}

func TestRunStateMatrix(t *testing.T) {
	all := []RunState{RunQueued, RunRunning, RunStopping, RunEnded}
	legal := map[[2]RunState]bool{
		{RunQueued, RunRunning}: true, {RunQueued, RunStopping}: true, {RunQueued, RunEnded}: true,
		{RunRunning, RunStopping}: true, {RunRunning, RunEnded}: true,
		{RunStopping, RunEnded}: true,
	}
	for _, from := range all {
		for _, to := range all {
			if got := from.CanMoveTo(to); got != legal[[2]RunState{from, to}] {
				t.Errorf("%s -> %s: CanMoveTo = %v", from, to, got)
			}
		}
	}
}

func runIn(t *testing.T, s RunState) AgentRun {
	t.Helper()
	r := newRun(t)
	r.State = s
	if s == RunEnded {
		r.Outcome, r.StopReason = OutcomeSucceeded, StopCompleted
	}
	return r
}

func TestRunStart(t *testing.T) {
	for _, c := range []struct {
		from RunState
		ok   bool
	}{{RunQueued, true}, {RunRunning, false}, {RunStopping, false}, {RunEnded, false}} {
		got, err := runIn(t, c.from).Start()
		if c.ok != (err == nil) || (c.ok && got.State != RunRunning) {
			t.Errorf("start from %s: %v, %s", c.from, err, got.State)
		}
		if !c.ok && !errors.Is(err, ErrIllegalTransition) {
			t.Errorf("start from %s: err = %v, want ErrIllegalTransition", c.from, err)
		}
	}
}

func TestRunEnd(t *testing.T) {
	at := t0.Add(time.Hour)
	for _, from := range []RunState{RunQueued, RunRunning, RunStopping} {
		got, err := runIn(t, from).End(OutcomeLimitReached, StopWallClock, at)
		if err != nil || got.State != RunEnded || got.Outcome != OutcomeLimitReached ||
			got.StopReason != StopWallClock || !got.EndedAt.Equal(at) {
			t.Errorf("end from %s: %+v, %v", from, got, err)
		}
	}
	if _, err := runIn(t, RunEnded).End(OutcomeFailed, StopAgentFailed, at); !errors.Is(err, ErrIllegalTransition) {
		t.Errorf("end twice: err = %v, want ErrIllegalTransition", err)
	}
	if _, err := runIn(t, RunRunning).End(OutcomeSucceeded, StopWallClock, at); !errors.Is(err, ErrInvalidEnd) {
		t.Errorf("mismatched reason: err = %v, want ErrInvalidEnd", err)
	}
}

func TestRunRequestCancelIsIdempotent(t *testing.T) {
	first, second := t0.Add(time.Minute), t0.Add(2*time.Minute)
	for _, from := range []RunState{RunQueued, RunRunning, RunStopping} {
		r := runIn(t, from).RequestCancel(first)
		if r.State != RunStopping || r.CancelRequestedAt == nil || !r.CancelRequestedAt.Equal(first) {
			t.Errorf("cancel from %s: %+v", from, r)
		}
		r = r.RequestCancel(second)
		if r.State != RunStopping || !r.CancelRequestedAt.Equal(first) {
			t.Errorf("second cancel from %s moved the intent: %+v", from, r)
		}
	}
	ended := runIn(t, RunEnded)
	if got := ended.RequestCancel(first); got.State != RunEnded || got.CancelRequestedAt != nil {
		t.Errorf("cancel after the end changed the run: %+v", got)
	}
}

func TestRunReplaceLost(t *testing.T) {
	at := t0.Add(time.Hour)
	lost, err := runIn(t, RunRunning).End(OutcomeLost, StopUnreachable, t0.Add(40*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	got, err := lost.ReplaceLost(OutcomeSucceeded, StopCompleted, at)
	if err != nil || got.Outcome != OutcomeSucceeded || got.StopReason != StopCompleted || !got.EndedAt.Equal(at) {
		t.Fatalf("replace lost: %+v, %v", got, err)
	}
	if _, err := got.ReplaceLost(OutcomeFailed, StopAgentFailed, at); !errors.Is(err, ErrIllegalTransition) {
		t.Errorf("replace a true outcome: err = %v, want ErrIllegalTransition", err)
	}
	if _, err := lost.ReplaceLost(OutcomeLost, StopUnreachable, at); !errors.Is(err, ErrInvalidEnd) {
		t.Errorf("replace lost with lost: err = %v, want ErrInvalidEnd", err)
	}
	if _, err := lost.ReplaceLost(OutcomeCancelled, StopCompleted, at); !errors.Is(err, ErrInvalidEnd) {
		t.Errorf("mismatched reason: err = %v, want ErrInvalidEnd", err)
	}
	for _, from := range []RunState{RunQueued, RunRunning, RunStopping} {
		if _, err := runIn(t, from).ReplaceLost(OutcomeSucceeded, StopCompleted, at); !errors.Is(err, ErrIllegalTransition) {
			t.Errorf("replace on a %s run: err = %v, want ErrIllegalTransition", from, err)
		}
	}
}

func TestCheckEnd(t *testing.T) {
	legal := map[Outcome][]StopReason{
		OutcomeSucceeded:    {StopCompleted},
		OutcomeFailed:       {StopAgentFailed, StopRefused, StopWorkerRestarted, StopWorkerShutdown},
		OutcomeCancelled:    {StopCancelRequested, StopWorkerShutdown},
		OutcomeLimitReached: {StopWallClock, StopTokenLimit},
		OutcomeLost:         {StopUnreachable},
	}
	allReasons := []StopReason{StopCompleted, StopAgentFailed, StopRefused, StopWorkerRestarted,
		StopWorkerShutdown, StopCancelRequested, StopWallClock, StopTokenLimit, StopUnreachable, "", "teapot"}
	for o, reasons := range legal {
		for _, r := range allReasons {
			want := false
			for _, ok := range reasons {
				want = want || ok == r
			}
			if err := CheckEnd(o, r); (err == nil) != want {
				t.Errorf("CheckEnd(%s, %q) = %v, want ok = %v", o, r, err, want)
			}
		}
	}
	if err := CheckEnd("exploded", StopCompleted); !errors.Is(err, ErrInvalidEnd) {
		t.Errorf("unknown outcome: err = %v", err)
	}
}
