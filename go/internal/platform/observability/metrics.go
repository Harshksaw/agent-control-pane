package observability

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics is a component's Prometheus registry (D-070). Vector scrapes it on
// the VPS and sends it to Better Stack with the host's metrics.
//
// Labels are bounded and say nothing about a person: a route pattern, a
// method, a status code, an agent type, a state. Never an account, a worker,
// an email, a path or a name. A label whose values a user chooses would be a
// privacy leak and an unbounded series count at once.
type Metrics struct {
	reg      *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
	inflight prometheus.Gauge
}

func newMetrics(service, release string) *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		reg: reg,
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ro_http_requests_total",
			Help: "HTTP requests by route pattern, method and status code.",
		}, []string{"route", "method", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "ro_http_request_duration_seconds",
			Help: "Time to answer an HTTP request, by route pattern. WebSocket upgrades are not timed: their duration is the session's.",
			// 5 ms to 30 s: API calls, file reads and diffs.
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30},
		}, []string{"route", "method"}),
		inflight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "ro_http_requests_in_flight",
			Help: "HTTP requests being answered now, WebSockets included.",
		}),
	}
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.requests, m.duration, m.inflight,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name:        "ro_build_info",
			Help:        "Always 1; the labels say which build is running.",
			ConstLabels: prometheus.Labels{"service": service, "version": release},
		}, func() float64 { return 1 }),
	)
	return m
}

// Metrics returns the component's registry. It is always there, with or
// without error reporting.
func (t *Telemetry) Metrics() *Metrics { return t.metrics }

// Register adds collectors to the registry. A collector that cannot be
// registered (a duplicate name, say) is a programming error.
func (m *Metrics) Register(cs ...prometheus.Collector) { m.reg.MustRegister(cs...) }

// Registry is the underlying registry, for tests.
func (m *Metrics) Registry() *prometheus.Registry { return m.reg }

// Handler serves the registry in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{
		Registry:          m.reg,
		Timeout:           10 * time.Second,
		EnableOpenMetrics: false,
	})
}

// Instrument wraps an HTTP handler to count and time its requests by the
// route pattern ServeMux matched ("GET /api/v1/workers/{id}"), never the
// request's path, which can hold a code or, in a query, a name. Requests no
// route matched are counted as "unmatched".
func (t *Telemetry) Instrument(next http.Handler) http.Handler {
	m := t.metrics
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		m.inflight.Inc()
		rec := &statusRecorder{ResponseWriter: w}
		defer func() {
			m.inflight.Dec()
			route := r.Pattern // ServeMux sets it in place on r
			if route == "" {
				route = "unmatched"
			}
			status := rec.status
			if status == 0 {
				// Nothing written: net/http answers 200, or the handler
				// panicked and Recover (inside) has already answered.
				status = http.StatusOK
			}
			method := methodLabel(r.Method)
			m.requests.WithLabelValues(route, method, strconv.Itoa(status)).Inc()
			if status != http.StatusSwitchingProtocols {
				m.duration.WithLabelValues(route, method).Observe(time.Since(start).Seconds())
			}
		}()
		next.ServeHTTP(rec, r)
	})
}

// methodLabel keeps the label set bounded: a client can send any method.
func methodLabel(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return m
	}
	return "other"
}

// statusRecorder notes the status code. Unwrap lets http.ResponseController
// and the WebSocket library reach the connection underneath (Hijack,
// Flush, deadlines).
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// ServeMetrics serves the registry on addr until ctx ends. addr must be a
// loopback address: the metrics are for the machine's own collector, and
// they describe the service's use. An empty addr serves nothing.
func (t *Telemetry) ServeMetrics(ctx context.Context, addr string) error {
	if addr == "" {
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("the metrics address must be on loopback, such as 127.0.0.1:9180")
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", t.metrics.Handler())
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	t.log.Info("metrics listening", slog.String("addr", ln.Addr().String()))
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.log.Warn("metrics server stopped", slog.Any("error", err))
		}
	}()
	return nil
}
