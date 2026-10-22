package terminals_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
)

var fixedClock = clock.NewFake(time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC))

func newService(st store.Store) *terminals.Service {
	return terminals.New(st, fixedClock, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func seedWorker(t *testing.T, st store.Store, id string) {
	t.Helper()
	now := fixedClock.Now()
	err := st.InTx(context.Background(), func(tx store.Tx) error {
		_, err := tx.UpsertWorker(context.Background(), worker.Worker{ID: id, FirstSeenAt: now, LastConnectedAt: now})
		return err
	})
	if err != nil {
		t.Fatalf("seed worker: %v", err)
	}
}

func TestEnsureIsIdempotentAndWritesOneEvent(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)

	a, err := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	b, err := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")
	if err != nil {
		t.Fatalf("ensure again: %v", err)
	}
	if a.ID != b.ID {
		t.Fatalf("got two sessions %q and %q, want one", a.ID, b.ID)
	}
	if !strings.HasPrefix(a.ID, "tsess_") {
		t.Fatalf("id = %q, want a tsess_ id", a.ID)
	}

	evts, err := st.ListEventsUnscoped(ctx, events.SubjectTerminalSession, a.ID)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(evts) != 1 || evts[0].Type != events.TerminalSessionStarted {
		t.Fatalf("events = %v, want exactly one terminal_session.started", evts)
	}
}

func TestEnsureRefusesADifferentAgent(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)

	if _, err := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project"); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	_, err := svc.Ensure(ctx, "worker_x", "ro-main", "codex", "/srv/project")
	if !errors.Is(err, terminals.ErrAgentMismatch) {
		t.Fatalf("err = %v, want ErrAgentMismatch", err)
	}
}

func TestRecordInputStoresCountsNotBytes(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)
	cs, _ := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")

	if err := svc.RecordInput(ctx, cs.ID, 12); err != nil {
		t.Fatalf("record input: %v", err)
	}

	evts, _ := st.ListEventsUnscoped(ctx, events.SubjectTerminalSession, cs.ID)
	last := evts[len(evts)-1]
	if last.Type != events.TerminalSessionInputSent {
		t.Fatalf("type = %q", last.Type)
	}
	if got := last.Payload["bytes"]; got != 12 && got != float64(12) {
		t.Fatalf("payload bytes = %v, want 12", got)
	}
	if len(last.Payload) != 1 {
		t.Fatalf("payload = %v, want only a byte count and no input content", last.Payload)
	}
}

func TestRecordInputRejectsANegativeCount(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)
	cs, _ := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")
	before, _ := st.ListEventsUnscoped(ctx, events.SubjectTerminalSession, cs.ID)

	if err := svc.RecordInput(ctx, cs.ID, -1); err == nil {
		t.Fatal("record input accepted a negative byte count")
	}
	after, _ := st.ListEventsUnscoped(ctx, events.SubjectTerminalSession, cs.ID)
	if len(after) != len(before) {
		t.Fatalf("events = %d, want %d: a rejected count must write nothing", len(after), len(before))
	}
}

func TestRecordExitEndsTheSession(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)
	cs, _ := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")

	if err := svc.RecordExit(ctx, cs.ID); err != nil {
		t.Fatalf("record exit: %v", err)
	}
	got, err := st.GetTerminalSession(ctx, cs.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.EndedAt == nil {
		t.Fatal("EndedAt is nil, want it set")
	}
}

// A worker may report the same exit again after a reconnect.
func TestRecordExitTwiceWritesOneEvent(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)
	cs, _ := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")

	for i := range 2 {
		if err := svc.RecordExit(ctx, cs.ID); err != nil {
			t.Fatalf("record exit #%d: %v", i+1, err)
		}
	}
	evts, _ := st.ListEventsUnscoped(ctx, events.SubjectTerminalSession, cs.ID)
	exits := 0
	for _, e := range evts {
		if e.Type == events.TerminalSessionExited {
			exits++
		}
	}
	if exits != 1 {
		t.Fatalf("got %d exited events, want 1", exits)
	}

	if err := svc.RecordExit(ctx, "tsess_00000000000000000000000000"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("exit of an unknown session: err = %v, want ErrNotFound", err)
	}
}

