package terminals_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
)

// hubServer adds every WebSocket it accepts to hub as a viewer of the
// session named in the query string, then waits for the client to close.
type hubServer struct {
	url     string
	viewers chan string
}

func startHub(t *testing.T, hub *terminals.Hub) *hubServer {
	t.Helper()
	hs := &hubServer{viewers: make(chan string, 16)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		q := r.URL.Query()
		cols, _ := strconv.Atoi(q.Get("cols"))
		rows, _ := strconv.Atoi(q.Get("rows"))
		id, remove := hub.Add(q.Get("session"), c, uint16(cols), uint16(rows))
		defer remove()
		hs.viewers <- id
		// Hold the connection until the client goes away.
		for {
			if _, _, err := c.Read(context.Background()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	hs.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	return hs
}

// tab is one browser-side connection in a test.
type tab struct {
	t    *testing.T
	conn *websocket.Conn
	id   string // viewer id, when the test knows it
}

func (hs *hubServer) open(t *testing.T, session string, cols, rows int) *tab {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u := hs.url + "/?session=" + session + "&cols=" + strconv.Itoa(cols) + "&rows=" + strconv.Itoa(rows)
	c, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.CloseNow() })
	c.SetReadLimit(1 << 20) // a browser has no limit; the library's default is 32 KiB
	select {
	case id := <-hs.viewers:
		return &tab{t: t, conn: c, id: id}
	case <-time.After(5 * time.Second):
		t.Fatal("the server never added the viewer")
		return nil
	}
}

// read returns the next binary frame, failing the test after 5 s.
func (tb *tab) read() []byte {
	tb.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, b, err := tb.conn.Read(ctx)
	if err != nil {
		tb.t.Fatalf("read: %v", err)
	}
	if typ != websocket.MessageBinary {
		tb.t.Fatalf("message type = %v, want binary", typ)
	}
	return b
}

func TestBroadcastReachesEveryViewerOfTheSessionOnly(t *testing.T) {
	hub := terminals.NewHub()
	hs := startHub(t, hub)
	a1 := hs.open(t, "tsess_a", 80, 24)
	a2 := hs.open(t, "tsess_a", 80, 24)
	b := hs.open(t, "tsess_b", 80, 24)

	out := terminals.EncodeOutput(1, []byte("for a"))
	hub.Broadcast("tsess_a", out)
	for _, tb := range []*tab{a1, a2} {
		if got := tb.read(); string(got) != string(out) {
			t.Fatalf("viewer %s got %q, want the broadcast", tb.id, got)
		}
	}

	// Frames to one viewer arrive in order, so if b's next frame is the
	// marker, the broadcast to session a never reached it.
	marker := terminals.EncodeOffline()
	hub.SendTo(b.id, marker)
	if got := b.read(); string(got) != string(marker) {
		t.Fatalf("viewer of another session got %q, want only the marker", got)
	}
}

func TestSendToReachesExactlyOneViewer(t *testing.T) {
	hub := terminals.NewHub()
	hs := startHub(t, hub)
	a1 := hs.open(t, "tsess_a", 80, 24)
	a2 := hs.open(t, "tsess_a", 80, 24)

	snap := terminals.EncodeSnapshot([]byte("scrollback"), true)
	hub.SendTo(a1.id, snap)
	if got := a1.read(); string(got) != string(snap) {
		t.Fatalf("addressed viewer got %q, want the snapshot", got)
	}
	marker := terminals.EncodeOffline()
	hub.SendTo(a2.id, marker)
	if got := a2.read(); string(got) != string(marker) {
		t.Fatalf("other viewer got %q, want only the marker", got)
	}
}

func TestViewersReportTheLatestSize(t *testing.T) {
	hub := terminals.NewHub()
	hs := startHub(t, hub)
	a1 := hs.open(t, "tsess_a", 80, 24)
	a2 := hs.open(t, "tsess_a", 100, 30)
	hs.open(t, "tsess_b", 50, 10)

	hub.SetSize(a1.id, 132, 43)
	got := hub.Viewers("tsess_a")
	slices.SortFunc(got, func(x, y terminals.ViewerSize) int { return strings.Compare(x.ViewerID, y.ViewerID) })
	want := []terminals.ViewerSize{{ViewerID: a1.id, Cols: 132, Rows: 43}, {ViewerID: a2.id, Cols: 100, Rows: 30}}
	slices.SortFunc(want, func(x, y terminals.ViewerSize) int { return strings.Compare(x.ViewerID, y.ViewerID) })
	if !slices.Equal(got, want) {
		t.Fatalf("viewers = %+v, want %+v", got, want)
	}
	if a1.id == a2.id {
		t.Fatal("two viewers share an id")
	}
}

func TestRemovedViewerIsForgotten(t *testing.T) {
	hub := terminals.NewHub()
	hs := startHub(t, hub)
	a := hs.open(t, "tsess_a", 80, 24)

	_ = a.conn.Close(websocket.StatusNormalClosure, "")
	eventually(t, "the viewer to leave the hub", func() bool { return len(hub.Viewers("tsess_a")) == 0 })
	// Sending to a viewer that has gone is a no-op, not a panic.
	hub.SendTo(a.id, terminals.EncodeOffline())
	hub.Broadcast("tsess_a", terminals.EncodeOffline())
}

// A viewer that stops reading must never stall the hub: its queue fills, it
// is dropped and closed, and Broadcast keeps returning at once.
func TestSlowViewerIsDroppedNotWaitedOn(t *testing.T) {
	hub := terminals.NewHub()
	hs := startHub(t, hub)
	slow := hs.open(t, "tsess_a", 80, 24) // never reads
	_ = slow

	chunk := terminals.EncodeOutput(0, make([]byte, 32<<10))
	start := time.Now()
	for i := 0; i < 4096; i++ { // 128 MiB, far beyond any socket buffer
		hub.Broadcast("tsess_a", chunk)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("broadcasting to a stalled viewer took %v; it must not block", d)
	}
	eventually(t, "the slow viewer to be dropped", func() bool { return len(hub.Viewers("tsess_a")) == 0 })
}

// D-013 sends up to 50,000 lines of scrollback on attach, several MB in 32
// KiB chunks that arrive from a local worker far faster than a remote tab
// reads them. A full snapshot must queue for the tab, not get it dropped:
// a dropped tab reconnects and asks for the same snapshot again.
func TestLargeSnapshotBurstIsQueuedNotDropped(t *testing.T) {
	hub := terminals.NewHub()
	hs := startHub(t, hub)
	v := hs.open(t, "tsess_a", 80, 24)

	const chunks = 400 // 12.5 MiB, beyond any socket buffer
	payload := make([]byte, 32<<10)
	for i := 0; i < chunks; i++ {
		hub.SendTo(v.id, terminals.EncodeSnapshot(payload, i == chunks-1))
	}
	for i := 0; i < chunks; i++ {
		want := byte(0x02)
		if i == chunks-1 {
			want = 0x03
		}
		if f := v.read(); f[0] != want {
			t.Fatalf("chunk %d tag = %#x, want %#x", i, f[0], want)
		}
	}
	if len(hub.Viewers("tsess_a")) != 1 {
		t.Fatal("the viewer was dropped while its snapshot was queued")
	}
}

// rawConn opens a tab on a server that hands its connection to join and then
// holds it open, so a test can add the tab through something other than
// Hub.Add.
func (hs *hubServer) rawConn(t *testing.T, join func(*websocket.Conn)) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		join(c)
		for {
			if _, _, err := c.Read(context.Background()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
