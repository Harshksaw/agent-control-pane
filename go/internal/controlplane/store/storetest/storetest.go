// Package storetest is the contract every store.Store implementation must
// satisfy. Implementations call Run from their own tests, which keeps the
// in-memory fake honest against PostgreSQL.
package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Run executes the contract against stores produced by newStore. Each subtest
// gets a fresh, empty store.
func Run(t *testing.T, newStore func(t *testing.T) store.Store) {
	t.Helper()
	tests := map[string]func(*testing.T, store.Store){
		"UpsertWorkerReportsCreationAndKeepsFirstSeen": testUpsert,
		"OneOpenSessionPerWorker":                      testOneOpenSession,
		"HeartbeatAndEnd":                              testHeartbeatAndEnd,
		"StaleSessions":                                testStaleSessions,
		"RollbackOnError":                              testRollback,
		"EventsAppendInOrder":                          testEvents,
		"GetWorkerNotFound":                            testNotFound,
	}
	for name, fn := range tests {
		t.Run(name, func(t *testing.T) { fn(t, newStore(t)) })
	}
}

// Postgres stores microseconds; use whole seconds so values round-trip exactly.
var t0 = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

func newWorker(at time.Time) worker.Worker {
	return worker.Worker{
		ID: ids.New(ids.Worker), DisplayName: "test-host", OS: "linux", Architecture: "amd64",
		WorkerVersion: "0.1.0", FirstSeenAt: at, LastConnectedAt: at,
		Capabilities: worker.Capabilities{Agents: []string{"claude-code"}, Features: []string{}, CPUCount: 4},
	}
}

func newSession(workerID string, at time.Time) worker.Session {
	return worker.Session{
		ID: ids.New(ids.WorkerSession), WorkerID: workerID, ProtocolVersion: worker.ProtocolV1,
		WorkerVersion: "0.1.0", StartedAt: at, LastHeartbeatAt: at,
	}
}

func tx(t *testing.T, s store.Store, fn func(store.Tx) error) {
	t.Helper()
	if err := s.InTx(context.Background(), fn); err != nil {
		t.Fatal(err)
	}
}

func testUpsert(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error {
		created, err := tx.UpsertWorker(ctx, w)
		if err == nil && !created {
			t.Error("first upsert: created = false")
		}
		return err
	})
	w2 := w
	w2.FirstSeenAt = t0.Add(time.Hour) // must be ignored
	w2.LastConnectedAt = t0.Add(time.Hour)
	w2.DisplayName = "renamed"
	tx(t, s, func(tx store.Tx) error {
		created, err := tx.UpsertWorker(ctx, w2)
		if err == nil && created {
			t.Error("second upsert: created = true")
		}
		return err
	})
	got, err := s.GetWorker(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Worker.FirstSeenAt.Equal(t0) || !got.Worker.LastConnectedAt.Equal(t0.Add(time.Hour)) || got.Worker.DisplayName != "renamed" {
		t.Errorf("unexpected worker after update: %+v", got.Worker)
	}
	if got.Worker.Capabilities.CPUCount != 4 || len(got.Worker.Capabilities.Agents) != 1 {
		t.Errorf("capabilities did not round-trip: %+v", got.Worker.Capabilities)
	}
	if got.LatestSession != nil {
		t.Errorf("expected no session, got %+v", got.LatestSession)
	}
}

