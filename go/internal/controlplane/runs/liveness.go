package runs

import (
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
)

// tracked is what the service keeps in memory about one execution that has
// not ended. It is never stored: it decides only what a page shows
// (unreachable) and when lost may be recorded (design §3).
type tracked struct {
	workerID string
	state    execution.State
	// basis is when the execution's clock could have started at the
	// earliest: its acceptance, or its dispatch until then. budget is its
	// wall clock plus the grace period plus the stop window.
	basis  time.Time
	budget time.Duration
	// heard is when anything was last heard about it: a report, or a
	// heartbeat of its worker while the worker's connection holds it.
	heard time.Time
	// held: the worker's current connection holds it (listed it in
	// HeldExecutions, or reported on it). Heartbeats renew only these, so
	// an execution its worker no longer has goes unheard.
	held bool
	// resend: its dispatch could not be queued, or its acceptance not
	// stored, so the next check sends the dispatch again. A dispatch the
	// worker leaves unanswered (D-063) is not resent until the next hello.
	resend bool
}

// Reachability is what the service knows about an unended execution's
// worker. It is display only: unreachable is not an outcome.
type Reachability struct {
	LastHeardAt time.Time
	Unreachable bool
}

func (s *Service) track(e execution.Execution, run execution.AgentRun, heard time.Time) {
	basis := e.DispatchedAt
	if e.AcceptedAt != nil {
		basis = *e.AcceptedAt
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.execs[e.ID] = &tracked{
		workerID: e.WorkerID, state: e.State, basis: basis,
		budget: run.Limits.WallClock + s.cfg.LostGrace + s.cfg.StopWindow, heard: heard,
	}
}

// observe records e as stored after a report its worker sent, which is
// also word from it.
func (s *Service) observe(e execution.Execution, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.execs[e.ID]
	if !ok {
		return
	}
	if e.State == execution.StateEnded {
		delete(s.execs, e.ID)
		return
	}
	if t.state == execution.StateDispatched && e.AcceptedAt != nil {
		t.basis = *e.AcceptedAt
		t.resend = false
	}
	t.state, t.heard, t.held = e.State, now, true
}

// heardAbout renews one execution its worker reported on.
func (s *Service) heardAbout(id, workerID string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.execs[id]; ok && t.workerID == workerID {
		t.heard, t.held = now, true
	}
}

// heardWorker renews every execution the worker's connection holds: a
// heartbeat keeps a quiet run (waiting on an approval or a long build)
// fresh.
func (s *Service) heardWorker(workerID string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.execs {
		if t.workerID == workerID && t.held {
			t.heard = now
		}
	}
}

// holds records what the worker listed in HeldExecutions: those are held,
// and the rest of its accepted executions are not. Executions still
// dispatched are left alone; their dispatch is re-sent.
func (s *Service) holds(workerID string, listed map[string]bool, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, t := range s.execs {
		switch {
		case t.workerID != workerID:
		case listed[id]:
			t.held, t.heard = true, now
		case t.state != execution.StateDispatched:
			t.held = false
		}
	}
}

// gone records that the worker's connection ended.
func (s *Service) gone(workerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.execs {
		if t.workerID == workerID {
			t.held = false
		}
	}
}

func (s *Service) untrack(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.execs, id)
}

// resendLater marks a dispatch to be sent again at the next check.
func (s *Service) resendLater(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.execs[id]; ok {
		t.resend = true
	}
}

// reachability reports on an unended execution; ok is false for one the
// service does not watch (it has ended).
func (s *Service) reachability(id string, now time.Time) (Reachability, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.execs[id]
	if !ok {
		return Reachability{}, false
	}
	return Reachability{LastHeardAt: t.heard, Unreachable: now.Sub(t.heard) > s.cfg.UnreachableAfter}, true
}

// due returns the executions to record lost (past their deadline plus grace
// and the stop window, and unheard for longer than UnreachableAfter, so a
// connected worker's execution is never lost) and the dispatches to send
// again.
func (s *Service) due(now time.Time) (lost, resend []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, t := range s.execs {
		if !now.Before(t.basis.Add(t.budget)) && now.Sub(t.heard) > s.cfg.UnreachableAfter {
			lost = append(lost, id)
			continue
		}
		if t.state == execution.StateDispatched && t.resend {
			resend = append(resend, id)
		}
	}
	return lost, resend
}
