// Package storetest is the contract every store.Store implementation must
// satisfy. Implementations call Run from their own tests, which keeps the
// in-memory fake honest against PostgreSQL.
package storetest

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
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
		"TerminalSessionsOneLivePerName":               testTerminalSessions,
		"TerminalSessionNeedsAKnownWorker":             testTerminalSessionUnknownWorker,
		"TerminalSessionConcurrentEnsure":              testTerminalSessionConcurrentEnsure,
		"TerminalSessionEnsureReturnsStoredRow":        testTerminalSessionStoredRow,
		"TerminalSessionReplacedInOneTransaction":      testTerminalSessionReplaced,
		"TerminalSessionKeepsTheRequestThatStartedIt":  testTerminalSessionStartRequest,
		"TerminalSessionMainHasNoStartRequest":         testTerminalSessionNoStartRequest,
		"TerminalSessionStartRequestIsWellFormed":      testTerminalSessionBadStartRequest,
		"TerminalSessionKeepsItsRole":                  testTerminalSessionRole,
		"WorkerNameAndIconBelongToTheOwner":            testWorkerNameAndIcon,
		"SetWorkerNameOrIconNeedsAKnownWorker":         testSetWorkerAppearanceUnknown,
		"WorkerTagsAndNotesBelongToTheOwner":           testWorkerTagsAndNotes,
		"SetWorkerTagsOrNotesNeedsAKnownWorker":        testSetWorkerTagsNotesUnknown,
	}
	maps.Copy(tests, authTests)
	maps.Copy(tests, runTests)
	maps.Copy(tests, workspaceMemoryTests)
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
	got, err := s.GetWorker(ctx, w.ID, "")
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

// The owner's name and icon are written when the worker is created, never by
// a later upsert (a hello or a re-join), and only by their setters after
// that (D-032).
func testWorkerNameAndIcon(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	w.Name, w.Icon = "brave-otter", "rocket:violet"
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })

	again := w
	again.Name, again.Icon = "other", "cat:red" // a later upsert must not apply these
	again.DisplayName = "new-host"
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, again); return err })
	got, err := s.GetWorker(ctx, w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Worker.Name != "brave-otter" || got.Worker.Icon != "rocket:violet" || got.Worker.DisplayName != "new-host" {
		t.Fatalf("after re-upsert: name %q icon %q display %q, want brave-otter, rocket:violet, new-host",
			got.Worker.Name, got.Worker.Icon, got.Worker.DisplayName)
	}

	tx(t, s, func(tx store.Tx) error {
		prev, err := tx.SetWorkerName(ctx, w.ID, "build-box")
		if err == nil && prev != "brave-otter" {
			t.Errorf("SetWorkerName previous = %q, want brave-otter", prev)
		}
		if err != nil {
			return err
		}
		prev, err = tx.SetWorkerIcon(ctx, w.ID, "")
		if err == nil && prev != "rocket:violet" {
			t.Errorf("SetWorkerIcon previous = %q, want rocket:violet", prev)
		}
		return err
	})
	got, err = s.GetWorker(ctx, w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Worker.Name != "build-box" || got.Worker.Icon != "" {
		t.Errorf("after set: name %q icon %q, want build-box and none", got.Worker.Name, got.Worker.Icon)
	}

	tx(t, s, func(tx store.Tx) error {
		prev, err := tx.SetWorkerName(ctx, w.ID, "")
		if err == nil && prev != "build-box" {
			t.Errorf("clearing: previous = %q, want build-box", prev)
		}
		return err
	})
	list, err := s.ListWorkers(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Worker.Name != "" || list[0].Worker.DisplayName != "new-host" {
		t.Errorf("after clearing: %+v", list)
	}
}

func testSetWorkerAppearanceUnknown(t *testing.T, s store.Store) {
	ctx := context.Background()
	id := ids.New(ids.Worker)
	err := s.InTx(ctx, func(tx store.Tx) error { _, err := tx.SetWorkerName(ctx, id, "x"); return err })
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetWorkerName on unknown worker: %v, want ErrNotFound", err)
	}
	err = s.InTx(ctx, func(tx store.Tx) error { _, err := tx.SetWorkerIcon(ctx, id, "cat:red"); return err })
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetWorkerIcon on unknown worker: %v, want ErrNotFound", err)
	}
}

