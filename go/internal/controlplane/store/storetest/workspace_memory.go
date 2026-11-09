package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Workspace memory (D-078): the owner's view of a worker's page and the
// owner's names for its tabs.

var workspaceMemoryTests = map[string]func(*testing.T, store.Store){
	"WorkerViewBelongsToTheOwner":               testWorkerView,
	"SetWorkerViewNeedsAKnownWorker":            testSetWorkerViewUnknown,
	"TerminalSessionTitleBelongsToTheOwner":     testTerminalSessionTitle,
	"TerminalSessionCreatedWithATitleKeepsIt":   testTerminalSessionCreatedWithTitle,
	"SetTerminalSessionTitleNeedsAKnownSession": testSetTerminalSessionTitleUnknown,
}

func testWorkerView(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	w.ViewTab, w.ViewPanel = "ro-main", "details" // an upsert must not apply these
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })
	got, err := s.GetWorker(ctx, w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Worker.ViewTab != "" || got.Worker.ViewPanel != "" {
		t.Fatalf("new worker's view = %q/%q, want none", got.Worker.ViewTab, got.Worker.ViewPanel)
	}

	tx(t, s, func(tx store.Tx) error { return tx.SetWorkerView(ctx, w.ID, "ro-ab2c", "activity") })
	again := w
	again.DisplayName, again.LastConnectedAt = "new-host", t0.Add(time.Hour)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, again); return err })
	got, err = s.GetWorker(ctx, w.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Worker.ViewTab != "ro-ab2c" || got.Worker.ViewPanel != "activity" {
		t.Fatalf("after a hello: view = %q/%q, want ro-ab2c/activity", got.Worker.ViewTab, got.Worker.ViewPanel)
	}

	tx(t, s, func(tx store.Tx) error { return tx.SetWorkerView(ctx, w.ID, "", "sessions") })
	list, err := s.ListWorkers(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Worker.ViewTab != "" || list[0].Worker.ViewPanel != "sessions" {
		t.Errorf("after clearing the tab: %+v", list)
	}
}

func testSetWorkerViewUnknown(t *testing.T, s store.Store) {
	ctx := context.Background()
	err := s.InTx(ctx, func(tx store.Tx) error { return tx.SetWorkerView(ctx, ids.New(ids.Worker), "ro-main", "terminal") })
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetWorkerView on unknown worker: %v, want ErrNotFound", err)
	}
}

func testTerminalSessionTitle(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })
	ts := newTerminalSession(w.ID, t0)
	tx(t, s, func(tx store.Tx) error { _, _, err := tx.EnsureTerminalSession(ctx, ts); return err })
	if got, err := s.GetTerminalSession(ctx, ts.ID); err != nil || got.Title != "" {
		t.Fatalf("new session = %+v, %v; want no title", got, err)
	}

	tx(t, s, func(tx store.Tx) error {
		prev, err := tx.SetTerminalSessionTitle(ctx, ts.ID, "Auth refactor ✓")
		if err == nil && prev != "" {
			t.Errorf("first title: previous = %q, want none", prev)
		}
		return err
	})
	// A later announce of the live row never changes it.
	tx(t, s, func(tx store.Tx) error {
		again := newTerminalSession(w.ID, t0.Add(time.Minute))
		got, created, err := tx.EnsureTerminalSession(ctx, again)
		if err == nil && (created || got.Title != "Auth refactor ✓") {
			t.Errorf("ensure of the live row = %+v, created %v; want the stored title", got, created)
		}
		return err
	})
	// An ended session can be renamed too: its tab stays until closed.
	tx(t, s, func(tx store.Tx) error { return tx.EndTerminalSession(ctx, ts.ID, t0.Add(2*time.Minute)) })
	tx(t, s, func(tx store.Tx) error {
		prev, err := tx.SetTerminalSessionTitle(ctx, ts.ID, "Done")
		if err == nil && prev != "Auth refactor ✓" {
			t.Errorf("rename after end: previous = %q", prev)
		}
		return err
	})
	list, err := s.ListTerminalSessions(ctx, w.ID)
	if err != nil || len(list) != 1 || list[0].Title != "Done" {
		t.Fatalf("list = %+v, %v; want the title Done", list, err)
	}
	tx(t, s, func(tx store.Tx) error { _, err := tx.SetTerminalSessionTitle(ctx, ts.ID, ""); return err })
	if got, err := s.GetTerminalSession(ctx, ts.ID); err != nil || got.Title != "" {
		t.Fatalf("after clearing = %+v, %v; want no title", got, err)
	}
}

// The control plane creates a replacing row with the replaced row's title.
func testTerminalSessionCreatedWithTitle(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, w); return err })
	ts := newTerminalSession(w.ID, t0)
	ts.Title = "Shop API"
	var got store.TerminalSessionRecord
	tx(t, s, func(tx store.Tx) error {
		var err error
		got, _, err = tx.EnsureTerminalSession(ctx, ts)
		return err
	})
	if got.Title != "Shop API" {
		t.Errorf("ensure returned title %q", got.Title)
	}
	if stored, err := s.GetTerminalSession(ctx, ts.ID); err != nil || stored != got {
		t.Errorf("stored = %+v, %v; want %+v", stored, err, got)
	}
}

func testSetTerminalSessionTitleUnknown(t *testing.T, s store.Store) {
	ctx := context.Background()
	err := s.InTx(ctx, func(tx store.Tx) error {
		_, err := tx.SetTerminalSessionTitle(ctx, ids.New(ids.TerminalSession), "x")
		return err
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetTerminalSessionTitle on unknown session: %v, want ErrNotFound", err)
	}
}
