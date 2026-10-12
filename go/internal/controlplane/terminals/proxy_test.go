package terminals_test

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// TestStreamThroughTheWebProxy checks roadmap risk R1 against a real Next.js
// server: that its /api/v1/* rewrite carries the WebSocket upgrade and binary
// frames both ways, and that the origin check passes only with the web
// origin allowed. It needs the web app running with its rewrite pointed at
// the address this test listens on, so it is skipped unless both are set:
//
//	RO_CONTROL_PLANE_URL=http://127.0.0.1:18080 RO_WEB_PORT=13000 pnpm --filter @ro/web dev
//	RO_TEST_WEB_URL=http://localhost:13000 RO_TEST_WEB_UPSTREAM=127.0.0.1:18080 \
//	  go test -run TestStreamThroughTheWebProxy ./internal/controlplane/terminals/
func TestStreamThroughTheWebProxy(t *testing.T) {
	webURL, upstream := os.Getenv("RO_TEST_WEB_URL"), os.Getenv("RO_TEST_WEB_UPSTREAM")
	if webURL == "" || upstream == "" {
		t.Skip("set RO_TEST_WEB_URL and RO_TEST_WEB_UPSTREAM to run against a live web app")
	}
	origin := strings.TrimSuffix(webURL, "/")
	webHost := strings.TrimPrefix(strings.TrimPrefix(origin, "http://"), "https://")

	run := func(t *testing.T, allowed []string) (*stack, *fakeWorker, string) {
		t.Helper()
		ln, err := net.Listen("tcp", upstream)
		if err != nil {
			t.Fatalf("listen on %s: %v", upstream, err)
		}
		s := startStackOn(t, ln, allowed...)
		w := connectWorker(t, s, ids.New(ids.Worker))
		return s, w, w.announce()
	}
	dialViaWeb := func(t *testing.T, sessionID string) (*websocket.Conn, *http.Response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		h := http.Header{}
		h.Set("Origin", origin) // what a browser on the dashboard sends
		u := "ws" + strings.TrimPrefix(origin, "http") + "/api/v1/sessions/" + sessionID + "/stream"
		return websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: h})
	}

	t.Run("refused without the web origin allowed", func(t *testing.T) {
		_, _, sessionID := run(t, nil)
		conn, resp, err := dialViaWeb(t, sessionID)
		if conn != nil {
			conn.CloseNow()
		}
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		if err == nil || code != http.StatusForbidden {
			t.Fatalf("status = %d, err = %v; want the control plane's 403 passed back through the proxy", code, err)
		}
	})

	t.Run("frames cross the proxy both ways", func(t *testing.T) {
		_, w, sessionID := run(t, []string{webHost})
		conn, _, err := dialViaWeb(t, sessionID)
		if err != nil {
			t.Fatalf("dial through the web app: %v", err)
		}
		defer conn.CloseNow()
		tab := &browser{t: t, conn: conn}
		tab.send(resizeFrame(100, 30))

		attach := w.next().GetSessionAttach()
		if attach.GetCols() != 100 || attach.GetRows() != 30 {
			t.Fatalf("attach = %v, want 100x30", attach)
		}
		// Every byte value, so nothing on the way may treat the payload as
		// text.
		all := make([]byte, 256)
		for i := range all {
			all[i] = byte(i)
		}
		w.snapshot(attach.GetViewerId(), string(all))
		if got := tab.next(); !bytes.Equal(got, terminals.EncodeSnapshot(all, true)) {
			t.Fatalf("snapshot through the proxy = %v", got)
		}
		tab.send(append([]byte{0x01}, all...))
		if got := w.next().GetSessionInput().GetData(); !bytes.Equal(got, all) {
			t.Fatalf("input through the proxy = %v", got)
		}
	})
}