// Tags and notes start empty, are never written by an upsert (not even the
// one that creates the worker), and change only through their setters
// (D-034).
func testWorkerTagsAndNotes(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	w.Tags, w.Notes = []string{"from-hello"}, "from hello" // an upsert must not apply these
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })
	got, err := s.GetWorker(ctx, w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Worker.Tags == nil || len(got.Worker.Tags) != 0 || got.Worker.Notes != "" {
		t.Fatalf("new worker: tags %#v notes %q, want an empty non-nil slice and none", got.Worker.Tags, got.Worker.Notes)
	}

	tags := []string{"acme-api", "gpu"}
	tx(t, s, func(tx store.Tx) error {
		prev, err := tx.SetWorkerTags(ctx, w.ID, tags)
		if err == nil && (prev == nil || len(prev) != 0) {
			t.Errorf("SetWorkerTags previous = %#v, want an empty non-nil slice", prev)
		}
		if err != nil {
			return err
		}
		prev2, err := tx.SetWorkerNotes(ctx, w.ID, "line one\nline two")
		if err == nil && prev2 != "" {
			t.Errorf("SetWorkerNotes previous = %q, want none", prev2)
		}
		return err
	})
	tags[0] = "changed-by-caller" // the store must have kept its own copy

	again := w
	again.DisplayName = "new-host"
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, again); return err })
	got, err = s.GetWorker(ctx, w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Worker.Tags, []string{"acme-api", "gpu"}) || got.Worker.Notes != "line one\nline two" {
		t.Fatalf("after re-upsert: tags %v notes %q", got.Worker.Tags, got.Worker.Notes)
	}

	tx(t, s, func(tx store.Tx) error {
		prev, err := tx.SetWorkerTags(ctx, w.ID, nil)
		if err == nil && !slices.Equal(prev, []string{"acme-api", "gpu"}) {
			t.Errorf("clearing tags: previous = %v", prev)
		}
		if err != nil {
			return err
		}
		prev2, err := tx.SetWorkerNotes(ctx, w.ID, "")
		if err == nil && prev2 != "line one\nline two" {
			t.Errorf("clearing notes: previous = %q", prev2)
		}
		return err
	})
	list, err := s.ListWorkers(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Worker.Tags == nil || len(list[0].Worker.Tags) != 0 || list[0].Worker.Notes != "" {
		t.Errorf("after clearing: %+v", list)
	}
}

func testSetWorkerTagsNotesUnknown(t *testing.T, s store.Store) {
	ctx := context.Background()
	id := ids.New(ids.Worker)
	err := s.InTx(ctx, func(tx store.Tx) error { _, err := tx.SetWorkerTags(ctx, id, []string{"x"}); return err })
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetWorkerTags on unknown worker: %v, want ErrNotFound", err)
	}
	err = s.InTx(ctx, func(tx store.Tx) error { _, err := tx.SetWorkerNotes(ctx, id, "x"); return err })
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetWorkerNotes on unknown worker: %v, want ErrNotFound", err)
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

	got, err := s.GetWorker(ctx, w.ID, "")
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
	if _, err := s.GetWorker(ctx, w.ID, ""); !errors.Is(err, store.ErrNotFound) {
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

	got, err := s.ListEventsUnscoped(ctx, events.SubjectWorker, subject)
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
	if _, err := s.GetWorker(context.Background(), ids.New(ids.Worker), ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func newTerminalSession(workerID string, at time.Time) store.TerminalSessionRecord {
	return store.TerminalSessionRecord{
		ID: ids.New(ids.TerminalSession), WorkerID: workerID, TmuxName: "ro-main",
		AgentType: "claude-code", WorkspaceDir: "/srv/project", Status: "running", StartedAt: at,
	}
}

// A session replaced under the same tmux name (D-035) ends and its
// successor is created in one transaction: the one-live-per-name rule holds
// at every statement, not only at commit.
func testTerminalSessionReplaced(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })
	old := newTerminalSession(w.ID, t0)
	tx(t, s, func(tx store.Tx) error { _, _, err := tx.EnsureTerminalSession(ctx, old); return err })

	next := newTerminalSession(w.ID, t0.Add(time.Minute))
	next.AgentType = "codex"
	tx(t, s, func(tx store.Tx) error {
		if err := tx.EndTerminalSession(ctx, old.ID, t0.Add(time.Minute)); err != nil {
			return err
		}
		got, created, err := tx.EnsureTerminalSession(ctx, next)
		if err == nil && (!created || got.ID != next.ID) {
			t.Errorf("ensure after ending the live row = %+v, created %v; want the new row", got, created)
		}
		return err
	})
	if got, err := s.GetTerminalSession(ctx, old.ID); err != nil || got.Live() {
		t.Fatalf("replaced row = %+v, %v; want ended", got, err)
	}
	if got, err := s.GetTerminalSession(ctx, next.ID); err != nil || !got.Live() || got.AgentType != "codex" {
		t.Fatalf("new row = %+v, %v; want live codex", got, err)
	}
}

