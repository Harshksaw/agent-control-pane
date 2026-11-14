package runs

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/execution"
)

// Paging for the API (plan task A9). The store returns a run's whole list;
// the service pages it, so only a page's runs are read in full. A cursor is
// the id of the last item of the previous page: the lists only grow (runs at
// the front, events at the back), so an item's place after it never
// changes.

// ErrInvalidCursor: the cursor names no item of the list it pages.
var ErrInvalidCursor = errors.New("invalid cursor")

// Page sizes.
const (
	DefaultRunsPage   = 50
	MaxRunsPage       = 200
	DefaultEventsPage = 200
	MaxEventsPage     = 1000
)

// ListQuery filters and pages a List.
type ListQuery struct {
	// State and WorkerID, when set, keep only the runs in that state or on
	// that worker.
	State    execution.RunState
	WorkerID string
	// After is the last run of the previous page; empty for the first.
	After string
	// Limit is the page size: DefaultRunsPage if zero, at most MaxRunsPage.
	Limit int
}

// RunPage is one page of runs, newest first. Next is the cursor for the
// following page, empty when there is none.
type RunPage struct {
	Runs []RunView
	Next string
}

// ListPage returns one page of the account's runs, newest first; the
// answer carries their approval counts, not the approvals. Paging is over all of the account's runs, so a run whose
// state changed between pages is neither repeated nor skipped: the filter
// applies to each page as it is read.
func (s *Service) ListPage(ctx context.Context, accountID string, q ListQuery) (RunPage, error) {
	limit, err := pageSize(q.Limit, DefaultRunsPage, MaxRunsPage)
	if err != nil {
		return RunPage{}, err
	}
	all, err := s.store.ListAgentRuns(ctx, accountID)
	if err != nil {
		return RunPage{}, err
	}
	start := 0
	if q.After != "" {
		i := slices.IndexFunc(all, func(r execution.AgentRun) bool { return r.ID == q.After })
		if i < 0 {
			return RunPage{}, fmt.Errorf("%w: no run %q in the list", ErrInvalidCursor, q.After)
		}
		start = i + 1
	}
	var page RunPage
	names := workerNames{}
	for i := start; i < len(all); i++ {
		r := all[i]
		if (q.State != "" && r.State != q.State) || (q.WorkerID != "" && r.WorkerID != q.WorkerID) {
			continue
		}
		if len(page.Runs) == limit {
			page.Next = page.Runs[limit-1].Run.ID
			break
		}
		v, err := s.view(ctx, r, names)
		if err != nil {
			return RunPage{}, err
		}
		page.Runs = append(page.Runs, v)
	}
	return page, nil
}

// EventPage is one page of a run's timeline, oldest first. Next is where
// the following page starts (the last event's id, or the cursor given when
// the page is empty), so a reader polling a live run keeps passing it;
// More says whether more events are stored already.
type EventPage struct {
	Events []events.Event
	Next   string
	More   bool
}

// EventsPage returns the events of the run's timeline after the event
// after (from the start when empty), at most limit of them
// (DefaultEventsPage if zero, at most MaxEventsPage). The timeline is in
// the order the control plane stored it: the worker's events by their seq,
// and the control plane's own (a cancel, a person's decision, the end)
// where they were recorded.
func (s *Service) EventsPage(ctx context.Context, runID, accountID, after string, limit int) (EventPage, error) {
	limit, err := pageSize(limit, DefaultEventsPage, MaxEventsPage)
	if err != nil {
		return EventPage{}, err
	}
	all, err := s.Events(ctx, runID, accountID)
	if err != nil {
		return EventPage{}, err
	}
	start := 0
	if after != "" {
		i := slices.IndexFunc(all, func(e events.Event) bool { return e.ID == after })
		if i < 0 {
			return EventPage{}, fmt.Errorf("%w: no event %q in the run's timeline", ErrInvalidCursor, after)
		}
		start = i + 1
	}
	end := min(start+limit, len(all))
	page := EventPage{Events: all[start:end], Next: after, More: end < len(all)}
	if end > start {
		page.Next = all[end-1].ID
	}
	return page, nil
}

func pageSize(n, def, maxN int) (int, error) {
	switch {
	case n == 0:
		return def, nil
	case n < 0 || n > maxN:
		return 0, fmt.Errorf("%w: limit must be between 1 and %d, got %d", ErrInvalid, maxN, n)
	}
	return n, nil
}

// WorkerRuns is what a worker's live connection says about supervised
// runs: whether it takes them (it negotiated managed_runs) and whether it
// can run an agent as its run user (it listed isolation_run_user, D-049).
// Connected is false while the worker is offline, and then nothing is
// known.
type WorkerRuns struct {
	Connected bool
	Available bool
	RunUser   bool
}

// Worker reports what workerID's live connection offers for supervised
// runs. It reads memory only and does not check who owns the worker.
func (s *Service) Worker(workerID string) WorkerRuns {
	connected, managed := s.conns.ManagedRuns(workerID)
	if !connected {
		return WorkerRuns{}
	}
	_, runUser := s.conns.RunUser(workerID)
	return WorkerRuns{Connected: true, Available: managed, RunUser: managed && runUser}
}
