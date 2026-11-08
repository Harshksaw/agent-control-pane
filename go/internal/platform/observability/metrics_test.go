package observability

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func quiet() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

func TestInstrumentCountsByRoutePatternNeverByPath(t *testing.T) {
	tel := Setup(context.Background(), quiet(), Options{Service: "control-plane", Release: "v-test"})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/workers/{id}/files", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) { panic("x") })
	mux.HandleFunc("GET /ws", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusSwitchingProtocols)
	})
	h := tel.Instrument(tel.Recover(mux))
	for _, target := range []string{
		"/api/v1/workers/worker_abc/files?path=/home/u/private",
		"/api/v1/workers/worker_def/files",
		"/no/such/route/secret-name",
		"/boom",
		"/ws",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("BREW", "/x", nil))

	want := `
# HELP ro_http_requests_total HTTP requests by route pattern, method and status code.
# TYPE ro_http_requests_total counter
ro_http_requests_total{method="GET",route="GET /api/v1/workers/{id}/files",status="202"} 2
ro_http_requests_total{method="GET",route="GET /boom",status="500"} 1
ro_http_requests_total{method="GET",route="GET /ws",status="101"} 1
ro_http_requests_total{method="GET",route="unmatched",status="404"} 1
ro_http_requests_total{method="other",route="unmatched",status="404"} 1
`
	if err := testutil.GatherAndCompare(tel.Metrics().Registry(), strings.NewReader(want), "ro_http_requests_total"); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	srv := httptest.NewServer(tel.Metrics().Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(&buf, resp.Body)
	resp.Body.Close()
	body := buf.String()
	for _, leak := range []string{"worker_abc", "private", "secret-name"} {
		if strings.Contains(body, leak) {
			t.Errorf("metrics carry %q", leak)
		}
	}
	// A WebSocket's duration is the session's, so it is not timed.
	if strings.Contains(body, `ro_http_request_duration_seconds_count{method="GET",route="GET /ws"}`) {
		t.Error("an upgrade was timed")
	}
	for _, want := range []string{"ro_build_info", "go_goroutines", `version="v-test"`, "ro_http_requests_in_flight 0"} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
}

func TestTheRecorderUnwraps(t *testing.T) {
	inner := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: inner}
	if rec.Unwrap() != inner {
		t.Fatal("Unwrap must return the writer underneath, for Hijack and Flush")
	}
	_, _ = rec.Write([]byte("x"))
	rec.WriteHeader(http.StatusTeapot) // too late: the first status stands
	if rec.status != http.StatusOK {
		t.Fatalf("status %d", rec.status)
	}
}

func TestMetricsAreServedOnLoopbackOnly(t *testing.T) {
	tel := Setup(context.Background(), quiet(), Options{Service: "control-plane"})
	for _, addr := range []string{"0.0.0.0:0", ":0", "192.0.2.1:0", "[::]:0"} {
		if err := tel.ServeMetrics(context.Background(), addr); err == nil {
			t.Errorf("%s was accepted", addr)
		}
	}
	if err := tel.ServeMetrics(context.Background(), ""); err != nil {
		t.Fatal("an empty address serves nothing and is not an error")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := tel.ServeMetrics(ctx, addr); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
}