func testTerminalSessions(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })

	want := newTerminalSession(w.ID, t0)
	var first store.TerminalSessionRecord
	tx(t, s, func(tx store.Tx) error {
		got, created, err := tx.EnsureTerminalSession(ctx, want)
		if err == nil && !created {
			t.Error("first ensure: created = false")
		}
		first = got
		return err
	})
	if first != want {
		t.Errorf("first ensure returned %+v, want %+v", first, want)
	}

	// Ensuring again with a different candidate id returns the live row.
	second := newTerminalSession(w.ID, t0.Add(time.Hour))
	tx(t, s, func(tx store.Tx) error {
		got, created, err := tx.EnsureTerminalSession(ctx, second)
		if err == nil && created {
			t.Error("second ensure: created = true")
		}
		if got.ID != first.ID || got.AgentType != "claude-code" {
			t.Errorf("second ensure returned %+v, want the live row %q with its agent type", got, first.ID)
		}
		return err
	})

	got, err := s.GetTerminalSession(ctx, first.ID)
	if err != nil || got != first {
		t.Fatalf("get = %+v, %v; want %+v", got, err, first)
	}

	ended := t0.Add(2 * time.Hour)
	tx(t, s, func(tx store.Tx) error { return tx.EndTerminalSession(ctx, first.ID, ended) })
	got, err = s.GetTerminalSession(ctx, first.ID)
	if err != nil || got.EndedAt == nil || !got.EndedAt.Equal(ended) {
		t.Fatalf("after end: %+v, %v; want EndedAt %v", got, err, ended)
	}
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.EndTerminalSession(ctx, first.ID, ended) }); err == nil {
		t.Error("ending an ended session: err = nil")
	}

	// With the first ended, the same name gets a fresh row.
	third := newTerminalSession(w.ID, t0.Add(3*time.Hour))
	tx(t, s, func(tx store.Tx) error {
		got, created, err := tx.EnsureTerminalSession(ctx, third)
		if err == nil && (!created || got.ID != third.ID) {
			t.Errorf("ensure after end = %+v, created=%v; want the new row", got, created)
		}
		return err
	})

	list, err := s.ListTerminalSessions(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != third.ID || list[1].ID != first.ID {
		t.Errorf("list = %+v, want [%s %s], newest first", list, third.ID, first.ID)
	}
	if list, err := s.ListTerminalSessions(ctx, "worker_unknown"); err != nil || len(list) != 0 {
		t.Errorf("list for unknown worker = %v, %v; want empty and no error", list, err)
	}

	if _, err := s.GetTerminalSession(ctx, ids.New(ids.TerminalSession)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("get unknown: err = %v, want ErrNotFound", err)
	}
}

func testTerminalSessionUnknownWorker(t *testing.T, s store.Store) {
	ctx := context.Background()
	err := s.InTx(ctx, func(tx store.Tx) error {
		_, _, err := tx.EnsureTerminalSession(ctx, newTerminalSession(ids.New(ids.Worker), t0))
		return err
	})
	if err == nil {
		t.Fatal("ensure for an unknown worker: err = nil")
	}
}

// Two announces for the same name racing each other must agree on one row.
func testTerminalSessionConcurrentEnsure(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })

	const n = 8
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		got     = map[string]bool{}
		created int
	)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.InTx(ctx, func(tx store.Tx) error {
				r, c, err := tx.EnsureTerminalSession(ctx, newTerminalSession(w.ID, t0))
				if err != nil {
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				got[r.ID] = true
				if c {
					created++
				}
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(got) != 1 || created != 1 {
		t.Fatalf("%d concurrent ensures returned %d ids and created %d rows; want 1 and 1", n, len(got), created)
	}
}

// Ensure returns the row as a later Get will, even for a start time that is
// not UTC and is finer than the store keeps.
func testTerminalSessionStoredRow(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })

	at := t0.Add(123456789 * time.Nanosecond).In(time.FixedZone("UTC+5:30", 5*3600+1800))
	var created store.TerminalSessionRecord
	tx(t, s, func(tx store.Tx) error {
		r, _, err := tx.EnsureTerminalSession(ctx, newTerminalSession(w.ID, at))
		created = r
		return err
	})
	got, err := s.GetTerminalSession(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != created {
		t.Fatalf("Get = %+v, Ensure returned %+v; want identical records", got, created)
	}
	if !got.StartedAt.Equal(at.Truncate(time.Microsecond)) {
		t.Fatalf("StartedAt = %v, want %v to the microsecond", got.StartedAt, at)
	}
}

// A session records the start request whose announce created it (D-051),
// and no later ensure of the live row changes it: not one naming another
// request, nor one naming none.
func testTerminalSessionStartRequest(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })

	req := ids.New(ids.TerminalRequest)
	want := newTerminalSession(w.ID, t0)
	want.StartRequestID = req
	tx(t, s, func(tx store.Tx) error {
		got, created, err := tx.EnsureTerminalSession(ctx, want)
		if err == nil && (!created || got.StartRequestID != req) {
			t.Errorf("create = %+v, created %v; want StartRequestID %q", got, created, req)
		}
		return err
	})

	for _, later := range []string{ids.New(ids.TerminalRequest), ""} {
		again := newTerminalSession(w.ID, t0.Add(time.Minute))
		again.StartRequestID = later
		tx(t, s, func(tx store.Tx) error {
			got, created, err := tx.EnsureTerminalSession(ctx, again)
			if err == nil && (created || got.ID != want.ID || got.StartRequestID != req) {
				t.Errorf("ensure with %q = %+v, created %v; want row %s still naming %q", later, got, created, want.ID, req)
			}
			return err
		})
	}

	if got, err := s.GetTerminalSession(ctx, want.ID); err != nil || got.StartRequestID != req {
		t.Fatalf("get = %+v, %v; want StartRequestID %q", got, err, req)
	}
	list, err := s.ListTerminalSessions(ctx, w.ID)
	if err != nil || len(list) != 1 || list[0].StartRequestID != req {
		t.Fatalf("list = %+v, %v; want one row naming %q", list, err, req)
	}
}