// After an exit the same tmux name starts a new session.
func TestEnsureAfterExitStartsANewSession(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)
	first, _ := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")
	if err := svc.RecordExit(ctx, first.ID); err != nil {
		t.Fatalf("record exit: %v", err)
	}
	fixedClock.Advance(time.Second)

	second, err := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if second.ID == first.ID {
		t.Fatal("got the ended session back, want a new one")
	}
}

func TestListAndWorkerOf(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)
	cs, _ := svc.Ensure(ctx, "worker_x", "ro-main", "claude-code", "/srv/project")

	list, err := svc.List(ctx, "worker_x")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].ID != cs.ID {
		t.Fatalf("list = %v, want the one session", list)
	}

	w, err := svc.WorkerOf(ctx, cs.ID)
	if err != nil || w != "worker_x" {
		t.Fatalf("WorkerOf = %q, %v; want worker_x", w, err)
	}
	if _, err := svc.WorkerOf(ctx, "tsess_00000000000000000000000000"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("WorkerOf unknown: err = %v, want ErrNotFound", err)
	}
}

// Changing RO_AGENT under a live session must not relabel it.
func TestAnnounceRefusesADifferentAgent(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	seedWorker(t, st, "worker_x")
	svc := newService(st)

	first := svc.Announce(ctx, "worker_x", &workerv1.SessionAnnounce{
		TmuxName: "ro-main", WorkspaceDir: "/srv/project", AgentType: "claude-code"})
	if first.GetSessionId() == "" || first.GetRefusal() != workerv1.SessionAssigned_REFUSAL_UNSPECIFIED {
		t.Fatalf("first announce = %v, want an id", first)
	}

	again := svc.Announce(ctx, "worker_x", &workerv1.SessionAnnounce{
		TmuxName: "ro-main", WorkspaceDir: "/srv/project", AgentType: "claude-code"})
	if again.GetSessionId() != first.GetSessionId() {
		t.Fatalf("re-announce got %q, want the same id %q", again.GetSessionId(), first.GetSessionId())
	}

	other := svc.Announce(ctx, "worker_x", &workerv1.SessionAnnounce{
		TmuxName: "ro-main", WorkspaceDir: "/srv/project", AgentType: "codex"})
	if other.GetRefusal() != workerv1.SessionAssigned_REFUSAL_AGENT_MISMATCH || other.GetSessionId() != "" {
		t.Fatalf("mismatched announce = %v, want an AGENT_MISMATCH refusal", other)
	}
	if !strings.Contains(other.GetDetail(), "claude-code") || !strings.Contains(other.GetDetail(), "codex") {
		t.Fatalf("detail = %q, want both agent names", other.GetDetail())
	}
}

func TestAnnounceRefusesEmptyFields(t *testing.T) {
	svc := newService(memory.New())
	got := svc.Announce(context.Background(), "worker_x", &workerv1.SessionAnnounce{TmuxName: "ro-main"})
	if got.GetRefusal() != workerv1.SessionAssigned_REFUSAL_INVALID {
		t.Fatalf("got %v, want REFUSAL_INVALID", got)
	}
}

// Internal errors are logged, and the worker gets a generic detail.
func TestAnnounceHidesInternalErrors(t *testing.T) {
	svc := newService(memory.New()) // no worker row: the insert fails
	got := svc.Announce(context.Background(), "worker_missing", &workerv1.SessionAnnounce{
		TmuxName: "ro-main", WorkspaceDir: "/srv/project", AgentType: "claude-code"})
	if got.GetRefusal() != workerv1.SessionAssigned_REFUSAL_INVALID || got.GetSessionId() != "" {
		t.Fatalf("got %v, want REFUSAL_INVALID", got)
	}
	if strings.Contains(got.GetDetail(), "worker_missing") {
		t.Fatalf("detail %q leaks internal error text", got.GetDetail())
	}
}
