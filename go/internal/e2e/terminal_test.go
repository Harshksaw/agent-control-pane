package e2e

import (
	"net/http"
	"testing"
	"time"
)

// Phase 1 Task 13: a keystroke from the tab reaches the terminal unchanged,
// and the terminal's output reaches the tab unchanged, across the real
// stream, bridge, gateway and worker.
func TestKeystrokeAndOutputCrossTheWholePath(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	w := joinAndStartWorker(t, cp, owner.joinCode())
	sess := owner.waitForSession(w.ID)
	tb := owner.openStream(sess.ID, 100, 30)

	if got := tb.ReadSnapshot(); got != scrollback {
		t.Fatalf("snapshot = %q, want the fake capture", got)
	}
	// Bytes no parser would accept as text still pass untouched.
	keys := "ls\r\x1b[A\x03"
	tb.Type(keys)
	var got []byte
	for len(got) < len(keys) {
		in, ok := w.backend.ReadInput(5 * time.Second)
		if !ok {
			t.Fatalf("terminal got %q, want %q", got, keys)
		}
		got = append(got, in...)
	}
	if string(got) != keys {
		t.Fatalf("terminal got %q, want %q", got, keys)
	}
	out := "file.txt\r\n\x1b[1;32mok\x1b[0m\xff"
	if err := w.backend.Print([]byte(out)); err != nil {
		t.Fatal(err)
	}
	if got := tb.ReadOutput(); got != out {
		t.Fatalf("tab got %q, want %q", got, out)
	}
	if size := w.backend.LastSize(); size.Cols != 100 || size.Rows != 30 {
		t.Errorf("terminal size = %+v, want the tab's 100x30", size)
	}
}

// Phase 1 Task 13: the worker's connection drops. The tab is told the
// worker is offline; the worker reconnects by itself, re-announces the same
// session, and the tab is re-attached with a fresh snapshot. The terminal
// was started once.
func TestReconnectKeepsTheSessionAndReattaches(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	proxy := startProxy(t, cp)
	w := joinAndStartWorker(t, cp, owner.joinCode(), proxy)
	sess := owner.waitForSession(w.ID)
	tb := owner.openStream(sess.ID, 100, 30)
	tb.ReadSnapshot()

	// Hold the reconnect until the tab has been told: with a near-zero
	// backoff the worker could re-register before the old connection's
	// departure is processed, and then no offline frame is due.
	proxy.Pause()
	proxy.Cut()
	for {
		f := tb.readFrame()
		if f[0] == 0x05 {
			break // offline
		}
		if f[0] != 0x04 {
			t.Fatalf("frame %#x after the drop, want the worker-offline frame", f[0])
		}
	}
	proxy.Resume()

	if got := tb.ReadSnapshot(); got != scrollback {
		t.Fatalf("re-attach snapshot = %q, want the scrollback", got)
	}
	if again := owner.waitForSession(w.ID); again.ID != sess.ID {
		t.Fatalf("session id changed across a reconnect: %q then %q", sess.ID, again.ID)
	}
	if n := w.backend.Starts(); n != 1 {
		t.Fatalf("the terminal was started %d times, want once", n)
	}

	// The path works again after the reconnect.
	tb.Type("pwd\r")
	if in, ok := w.backend.ReadInput(5 * time.Second); !ok || string(in) != "pwd\r" {
		t.Fatalf("terminal got %q after the reconnect, want the keystrokes", in)
	}
}

// A tab opened while the worker is away is told so at once, and attaches
// by itself when the worker comes back.
func TestTabOpenedWhileTheWorkerIsAwayAttachesOnReturn(t *testing.T) {
	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	proxy := startProxy(t, cp)
	w := joinAndStartWorker(t, cp, owner.joinCode(), proxy)
	sess := owner.waitForSession(w.ID)

	proxy.Pause()
	proxy.Cut()
	// Wait until the control plane has noticed: the worker reads offline.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var wk struct{ Status string }
		if owner.call(http.MethodGet, "/api/v1/workers/"+w.ID, nil, &wk) == http.StatusOK && wk.Status == "offline" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker never read offline after the drop")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Not the terminal's default 80x24, so the size check below proves the
	// waiting tab's size was used.
	tb := owner.openStream(sess.ID, 132, 43)
	for {
		f := tb.readFrame()
		if f[0] == 0x05 {
			break
		}
		if f[0] != 0x04 {
			t.Fatalf("frame %#x for a tab opened while the worker is away, want offline", f[0])
		}
	}
	proxy.Resume()
	if got := tb.ReadSnapshot(); got != scrollback {
		t.Fatalf("snapshot on the worker's return = %q, want the scrollback", got)
	}
	if size := w.backend.LastSize(); size.Cols != 132 || size.Rows != 43 {
		t.Errorf("terminal size after attach = %+v, want the tab's 132x43", size)
	}
}
