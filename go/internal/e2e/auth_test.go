package e2e

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
)

// Auth Task 12: the whole sign-in and worker-joining path, with nothing
// faked but the terminal. Setup, a join code, ro-worker join, the worker
// connecting, the owner streaming its session, another account seeing
// nothing, and a revoke that disconnects the worker for good.
func TestSetupJoinStreamIsolateRevoke(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)

	w := joinAndStartWorker(t, cp, owner.joinCode())
	sess := owner.waitForSession(w.ID)

	var list struct{ Workers []struct{ ID string } }
	if got := owner.call(http.MethodGet, "/api/v1/workers", nil, &list); got != http.StatusOK ||
		!slices.ContainsFunc(list.Workers, func(x struct{ ID string }) bool { return x.ID == w.ID }) {
		t.Fatalf("owner's workers = %d %+v, want %s", got, list, w.ID)
	}

	tb := owner.openStream(sess.ID, 100, 30)
	if got := tb.ReadSnapshot(); got != scrollback {
		t.Fatalf("snapshot = %q, want the worker's scrollback", got)
	}
	tb.Type("ls\r")
	if got, ok := w.backend.ReadInput(5 * time.Second); !ok || string(got) != "ls\r" {
		t.Fatalf("terminal got %q, want the keystrokes unchanged", got)
	}
	if err := w.backend.Print([]byte("file.txt\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := tb.ReadOutput(); got != "file.txt\r\n" {
		t.Fatalf("tab got %q, want the terminal's output unchanged", got)
	}

	// A second account (the admin command) sees none of it.
	if _, err := cp.stack.Accounts.CreateAccount(context.Background(), "second@example.com", password); err != nil {
		t.Fatal(err)
	}
	other := cp.logIn(t, "second@example.com")
	for _, path := range []string{"/api/v1/workers/" + w.ID, "/api/v1/workers/" + w.ID + "/sessions"} {
		if got := other.call(http.MethodGet, path, nil, nil); got != http.StatusNotFound {
			t.Errorf("second account GET %s = %d, want 404", path, got)
		}
	}
	if conn, got := other.dialStream(sess.ID); got != http.StatusNotFound {
		if conn != nil {
			conn.CloseNow()
		}
		t.Errorf("second account opening the stream = %d, want 404 before the upgrade", got)
	}
	if got := other.call(http.MethodPost, "/api/v1/workers/"+w.ID+"/revoke", nil, nil); got != http.StatusNotFound {
		t.Errorf("second account revoking = %d, want 404", got)
	}

	// The owner revokes: the worker is disconnected, its secret is refused on
	// reconnect, and it stops (ro-worker maps this error to exit status 3).
	if got := owner.call(http.MethodPost, "/api/v1/workers/"+w.ID+"/revoke", nil, nil); got != http.StatusNoContent {
		t.Fatalf("revoke = %d, want 204", got)
	}
	if err := w.exit(t); !errors.Is(err, connection.ErrCredentialRefused) {
		t.Fatalf("worker stopped with %v, want ErrCredentialRefused", err)
	}
}