func testOneOpenSession(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	first := newSession(w.ID, t0)
	tx(t, s, func(tx store.Tx) error {
		if _, err := tx.UpsertWorker(ctx, w); err != nil {
			return err
		}
		return tx.InsertSession(ctx, first)
	})

	err := s.InTx(ctx, func(tx store.Tx) error { return tx.InsertSession(ctx, newSession(w.ID, t0)) })
	if err == nil {
		t.Fatal("second open session for the same worker was accepted")
	}

	second := newSession(w.ID, t0.Add(time.Minute))
	tx(t, s, func(tx store.Tx) error {
		ended, err := tx.EndOpenSessions(ctx, w.ID, worker.EndSuperseded, t0.Add(time.Minute))
		if err != nil {
			return err
		}
		if len(ended) != 1 || ended[0].ID != first.ID {
			t.Errorf("ended = %+v, want [%s]", ended, first.ID)
		}
		return tx.InsertSession(ctx, second)
	})

	got, err := s.GetWorker(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LatestSession == nil || got.LatestSession.ID != second.ID || !got.LatestSession.Open() {
		t.Errorf("latest session = %+v, want open %s", got.LatestSession, second.ID)
	}
	tx(t, s, func(tx store.Tx) error {
		old, err := tx.GetSessionForUpdate(ctx, first.ID)
		if err == nil && (old.Open() || old.EndReason != worker.EndSuperseded) {
			t.Errorf("first session = %+v, want ended superseded", old)
		}
		return err
	})
}

func testHeartbeatAndEnd(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	sess := newSession(w.ID, t0)
	hb := t0.Add(10 * time.Second)
	tx(t, s, func(tx store.Tx) error {
		if _, err := tx.UpsertWorker(ctx, w); err != nil {
			return err
		}
		if err := tx.InsertSession(ctx, sess); err != nil {
			return err
		}
		return tx.RecordHeartbeat(ctx, sess.ID, 7, hb)
	})
	tx(t, s, func(tx store.Tx) error {
		got, err := tx.GetSessionForUpdate(ctx, sess.ID)
		if err == nil && (got.LastSequence != 7 || !got.LastHeartbeatAt.Equal(hb)) {
			t.Errorf("heartbeat not recorded: %+v", got)
		}
		if err != nil {
			return err
		}
		return tx.EndSession(ctx, sess.ID, worker.EndDisconnected, hb)
	})
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.RecordHeartbeat(ctx, sess.ID, 8, hb) }); err == nil {
		t.Error("heartbeat on ended session was accepted")
	}
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.EndSession(ctx, sess.ID, worker.EndDisconnected, hb) }); err == nil {
		t.Error("ending an ended session was accepted")
	}
	if err := s.InTx(ctx, func(tx store.Tx) error {
		_, err := tx.GetSessionForUpdate(ctx, ids.New(ids.WorkerSession))
		return err
	}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown session: err = %v, want ErrNotFound", err)
	}
}

func testStaleSessions(t *testing.T, s store.Store) {
	ctx := context.Background()
	fresh, stale := newWorker(t0), newWorker(t0)
	fs, ss := newSession(fresh.ID, t0.Add(time.Minute)), newSession(stale.ID, t0)
	tx(t, s, func(tx store.Tx) error {
		for _, w := range []worker.Worker{fresh, stale} {
			if _, err := tx.UpsertWorker(ctx, w); err != nil {
				return err
			}
		}
		if err := tx.InsertSession(ctx, fs); err != nil {
			return err
		}
		return tx.InsertSession(ctx, ss)
	})
	tx(t, s, func(tx store.Tx) error {
		got, err := tx.OpenSessionsHeartbeatBefore(ctx, t0.Add(30*time.Second))
		if err == nil && (len(got) != 1 || got[0].ID != ss.ID) {
			t.Errorf("stale = %+v, want [%s]", got, ss.ID)
		}
		return err
	})
}

func testRollback(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	boom := errors.New("boom")
	err := s.InTx(ctx, func(tx store.Tx) error {
		if _, err := tx.UpsertWorker(ctx, w); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx error = %v, want boom", err)
	}
	if _, err := s.GetWorker(ctx, w.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("worker survived rollback: err = %v", err)
	}
}

func testEvents(t *testing.T, s store.Store) {
	ctx := context.Background()
	subject := ids.New(ids.Worker)
	e1 := events.New(events.WorkerRegistered, events.SubjectWorker, subject, t0, map[string]any{"os": "linux"})
	e2 := events.New(events.WorkerSessionOpened, events.SubjectWorker, subject, t0, nil)
	other := events.New(events.WorkerRegistered, events.SubjectWorker, ids.New(ids.Worker), t0, nil)
	tx(t, s, func(tx store.Tx) error { return tx.AppendEvents(ctx, e1, e2, other) })

	got, err := s.ListEvents(ctx, events.SubjectWorker, subject)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != e1.ID || got[1].ID != e2.ID {
		t.Fatalf("events = %+v", got)
	}
	if got[0].Payload["os"] != "linux" || !got[0].OccurredAt.Equal(t0) || got[0].SchemaVersion != 1 {
		t.Errorf("event did not round-trip: %+v", got[0])
	}
}

func testNotFound(t *testing.T, s store.Store) {
	if _, err := s.GetWorker(context.Background(), ids.New(ids.Worker)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