// A main session, or one found on reconnect, names no start request.
func testTerminalSessionNoStartRequest(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })

	main := newTerminalSession(w.ID, t0)
	tx(t, s, func(tx store.Tx) error {
		got, _, err := tx.EnsureTerminalSession(ctx, main)
		if err == nil && got.StartRequestID != "" {
			t.Errorf("create = %+v; want no StartRequestID", got)
		}
		return err
	})
	if got, err := s.GetTerminalSession(ctx, main.ID); err != nil || got.StartRequestID != "" {
		t.Fatalf("get = %+v, %v; want no StartRequestID", got, err)
	}
	list, err := s.ListTerminalSessions(ctx, w.ID)
	if err != nil || len(list) != 1 || list[0].StartRequestID != "" {
		t.Fatalf("list = %+v, %v; want one row with no StartRequestID", list, err)
	}
}

// A start request id is empty or treq_ and 26 characters, as the API says.
func testTerminalSessionBadStartRequest(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })

	for _, bad := range []string{"treq_short", "tsess_" + strings.Repeat("0", 26), "TREQ_" + strings.Repeat("0", 26)} {
		cs := newTerminalSession(w.ID, t0)
		cs.StartRequestID = bad
		err := s.InTx(ctx, func(tx store.Tx) error { _, _, err := tx.EnsureTerminalSession(ctx, cs); return err })
		if err == nil {
			t.Errorf("ensure with start request %q: err = nil", bad)
		}
	}
	if list, err := s.ListTerminalSessions(ctx, w.ID); err != nil || len(list) != 0 {
		t.Fatalf("list = %+v, %v; want no rows", list, err)
	}
}

// A session keeps the role it was created with (D-046): "home" or "", and
// nothing else.
func testTerminalSessionRole(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })

	home := newTerminalSession(w.ID, t0)
	home.TmuxName, home.Role = "ro-home", store.RoleHome
	tx(t, s, func(tx store.Tx) error {
		got, created, err := tx.EnsureTerminalSession(ctx, home)
		if err == nil && (!created || got.Role != store.RoleHome) {
			t.Errorf("create = %+v, created %v; want role home", got, created)
		}
		return err
	})
	again := newTerminalSession(w.ID, t0.Add(time.Minute))
	again.TmuxName = "ro-home"
	tx(t, s, func(tx store.Tx) error {
		got, created, err := tx.EnsureTerminalSession(ctx, again)
		if err == nil && (created || got.ID != home.ID || got.Role != store.RoleHome) {
			t.Errorf("ensure with no role = %+v, created %v; want row %s, still home", got, created, home.ID)
		}
		return err
	})
	main := newTerminalSession(w.ID, t0)
	tx(t, s, func(tx store.Tx) error { _, _, err := tx.EnsureTerminalSession(ctx, main); return err })

	if got, err := s.GetTerminalSession(ctx, home.ID); err != nil || got.Role != store.RoleHome {
		t.Fatalf("get = %+v, %v; want role home", got, err)
	}
	list, err := s.ListTerminalSessions(ctx, w.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	for _, r := range list {
		if want := map[string]string{home.ID: store.RoleHome, main.ID: ""}[r.ID]; r.Role != want {
			t.Errorf("listed %s with role %q, want %q", r.ID, r.Role, want)
		}
	}

	bad := newTerminalSession(w.ID, t0)
	bad.TmuxName, bad.Role = "ro-abcd", "main"
	if err := s.InTx(ctx, func(tx store.Tx) error { _, _, err := tx.EnsureTerminalSession(ctx, bad); return err }); err == nil {
		t.Fatal("ensure with role \"main\": err = nil")
	}
}
