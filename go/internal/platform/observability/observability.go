// Package observability is where a component's telemetry is set up: error
// reports today (D-070), OpenTelemetry traces and metrics later.
//
// Error reports go to any Sentry-protocol endpoint (Better Stack's error
// tracking in production) when RO_ERROR_DSN is set, and nowhere otherwise.
// Telemetry never stops a component from starting, and nothing the product
// does waits on it.
//
// What leaves the machine is an allowlist (D-070): a report carries the log
// message, the error text and correlation ids, with secrets masked as the log
// redactor masks them. It never carries a request (URL, query, headers,
// cookies, body), a user, breadcrumbs or arbitrary log attributes, because
// those can hold file names, folder paths, prompts or terminal bytes, none of
// which may leave the control plane.
package observability

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"
	"time"
	"unicode/utf8"

	"github.com/getsentry/sentry-go"
	"golang.org/x/time/rate"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// Options configures Setup.
type Options struct {
	Service     string // "control-plane"
	Release     string // version.Version
	Environment string // RO_ENV
	// ErrorDSN is the Sentry-protocol DSN reports go to. Empty sends none.
	ErrorDSN string
	// RatePerMinute bounds reports, so a log storm cannot use up the plan's
	// monthly quota. Zero means DefaultRatePerMinute.
	RatePerMinute int
	// Transport replaces the network transport. For tests.
	Transport sentry.Transport
}

// DefaultRatePerMinute is the report budget: Better Stack's free plan has
// 100,000 a month, about 2 a minute on average, so 30 a minute leaves room
// for a bad hour without a bad day using the month.
const DefaultRatePerMinute = 30

// maxValue caps each reported value; a long error is cut, not dropped.
const maxValue = 1024

// Telemetry is what Setup built. The zero value is not usable; a Telemetry
// with no DSN reports nothing and still recovers panics and logs them.
type Telemetry struct {
	log     *slog.Logger
	hub     *sentry.Hub // nil: reporting off
	limiter *rate.Limiter
	metrics *Metrics
}

// Setup initialises telemetry for a component. It never fails: with a bad
// DSN it logs a warning and reports nothing.
func Setup(_ context.Context, log *slog.Logger, o Options) *Telemetry {
	if ep := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); ep != "" {
		log.Warn("OTEL_EXPORTER_OTLP_ENDPOINT is set but trace export is not implemented yet; continuing with logs only",
			slog.String("endpoint", ep))
	}
	t := &Telemetry{log: log, metrics: newMetrics(o.Service, o.Release)}
	if o.ErrorDSN == "" {
		return t
	}
	perMinute := o.RatePerMinute
	if perMinute <= 0 {
		perMinute = DefaultRatePerMinute
	}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:              o.ErrorDSN,
		Release:          o.Release,
		Environment:      o.Environment,
		ServerName:       o.Service,
		DataCollection:   collectNothing(),
		AttachStacktrace: true,
		MaxBreadcrumbs:   -1,
		EnableTracing:    false,
		Transport:        o.Transport,
		BeforeSend:       scrub,
		// The SDK's own integrations add the host's modules list and
		// environment-derived context; only the stack and our fields are
		// wanted.
		Integrations: func([]sentry.Integration) []sentry.Integration { return nil },
	})
	if err != nil {
		// The DSN may hold a secret key: never log it, only that it failed.
		log.Warn("error reporting is off: RO_ERROR_DSN was not accepted")
		return t
	}
	scope := sentry.NewScope()
	scope.SetTag("service", o.Service)
	t.hub = sentry.NewHub(client, scope)
	t.limiter = rate.NewLimiter(rate.Limit(float64(perMinute)/60), perMinute)
	t.log = slog.New(&reportingHandler{next: log.Handler(), t: t})
	log.Info("error reporting is on", slog.String("service", o.Service), slog.Int("per_minute", perMinute))
	return t
}

// Logger returns the component's logger: the one given to Setup, which,
// while reporting is on, also reports each Error record.
func (t *Telemetry) Logger() *slog.Logger { return t.log }

// Enabled reports whether reports are being sent.
func (t *Telemetry) Enabled() bool { return t.hub != nil }

// Shutdown sends what is queued, waiting at most until ctx is done.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	if t.hub == nil {
		return nil
	}
	if !t.hub.Client().FlushWithContext(ctx) {
		return errors.New("error reports were not all sent before shutdown")
	}
	return nil
}

// allow takes one report from the budget.
func (t *Telemetry) allow() bool { return t.hub != nil && t.limiter.Allow() }

// Recover wraps an HTTP handler: a panic in it is logged, reported with its
// stack, and answered 500 instead of a dropped connection. The report names
// the route pattern ("GET /api/v1/workers/{id}"), never the request's path or
// query, which can hold a folder or a file name. http.ErrAbortHandler passes
// through, as net/http intends.
func (t *Telemetry) Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v)
			}
			route := r.Pattern // set in place by ServeMux once it matched
			if route == "" {
				route = "unmatched"
			}
			msg := logging.Redact(cut(fmt.Sprint(v)))
			if t.allow() {
				t.hub.WithScope(func(s *sentry.Scope) {
					s.SetTag("route", route)
					s.SetTag("kind", "panic")
					s.SetLevel(sentry.LevelFatal)
					// An error, so the report is an exception with this
					// goroutine's stack; scrub masks its text.
					t.hub.CaptureException(fmt.Errorf("panic: %s", msg))
				})
			}
			// Logged, not reported again: reportingHandler skips records
			// marked so.
			t.log.LogAttrs(context.WithValue(r.Context(), reportedKey{}, true), slog.LevelError,
				"http handler panicked",
				slog.String("route", route),
				slog.String("panic", msg),
				slog.String("stack", string(debug.Stack())))
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Internal Server Error","status":500}` + "\n"))
		}()
		next.ServeHTTP(w, r)
	})
}

