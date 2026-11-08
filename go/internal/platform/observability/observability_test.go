package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/getsentry/sentry-go"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// sink is a transport that keeps what would have been sent.
type sink struct {
	mu     sync.Mutex
	events []*sentry.Event
}

func (s *sink) Configure(sentry.ClientOptions)        {}
func (s *sink) Flush(time.Duration) bool              { return true }
func (s *sink) FlushWithContext(context.Context) bool { return true }
func (s *sink) Close()                                {}
func (s *sink) SendEvent(e *sentry.Event)             { s.mu.Lock(); s.events = append(s.events, e); s.mu.Unlock() }
func (s *sink) all() []*sentry.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*sentry.Event(nil), s.events...)
}
func (s *sink) json(t *testing.T) string {
	t.Helper()
	b, err := json.Marshal(s.all())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const testDSN = "https://public@errors.example.invalid/1"

// A real secret's shape (logging's secretToken), so the redactor must catch it.
const secret = "rols_ABCDEFGHIJKLMNOPQRSTUVWX"

func setup(t *testing.T, perMinute int) (*Telemetry, *sink, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	log, err := logging.New(&buf, logging.Options{Service: "control-plane", Level: "info"})
	if err != nil {
		t.Fatal(err)
	}
	s := &sink{}
	tel := Setup(context.Background(), log, Options{
		Service: "control-plane", Release: "v-test", Environment: "test",
		ErrorDSN: testDSN, Transport: s, RatePerMinute: perMinute,
	})
	if !tel.Enabled() {
		t.Fatal("reporting should be on with a DSN")
	}
	return tel, s, &buf
}

func TestNoDSNReportsNothingAndKeepsTheLogger(t *testing.T) {
	log := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	tel := Setup(context.Background(), log, Options{Service: "control-plane"})
	if tel.Enabled() {
		t.Fatal("reporting must be off without a DSN")
	}
	if tel.Logger() != log {
		t.Fatal("without a DSN the logger must be the one given")
	}
	if err := tel.ShutdownTimeout(); err != nil {
		t.Fatal(err)
	}
}

func TestABadDSNTurnsReportingOffWithoutLoggingIt(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	tel := Setup(context.Background(), log, Options{Service: "control-plane", ErrorDSN: "not a dsn secretkey"})
	if tel.Enabled() {
		t.Fatal("a bad DSN must turn reporting off")
	}
	if strings.Contains(buf.String(), "secretkey") {
		t.Fatalf("the DSN reached the log: %s", buf.String())
	}
}

func TestAnErrorRecordIsReportedWithOnlyAllowlistedFields(t *testing.T) {
	tel, s, buf := setup(t, 0)
	log := tel.Logger().With(slog.String(logging.WorkerID, "wrk_1"), slog.String("directory", "/home/u/secret-project"))
	log.Error("relay failed",
		slog.String("error", "upstream said "+secret),
		slog.String("name", "tax-return.pdf"),
		slog.String("code", "worker_error"),
		slog.String(logging.ExecutionID, "exe_9"))
	log.Info("not an error", slog.String("x", "y"))
	log.Warn("not an error either")

	ev := s.all()
	if len(ev) != 1 {
		t.Fatalf("want 1 report, got %d", len(ev))
	}
	e := ev[0]
	if e.Message != "relay failed" {
		t.Fatalf("message: %q", e.Message)
	}
	ctx := e.Contexts["log"]
	for k, want := range map[string]string{logging.WorkerID: "wrk_1", logging.ExecutionID: "exe_9", "code": "worker_error"} {
		if ctx[k] != want {
			t.Errorf("context %s = %v, want %q", k, ctx[k], want)
		}
	}
	if e.Tags["code"] != "worker_error" || e.Tags["service"] != "control-plane" {
		t.Errorf("tags: %v", e.Tags)
	}
	all := s.json(t)
	for _, leak := range []string{"tax-return.pdf", "secret-project", secret} {
		if strings.Contains(all, leak) {
			t.Errorf("report carries %q: %s", leak, all)
		}
	}
	if !strings.Contains(all, "rols_[REDACTED]") {
		t.Errorf("the error text should be kept, masked: %s", all)
	}
	// The local log still has everything it had (the redactor's own rules).
	if !strings.Contains(buf.String(), "tax-return.pdf") || !strings.Contains(buf.String(), "not an error") {
		t.Errorf("the local log lost records: %s", buf.String())
	}
}

func TestAttributesInsideAGroupAreNotReported(t *testing.T) {
	tel, s, _ := setup(t, 0)
	tel.Logger().WithGroup("req").Error("bad", slog.String("error", "inside a group"))
	if got := s.json(t); strings.Contains(got, "inside a group") {
		t.Fatalf("a grouped attribute was reported: %s", got)
	}
	if len(s.all()) != 1 {
		t.Fatal("the record itself should still be reported")
	}
}

func TestReportsAreRateLimited(t *testing.T) {
	tel, s, _ := setup(t, 2)
	for range 5 {
		tel.Logger().Error("storm")
	}
	if n := len(s.all()); n != 2 {
		t.Fatalf("want the burst of 2 reported, got %d", n)
	}
}

func TestAPanicIsAnswered500ReportedOnceByRouteAndCarriesNoRequest(t *testing.T) {
	tel, s, buf := setup(t, 0)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/workers/{id}/files", func(http.ResponseWriter, *http.Request) {
		panic("boom " + secret)
	})
	srv := httptest.NewServer(tel.Recover(mux))
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/workers/wrk_1/files?path=/home/u/private-folder", nil)
	req.Header.Set("Cookie", "ro_session="+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status %d", resp.StatusCode)
	}

	ev := s.all()
	if len(ev) != 1 {
		t.Fatalf("want exactly one report (the log line must not report again), got %d", len(ev))
	}
	e := ev[0]
	if e.Tags["route"] != "GET /api/v1/workers/{id}/files" || e.Tags["kind"] != "panic" {
		t.Fatalf("tags: %v", e.Tags)
	}
	if e.Request != nil {
		t.Fatal("a report must not carry the request")
	}
	if len(e.Exception) == 0 || e.Exception[0].Stacktrace == nil || len(e.Exception[0].Stacktrace.Frames) == 0 {
		t.Fatal("a panic report should carry its stack")
	}
	all := s.json(t)
	for _, leak := range []string{"private-folder", "wrk_1", secret, "ro_session"} {
		if strings.Contains(all, leak) {
			t.Errorf("report carries %q: %s", leak, all)
		}
	}
	if !strings.Contains(buf.String(), "http handler panicked") {
		t.Errorf("the panic should be in the local log: %s", buf.String())
	}
}

