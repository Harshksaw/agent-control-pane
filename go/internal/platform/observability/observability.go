// Package observability is the seam where OpenTelemetry tracing and metrics
// will be installed.
//
// Nothing here depends on an OTel SDK yet, on purpose: structured logs are the
// only required signal during bootstrap and must work without a collector.
// When tracing is added, Setup will build the exporter from the standard
// OTEL_* environment variables and components will keep calling only Setup
// and the returned shutdown function.
package observability

import (
	"context"
	"log/slog"
	"os"
)

// Setup initialises telemetry for a component and returns a function that
// flushes it on shutdown. It never fails: telemetry must not stop a component
// from starting.
func Setup(_ context.Context, log *slog.Logger) (shutdown func(context.Context) error) {
	if ep := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); ep != "" {
		log.Warn("OTEL_EXPORTER_OTLP_ENDPOINT is set but trace export is not implemented yet; continuing with logs only",
			slog.String("endpoint", ep))
	}
	return func(context.Context) error { return nil }
}