// reportedKey marks a context whose Error record is already reported.
type reportedKey struct{}

// reportedAttrs are the only log attributes a report may carry: correlation
// ids and the shape of the failure. Anything else stays in the local log.
var reportedAttrs = map[string]bool{
	logging.ProjectID:         true,
	logging.ObjectiveID:       true,
	logging.WorkUnitID:        true,
	logging.AgentRunID:        true,
	logging.ExecutionID:       true,
	logging.WorkerID:          true,
	logging.WorkerSessionID:   true,
	logging.TerminalSessionID: true,
	logging.TraceID:           true,
	"error":                   true,
	"code":                    true,
	"status":                  true,
	"route":                   true,
	"method":                  true,
	"component":               true,
	"service":                 true,
}

// ReportedAttr reports whether key may leave the machine (D-070). The log
// shipper's allowlist in infra/monitoring/betterstack mirrors this list.
func ReportedAttr(key string) bool { return reportedAttrs[key] }

// reportingHandler passes every record on and reports the Error ones.
type reportingHandler struct {
	next  slog.Handler
	t     *Telemetry
	attrs []slog.Attr // from WithAttrs, outside any group
	group bool        // a WithGroup was applied: later attrs are nested
}

func (h *reportingHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= slog.LevelError || h.next.Enabled(ctx, l)
}

func (h *reportingHandler) Handle(ctx context.Context, r slog.Record) error {
	err := error(nil)
	if h.next.Enabled(ctx, r.Level) {
		err = h.next.Handle(ctx, r)
	}
	if r.Level < slog.LevelError || ctx.Value(reportedKey{}) != nil || !h.t.allow() {
		return err
	}
	extra := map[string]string{}
	add := func(a slog.Attr) {
		if ReportedAttr(a.Key) {
			extra[a.Key] = logging.Redact(cut(a.Value.Resolve().String()))
		}
	}
	for _, a := range h.attrs {
		add(a)
	}
	if !h.group {
		r.Attrs(func(a slog.Attr) bool { add(a); return true })
	}
	h.t.hub.WithScope(func(s *sentry.Scope) {
		s.SetLevel(sentry.LevelError)
		s.SetTag("kind", "log")
		for k, v := range extra {
			if k == "route" || k == "code" {
				s.SetTag(k, v)
			}
		}
		s.SetContext("log", contextOf(extra))
		// The message is the grouping key: log messages are fixed text,
		// with the variable parts in attributes.
		h.t.hub.CaptureMessage(logging.Redact(cut(r.Message)))
	})
	return err
}

func contextOf(m map[string]string) sentry.Context {
	c := sentry.Context{}
	for k, v := range m {
		c[k] = v
	}
	return c
}

func (h *reportingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	n := *h
	n.next = h.next.WithAttrs(attrs)
	if !h.group {
		n.attrs = append(append([]slog.Attr(nil), h.attrs...), attrs...)
	}
	return &n
}

func (h *reportingHandler) WithGroup(name string) slog.Handler {
	n := *h
	n.next = h.next.WithGroup(name)
	n.group = true
	return &n
}

// collectNothing turns off everything the SDK would gather from a request
// or a user on its own; scrub then removes whatever is left.
func collectNothing() *sentry.DataCollection {
	none := &sentry.KeyValueCollectionBehavior{Mode: sentry.CollectionOff}
	return &sentry.DataCollection{
		UserInfo:    sentry.Set(false),
		Cookies:     none,
		HTTPHeaders: &sentry.HeaderCollectionConfig{Request: none, Response: none},
		HTTPBodies:  []sentry.BodyType{},
		QueryParams: none,
	}
}

// scrub is the last check on every event: whatever an SDK path attached,
// only the message, the exception and our own tags and contexts leave.
func scrub(e *sentry.Event, _ *sentry.EventHint) *sentry.Event {
	e.Request = nil
	e.User = sentry.User{}
	e.Breadcrumbs = nil
	e.Modules = nil
	e.Message = logging.Redact(e.Message)
	for i := range e.Exception {
		e.Exception[i].Value = logging.Redact(cut(e.Exception[i].Value))
		if st := e.Exception[i].Stacktrace; st != nil {
			for j := range st.Frames {
				// Source lines and local variables are not sent.
				st.Frames[j].PreContext, st.Frames[j].ContextLine, st.Frames[j].PostContext = nil, "", nil
				st.Frames[j].Vars = nil
			}
		}
	}
	for k := range e.Contexts {
		switch k {
		case "log", "runtime", "os":
		default:
			delete(e.Contexts, k)
		}
	}
	return e
}

func cut(s string) string {
	if len(s) <= maxValue {
		return s
	}
	s = s[:maxValue]
	for !utf8.ValidString(s) { // don't leave half a UTF-8 sequence
		s = s[:len(s)-1]
	}
	return s + "…"
}

// flushTimeout bounds Shutdown when the caller's context has no deadline.
const flushTimeout = 2 * time.Second

// ShutdownTimeout is Shutdown with the default bound.
func (t *Telemetry) ShutdownTimeout() error {
	ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
	defer cancel()
	return t.Shutdown(ctx)
}
