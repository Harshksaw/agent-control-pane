package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
)

// Remove a worker (D-060): refused while it is connected; once it is
// offline it leaves the fleet and its old secret is refused; joined again,
// it comes back with its name.
func TestRemoveAnOfflineWorkerAndJoinItAgain(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	cfg := joinWorker(t, cp, owner.joinCode())
	w := startWorker(t, cfg)
	owner.waitForSession(w.ID)
	path := "/api/v1/workers/" + w.ID

	type workerJSON struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	var before workerJSON
	if got := owner.call(http.MethodGet, path, nil, &before); got != http.StatusOK || before.Name == "" {
		t.Fatalf("GET worker = %d %+v", got, before)
	}

	resp := owner.request(http.MethodDelete, path, nil)
	var p struct{ Code string }
	_ = json.NewDecoder(resp.Body).Decode(&p)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || p.Code != "worker_online" {
		t.Fatalf("removing a connected worker = %d %+v, want 409 worker_online", resp.StatusCode, p)
	}

	// Stopped, it says goodbye and goes offline.
	w.stop(t)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var v workerJSON
		if owner.call(http.MethodGet, path, nil, &v) == http.StatusOK && v.Status == "offline" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stopped worker is still online")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := owner.call(http.MethodDelete, path, nil, nil); got != http.StatusNoContent {
		t.Fatalf("remove = %d, want 204", got)
	}
	if got := owner.call(http.MethodGet, path, nil, nil); got != http.StatusNotFound {
		t.Errorf("GET a removed worker = %d, want 404", got)
	}
	var list struct{ Workers []workerJSON }
	if got := owner.call(http.MethodGet, "/api/v1/workers", nil, &list); got != http.StatusOK ||
		slices.ContainsFunc(list.Workers, func(x workerJSON) bool { return x.ID == w.ID }) {
		t.Errorf("workers = %d %+v, want it gone", got, list)
	}

	// The machine, started again with its old secret, is refused.
	again := startWorker(t, cfg)
	if err := again.exit(t); !errors.Is(err, connection.ErrCredentialRefused) {
		t.Fatalf("removed worker stopped with %v, want ErrCredentialRefused", err)
	}

	// Joined again, it comes back with its name.
	if err := daemon.Join(context.Background(), cfg, cp.URL, owner.joinCode(), false, quiet); err != nil {
		t.Fatalf("ro-worker join again: %v", err)
	}
	back := startWorker(t, cfg)
	owner.waitForSession(back.ID)
	var after workerJSON
	if got := owner.call(http.MethodGet, path, nil, &after); got != http.StatusOK || after.Name != before.Name {
		t.Fatalf("re-joined worker = %d %+v, want the name %q", got, after, before.Name)
	}
}
