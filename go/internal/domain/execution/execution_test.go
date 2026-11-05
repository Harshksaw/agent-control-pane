package execution

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

const (
	inst1 = "inst-accepting"
	inst2 = "inst-restarted"
	inst3 = "inst-third"
)

func newExec(t *testing.T) Execution {
	t.Helper()
	e, err := NewExecution(newRun(t), 1, t0)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// execIn returns an execution in state s, accepted by inst1 unless it is
// still dispatched.
func execIn(t *testing.T, s State) Execution {
	t.Helper()
	e := newExec(t)
	e.State = s
	if s != StateDispatched {
		e.InstanceID = inst1
	}
	if s == StateEnded {
		e.Outcome, e.StopReason, e.Termination = OutcomeSucceeded, StopCompleted, TerminationVerified
	}
	return e
}

func lostExec(t *testing.T, accepted bool) Execution {
	t.Helper()
	e := newExec(t)
	if accepted {
		e.State, e.InstanceID = StateRunning, inst1
	}
	e, err := e.MarkLost(t0.Add(40 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func verifiedEnd() EndReport {
	return EndReport{Outcome: OutcomeSucceeded, StopReason: StopCompleted, Termination: TerminationVerified,
		Usage: Usage{InputTokens: 10, OutputTokens: 20}, Diff: &DiffSummary{FilesChanged: 1, SHA256: "ab"}}
}

func TestNewExecution(t *testing.T) {
	run := newRun(t)
	e, err := NewExecution(run, 1, t0)
	if err != nil {
		t.Fatal(err)
	}
	if !ids.Valid(ids.Execution, e.ID) || e.RunID != run.ID || e.WorkerID != run.WorkerID ||
		e.State != StateDispatched || e.Attempt != 1 || e.InstanceID != "" || !e.DispatchedAt.Equal(t0) {
		t.Fatalf("got %+v", e)
	}
	if _, err := NewExecution(run, 0, t0); !errors.Is(err, ErrInvalidExecution) {
		t.Errorf("attempt 0: err = %v", err)
	}
	if _, err := NewExecution(AgentRun{ID: "run-1"}, 1, t0); !errors.Is(err, ErrInvalidExecution) {
		t.Errorf("bad run id: err = %v", err)
	}
	ended := runIn(t, RunEnded)
	if _, err := NewExecution(ended, 1, t0); !errors.Is(err, ErrInvalidExecution) {
		t.Errorf("ended run: err = %v", err)
	}
}

func TestExecutionStateMatrix(t *testing.T) {
	all := []State{StateDispatched, StateAccepted, StateRunning, StateStopping, StateEnded}
	legal := map[[2]State]bool{
		{StateDispatched, StateAccepted}: true, {StateDispatched, StateEnded}: true,
		{StateAccepted, StateRunning}: true, {StateAccepted, StateStopping}: true, {StateAccepted, StateEnded}: true,
		{StateRunning, StateStopping}: true, {StateRunning, StateEnded}: true,
		{StateStopping, StateEnded}: true,
	}
	for _, from := range all {
		for _, to := range all {
			if got := from.CanMoveTo(to); got != legal[[2]State{from, to}] {
				t.Errorf("%s -> %s: CanMoveTo = %v", from, to, got)
			}
		}
	}
}

// TestApplyFromEveryState applies every report, from the accepting
// instance (or, before acceptance, a fresh one), in every state.
func TestApplyFromEveryState(t *testing.T) {
	reports := map[string]Report{
		"accepted": Accepted{InstanceID: inst1, WorktreePath: "/srv/wt/exec", Branch: "ro/exec"},
		"refused":  Refused{},
		"running":  Running{},
		"stopping": Stopping{},
		"ended":    verifiedEnd(),
	}
	// want[state][report] is the resulting state, or "" if it is refused
	// or illegal.
	want := map[State]map[string]State{
		StateDispatched: {"accepted": StateAccepted, "refused": StateEnded},
		StateAccepted:   {"running": StateRunning, "stopping": StateStopping, "ended": StateEnded},
		StateRunning:    {"running": StateRunning, "stopping": StateStopping, "ended": StateEnded},
		StateStopping:   {"ended": StateEnded},
		StateEnded:      {},
	}
	at := t0.Add(time.Minute)
	for from, row := range want {
		for name, r := range reports {
			e := execIn(t, from)
			got, err := e.Apply(e.WorkerID, inst1, r, at)
			next, ok := row[name]
			if !ok {
				if !errors.Is(err, ErrIllegalTransition) && !errors.Is(err, ErrReportRefused) {
					t.Errorf("%s in %s: err = %v, want illegal or refused", name, from, err)
				}
				if got.State != from {
					t.Errorf("%s in %s: a refused report changed the state to %s", name, from, got.State)
				}
				continue
			}
			if err != nil || got.State != next {
				t.Errorf("%s in %s: got %s, %v; want %s", name, from, got.State, err, next)
			}
		}
	}
}

func TestApplyRecordsWhatWasReported(t *testing.T) {
	at := t0.Add(time.Minute)
	e := newExec(t)
	e, err := e.Apply(e.WorkerID, inst1, Accepted{InstanceID: inst1, WorktreePath: "/srv/wt", Branch: "ro/x"}, at)
	if err != nil || e.InstanceID != inst1 || !e.AcceptedAt.Equal(at) || e.WorktreePath != "/srv/wt" || e.Branch != "ro/x" {
		t.Fatalf("accept: %+v, %v", e, err)
	}
	end := EndReport{Outcome: OutcomeCancelled, StopReason: StopCancelRequested,
		Termination: TerminationUnverified, LeftoverPIDs: []int{4242}}
	e, err = e.Apply(e.WorkerID, inst1, end, at)
	if err != nil || e.Outcome != OutcomeCancelled || e.StopReason != StopCancelRequested ||
		e.Termination != TerminationUnverified || len(e.LeftoverPIDs) != 1 || e.ReceivedLate || e.RecoveringInstanceID != "" {
		t.Fatalf("end: %+v, %v", e, err)
	}
	end.LeftoverPIDs[0] = 1
	if e.LeftoverPIDs[0] != 4242 {
		t.Error("the execution shares the report's pid slice")
	}

	fresh := newExec(t)
	refused, err := fresh.Apply(fresh.WorkerID, inst1, Refused{}, at)
	if err != nil || refused.Outcome != OutcomeFailed || refused.StopReason != StopRefused ||
		refused.Termination != TerminationVerified || refused.InstanceID != "" {
		t.Fatalf("refuse: %+v, %v", refused, err)
	}
}

// TestAcceptanceRelayedByARestartedInstance: the first instance accepted
// the execution, and its acceptance never reached the control plane. A
// restarted instance answers the re-sent dispatch from the record. The
// writer is the instance the record names, and the restarted one gets only
// the recovery end report (failure model F12, D-039).
func TestAcceptanceRelayedByARestartedInstance(t *testing.T) {
	at := t0.Add(time.Minute)
	e := newExec(t)
	got, err := e.Apply(e.WorkerID, inst2, Accepted{InstanceID: inst1, WorktreePath: "/srv/wt"}, at)
	if err != nil || got.State != StateAccepted || got.InstanceID != inst1 || got.RecoveringInstanceID != "" {
		t.Fatalf("relayed accept: %+v, %v", got, err)
	}
	if err := got.CheckEventSender(e.WorkerID, inst2); !errors.Is(err, ErrReportRefused) {
		t.Errorf("events from the relaying instance: err = %v, want ErrReportRefused", err)
	}
	for _, r := range []Report{Running{}, Stopping{}} {
		if _, err := got.Apply(e.WorkerID, inst2, r, at); !errors.Is(err, ErrReportRefused) {
			t.Errorf("%T from the relaying instance: err = %v, want ErrReportRefused", r, err)
		}
	}
	restarted := EndReport{Outcome: OutcomeFailed, StopReason: StopWorkerRestarted, Termination: TerminationVerified}
	ended, err := got.Apply(e.WorkerID, inst2, restarted, at)
	if err != nil || ended.State != StateEnded || ended.RecoveringInstanceID != inst2 || ended.InstanceID != inst1 {
		t.Fatalf("end from the relaying instance is not a recovery: %+v, %v", ended, err)
	}

	// The accepting instance itself reports as before.
	fresh := newExec(t)
	own, err := fresh.Apply(fresh.WorkerID, inst1, Accepted{InstanceID: inst1}, at)
	if err != nil || own.InstanceID != inst1 || own.CheckEventSender(own.WorkerID, inst1) != nil {
		t.Fatalf("own accept: %+v, %v", own, err)
	}

	// An acceptance that does not say who accepted it is refused.
	fresh = newExec(t)
	if got, err := fresh.Apply(fresh.WorkerID, inst1, Accepted{WorktreePath: "/srv/wt"}, at); !errors.Is(err, ErrReportRefused) || got.InstanceID != "" {
		t.Errorf("accept naming no instance: %+v, %v; want ErrReportRefused", got, err)
	}
	// Lost before the relayed acceptance arrived: the record's instance
	// is still the writer.
	lost := lostExec(t, false)
	lost, err = lost.Apply(lost.WorkerID, inst2, Accepted{InstanceID: inst1}, at)
	if err != nil || lost.InstanceID != inst1 || !lost.ReceivedLate {
		t.Fatalf("late relayed accept: %+v, %v", lost, err)
	}
}

func TestEndReportValidation(t *testing.T) {
	bad := map[string]EndReport{
		"lost from a worker":     {Outcome: OutcomeLost, StopReason: StopUnreachable, Termination: TerminationUnverified},
		"reason of another":      {Outcome: OutcomeSucceeded, StopReason: StopWallClock, Termination: TerminationVerified},
		"no termination":         {Outcome: OutcomeSucceeded, StopReason: StopCompleted},
		"unknown termination":    {Outcome: OutcomeSucceeded, StopReason: StopCompleted, Termination: "probably"},
		"verified with leftover": {Outcome: OutcomeFailed, StopReason: StopAgentFailed, Termination: TerminationVerified, LeftoverPIDs: []int{7}},
	}
	for name, r := range bad {
		e := execIn(t, StateRunning)
		got, err := e.Apply(e.WorkerID, inst1, r, t0)
		if !errors.Is(err, ErrInvalidEnd) || got.State != StateRunning {
			t.Errorf("%s: %s, %v; want ErrInvalidEnd and no change", name, got.State, err)
		}
	}
}

func TestCheckSender(t *testing.T) {
	other := ids.New(ids.Worker)
	end := verifiedEnd()
	cases := []struct {
		name     string
		e        func() Execution
		worker   string // "" means the execution's own
		instance string
		r        Report
		recovery bool
		refused  bool
	}{
		{"another worker", func() Execution { return execIn(t, StateRunning) }, other, inst1, Running{}, false, true},
		{"another worker accepting", func() Execution { return newExec(t) }, other, inst1, Accepted{InstanceID: inst1}, false, true},
		{"no instance", func() Execution { return execIn(t, StateRunning) }, "", "", Running{}, false, true},
		{"accept before acceptance", func() Execution { return newExec(t) }, "", inst1, Accepted{InstanceID: inst1}, false, false},
		{"accept for an earlier instance", func() Execution { return newExec(t) }, "", inst2, Accepted{InstanceID: inst1}, false, false},
		{"accept naming no instance", func() Execution { return newExec(t) }, "", inst1, Accepted{}, false, true},
		{"refuse before acceptance", func() Execution { return newExec(t) }, "", inst1, Refused{}, false, false},
		{"state before acceptance", func() Execution { return newExec(t) }, "", inst1, Running{}, false, true},
		{"end before acceptance", func() Execution { return newExec(t) }, "", inst1, end, false, true},
		{"accepting instance", func() Execution { return execIn(t, StateRunning) }, "", inst1, Stopping{}, false, false},
		{"accepting instance ends", func() Execution { return execIn(t, StateRunning) }, "", inst1, end, false, false},
		{"other instance, state", func() Execution { return execIn(t, StateRunning) }, "", inst2, Stopping{}, false, true},
		{"other instance, accept", func() Execution { return execIn(t, StateAccepted) }, "", inst2, Accepted{InstanceID: inst2}, false, true},
		{"other instance, end: recovery", func() Execution { return execIn(t, StateRunning) }, "", inst2, end, true, false},
		{"recovering instance again", func() Execution {
			e := execIn(t, StateEnded)
			e.RecoveringInstanceID = inst2
			return e
		}, "", inst2, end, false, true},
		{"third instance after recovery", func() Execution {
			e := execIn(t, StateEnded)
			e.RecoveringInstanceID = inst2
			return e
		}, "", inst3, end, false, true},
		{"accepting instance after recovery", func() Execution {
			e := execIn(t, StateEnded)
			e.RecoveringInstanceID = inst2
			return e
		}, "", inst1, Running{}, false, false},
	}
	for _, c := range cases {
		e := c.e()
		w := c.worker
		if w == "" {
			w = e.WorkerID
		}
		recovery, err := e.CheckSender(w, c.instance, c.r)
		if c.refused != errors.Is(err, ErrReportRefused) || (!c.refused && err != nil) || recovery != c.recovery {
			t.Errorf("%s: recovery = %v, err = %v; want recovery %v, refused %v", c.name, recovery, err, c.recovery, c.refused)
		}
	}
}

func TestRecoveryEndReport(t *testing.T) {
	at := t0.Add(time.Minute)
	e := execIn(t, StateRunning)
	restarted := EndReport{Outcome: OutcomeFailed, StopReason: StopWorkerRestarted, Termination: TerminationVerified}
	got, err := e.Apply(e.WorkerID, inst2, restarted, at)
	if err != nil || got.State != StateEnded || got.RecoveringInstanceID != inst2 || got.InstanceID != inst1 ||
		got.StopReason != StopWorkerRestarted {
		t.Fatalf("recovery end: %+v, %v", got, err)
	}
	other := restarted
	other.StopReason, other.Termination = StopAgentFailed, TerminationUnverified
	if _, err := got.Apply(e.WorkerID, inst2, other, at); !errors.Is(err, ErrReportRefused) {
		t.Errorf("a second, different recovery end: err = %v, want ErrReportRefused", err)
	}
	if _, err := got.Apply(e.WorkerID, inst3, other, at); !errors.Is(err, ErrReportRefused) {
		t.Errorf("a different end from a third instance: err = %v, want ErrReportRefused", err)
	}
	if err := got.CheckEventSender(e.WorkerID, inst2); !errors.Is(err, ErrReportRefused) {
		t.Errorf("events from the recovering instance: err = %v, want ErrReportRefused", err)
	}
	if err := got.CheckEventSender(e.WorkerID, inst1); err != nil {
		t.Errorf("events from the accepting instance: %v", err)
	}

	// A refused recovery report records nothing.
	bad := restarted
	bad.Termination = ""
	if got, err := e.Apply(e.WorkerID, inst2, bad, at); !errors.Is(err, ErrInvalidEnd) || got.RecoveringInstanceID != "" {
		t.Errorf("invalid recovery end: %+v, %v", got, err)
	}
}

// D-064: an end identical to the stored one, from any instance of the
// worker (the accepting one after a lost ack, the recovering one again, or
// a later restart relaying it), changes nothing and is not refused. A
// different end from any of them still is, and so is the same end from
// another worker.
// A re-sent end must carry the same list: its files and whether it was whole.
func TestAnEndWithAnotherOmittedListIsNoRepeat(t *testing.T) {
	file := OmittedFile{Path: "big.bin", Bytes: 9, Added: true}
	end := EndReport{Outcome: OutcomeSucceeded, StopReason: StopCompleted, Termination: TerminationVerified,
		Diff: &DiffSummary{BaseCommit: "b1", Omitted: []OmittedFile{file}, OmittedIncomplete: true}}
	running := execIn(t, StateRunning)
	ended, err := running.Apply(running.WorkerID, inst1, end, t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !ended.RepeatsEnd(ended.WorkerID, inst1, end) {
		t.Fatal("the same end is not a repeat")
	}
	for name, d := range map[string]*DiffSummary{
		"another file": {BaseCommit: "b1", Omitted: []OmittedFile{{Path: "other", Bytes: 9, Added: true}}, OmittedIncomplete: true},
		"modified":     {BaseCommit: "b1", Omitted: []OmittedFile{{Path: "big.bin", Bytes: 9, Modified: true}}, OmittedIncomplete: true},
		"whole":        {BaseCommit: "b1", Omitted: []OmittedFile{file}},
	} {
		other := end
		other.Diff = d
		if ended.RepeatsEnd(ended.WorkerID, inst1, other) {
			t.Errorf("%s: taken for a repeat", name)
		}
	}
}

func TestIdenticalEndRepeatsChangeNothing(t *testing.T) {
	at := t0.Add(time.Minute)
	limit := EndReport{Outcome: OutcomeLimitReached, StopReason: StopWallClock, Termination: TerminationUnverified,
		LeftoverPIDs: []int{77}, Usage: Usage{InputTokens: 3}, Diff: &DiffSummary{BaseCommit: "b1", SHA256: "cd"}}
	same := func() EndReport {
		r := limit
		r.LeftoverPIDs, r.Diff = []int{77}, &DiffSummary{BaseCommit: "b1", SHA256: "cd"}
		return r
	}

	// Ended by the accepting instance.
	running := execIn(t, StateRunning)
	own, err := running.Apply(running.WorkerID, inst1, limit, at)
	if err != nil {
		t.Fatal(err)
	}
	// Ended by a recovering instance.
	recovered, err := running.Apply(running.WorkerID, inst2, limit, at)
	if err != nil || recovered.RecoveringInstanceID != inst2 {
		t.Fatalf("recovery end: %+v, %v", recovered, err)
	}
	for name, c := range map[string]struct {
		e        Execution
		instance string
	}{
		"accepting instance again":                {own, inst1},
		"a restarted instance relaying it":        {own, inst2},
		"recovering instance again":               {recovered, inst2},
		"a later instance relaying the recovered": {recovered, inst3},
		"the accepting instance after a recovery": {recovered, inst1},
	} {
		if !c.e.RepeatsEnd(c.e.WorkerID, c.instance, same()) {
			t.Errorf("%s: RepeatsEnd = false", name)
		}
		if recovery, err := c.e.CheckSender(c.e.WorkerID, c.instance, same()); err != nil || recovery {
			t.Errorf("%s: CheckSender = %v, %v; want allowed, not a recovery", name, recovery, err)
		}
		got, err := c.e.Apply(c.e.WorkerID, c.instance, same(), at.Add(time.Hour))
		if err != nil || !reflect.DeepEqual(got, c.e) {
			t.Errorf("%s: Apply = %+v, %v; want no change", name, got, err)
		}
		different := same()
		different.Termination, different.LeftoverPIDs = TerminationVerified, nil
		if _, err := c.e.Apply(c.e.WorkerID, c.instance, different, at); err == nil {
			t.Errorf("%s: a different end was applied", name)
		}
		if c.e.RepeatsEnd(ids.New(ids.Worker), c.instance, same()) {
			t.Errorf("%s: the same end from another worker repeats it", name)
		}
		if c.e.RepeatsEnd(c.e.WorkerID, "", same()) {
			t.Errorf("%s: the same end from no instance repeats it", name)
		}
	}

	// Nothing repeats a lost, a refusal, or an end not yet stored.
	if lostExec(t, true).RepeatsEnd(own.WorkerID, inst1, same()) {
		t.Error("an end repeats lost")
	}
	if execIn(t, StateRunning).RepeatsEnd(own.WorkerID, inst1, same()) {
		t.Error("an end repeats a running execution")
	}
	fresh := newExec(t)
	refused, err := fresh.Apply(fresh.WorkerID, inst1, Refused{}, at)
	if err != nil {
		t.Fatal(err)
	}
	if refused.RepeatsEnd(refused.WorkerID, inst1, EndReport{Outcome: OutcomeFailed, StopReason: StopRefused, Termination: TerminationVerified}) {
		t.Error("an end repeats a refusal")
	}
	if own.RepeatsEnd(own.WorkerID, inst1, Running{}) {
		t.Error("a state report repeats an end")
	}
}

func TestRunningAgainFillsTheWorktree(t *testing.T) {
	e := execIn(t, StateRunning)
	got, err := e.Apply(e.WorkerID, inst1, Running{WorktreePath: "/srv/wt", Branch: "ro/x"}, t0)
	if err != nil || got.State != StateRunning || got.WorktreePath != "/srv/wt" || got.Branch != "ro/x" {
		t.Fatalf("running again: %+v, %v", got, err)
	}
	if got, err = got.Apply(e.WorkerID, inst1, Running{}, t0); err != nil || got.WorktreePath != "/srv/wt" {
		t.Fatalf("an empty running report cleared the worktree: %+v, %v", got, err)
	}
}

func TestMarkLost(t *testing.T) {
	at := t0.Add(40 * time.Minute)
	for _, from := range []State{StateDispatched, StateAccepted, StateRunning, StateStopping} {
		got, err := execIn(t, from).MarkLost(at)
		if err != nil || got.State != StateEnded || got.Outcome != OutcomeLost || got.StopReason != StopUnreachable ||
			got.Termination != TerminationUnverified || !got.EndedAt.Equal(at) {
			t.Errorf("lost from %s: %+v, %v", from, got, err)
		}
	}
	if _, err := execIn(t, StateEnded).MarkLost(at); !errors.Is(err, ErrIllegalTransition) {
		t.Errorf("lost after the end: err = %v, want ErrIllegalTransition", err)
	}
}

func TestLateReportsReplaceLost(t *testing.T) {
	at := t0.Add(time.Hour)

	// The accepting instance's end report arrives after lost.
	e := lostExec(t, true)
	got, err := e.Apply(e.WorkerID, inst1, verifiedEnd(), at)
	if err != nil || got.Outcome != OutcomeSucceeded || !got.ReceivedLate || got.Termination != TerminationVerified ||
		!got.EndedAt.Equal(at) || got.RecoveringInstanceID != "" {
		t.Fatalf("late end: %+v, %v", got, err)
	}
	other := verifiedEnd()
	other.Outcome, other.StopReason = OutcomeFailed, StopAgentFailed
	if _, err := got.Apply(e.WorkerID, inst1, other, at); !errors.Is(err, ErrIllegalTransition) {
		t.Errorf("a true outcome is replaced: err = %v", err)
	}
	if again, err := got.Apply(e.WorkerID, inst1, verifiedEnd(), at.Add(time.Minute)); err != nil || !reflect.DeepEqual(again, got) {
		t.Errorf("the late end repeated: %+v, %v; want no change", again, err)
	}

	// A restarted instance's recovery report arrives after lost.
	e = lostExec(t, true)
	limit := EndReport{Outcome: OutcomeLimitReached, StopReason: StopWallClock, Termination: TerminationVerified}
	got, err = e.Apply(e.WorkerID, inst2, limit, at)
	if err != nil || got.Outcome != OutcomeLimitReached || !got.ReceivedLate || got.RecoveringInstanceID != inst2 {
		t.Fatalf("late recovery end: %+v, %v", got, err)
	}

	// Lost before the acceptance arrived: the late accept, then the end.
	e = lostExec(t, false)
	got, err = e.Apply(e.WorkerID, inst1, Accepted{InstanceID: inst1, WorktreePath: "/srv/wt"}, at)
	if err != nil || got.State != StateEnded || got.Outcome != OutcomeLost || got.InstanceID != inst1 || !got.ReceivedLate {
		t.Fatalf("late accept: %+v, %v", got, err)
	}
	got, err = got.Apply(e.WorkerID, inst1, verifiedEnd(), at)
	if err != nil || got.Outcome != OutcomeSucceeded {
		t.Fatalf("end after late accept: %+v, %v", got, err)
	}

	// Lost before the refusal arrived.
	e = lostExec(t, false)
	got, err = e.Apply(e.WorkerID, inst1, Refused{}, at)
	if err != nil || got.Outcome != OutcomeFailed || got.StopReason != StopRefused || !got.ReceivedLate {
		t.Fatalf("late refusal: %+v, %v", got, err)
	}

	// Late state reports change nothing.
	e = lostExec(t, true)
	for _, r := range []Report{Running{}, Stopping{}, Accepted{InstanceID: inst1}} {
		if _, err := e.Apply(e.WorkerID, inst1, r, at); !errors.Is(err, ErrIllegalTransition) {
			t.Errorf("late %T: err = %v, want ErrIllegalTransition", r, err)
		}
	}
}

func TestCheckEventSender(t *testing.T) {
	e := execIn(t, StateRunning)
	if err := e.CheckEventSender(e.WorkerID, inst1); err != nil {
		t.Errorf("accepting instance: %v", err)
	}
	for name, c := range map[string]struct {
		e                Execution
		worker, instance string
	}{
		"another worker":   {e, ids.New(ids.Worker), inst1},
		"another instance": {e, e.WorkerID, inst2},
		"no instance":      {e, e.WorkerID, ""},
		"not accepted yet": {newExec(t), e.WorkerID, inst1},
	} {
		if err := c.e.CheckEventSender(c.worker, c.instance); !errors.Is(err, ErrReportRefused) {
			t.Errorf("%s: err = %v, want ErrReportRefused", name, err)
		}
	}
}

func TestNoteLateReport(t *testing.T) {
	if got := execIn(t, StateRunning).NoteLateReport(); got.ReceivedLate {
		t.Error("a running execution was marked late")
	}
	if got := execIn(t, StateEnded).NoteLateReport(); got.ReceivedLate {
		t.Error("a succeeded execution was marked late")
	}
	if got := lostExec(t, true).NoteLateReport(); !got.ReceivedLate {
		t.Error("a lost execution was not marked late")
	}
}