func TestRecoverWorksWithReportingOff(t *testing.T) {
	tel := Setup(context.Background(), slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), Options{})
	h := tel.Recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("x") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestErrAbortHandlerPassesThrough(t *testing.T) {
	tel, s, _ := setup(t, 0)
	h := tel.Recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer func() {
		if err, _ := recover().(error); !errors.Is(err, http.ErrAbortHandler) {
			t.Fatal("ErrAbortHandler must be re-raised")
		}
		if len(s.all()) != 0 {
			t.Fatal("an aborted handler is not an error")
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
}

func TestScrubDropsWhatTheSDKMightAttach(t *testing.T) {
	e := &sentry.Event{
		Message:     "x " + secret,
		Request:     &sentry.Request{URL: "https://h/p?name=a.pdf"},
		User:        sentry.User{ID: "acct_1", IPAddress: "1.2.3.4"},
		Breadcrumbs: []*sentry.Breadcrumb{{Message: "typed"}},
		Modules:     map[string]string{"m": "v"},
		Contexts:    map[string]sentry.Context{"log": {}, "trace": {"x": 1}, "runtime": {}},
		Exception: []sentry.Exception{{Value: "v", Stacktrace: &sentry.Stacktrace{Frames: []sentry.Frame{{
			ContextLine: "secret line", PreContext: []string{"a"}, Vars: map[string]any{"v": 1},
		}}}}},
	}
	e = scrub(e, nil)
	if e.Request != nil || !e.User.IsEmpty() || e.Breadcrumbs != nil || e.Modules != nil {
		t.Fatalf("not scrubbed: %+v", e)
	}
	if _, ok := e.Contexts["trace"]; ok {
		t.Fatal("unknown contexts must go")
	}
	f := e.Exception[0].Stacktrace.Frames[0]
	if f.ContextLine != "" || f.PreContext != nil || f.Vars != nil {
		t.Fatalf("source context kept: %+v", f)
	}
	if strings.Contains(e.Message, secret) {
		t.Fatal("message not masked")
	}
}

func TestCutKeepsValidUTF8(t *testing.T) {
	s := strings.Repeat("é", maxValue) // 2 bytes each
	got := cut(s)
	if !utf8.ValidString(got) || len(got) > maxValue+len("…") {
		t.Fatalf("cut: valid=%v len=%d", utf8.ValidString(got), len(got))
	}
	if cut("short") != "short" {
		t.Fatal("short strings are unchanged")
	}
}
