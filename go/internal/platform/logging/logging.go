// Package logging builds the structured logger every Go component uses.
//
// Output is one JSON object per line with "time", "level", "service" and
// "message" keys. Correlation identifiers (worker_id, execution_id, ...) are
// attached either to a derived logger with With, or to a context with
// WithAttrs so that everything logged with that context carries them.
package logging

import (
	"context"
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"regexp"
	"strings"
)

// Correlation keys. Use these instead of ad-hoc spellings so logs from every
// component can be joined on the same field names.
const (
	ProjectID         = "project_id"
	ObjectiveID       = "objective_id"
	WorkUnitID        = "work_unit_id"
	AgentRunID        = "agent_run_id"
	ExecutionID       = "execution_id"
	WorkerID          = "worker_id"
	WorkerSessionID   = "worker_session_id"
	TerminalSessionID = "terminal_session_id"
	TraceID           = "trace_id"
)

// Options configures New.
type Options struct {
	Service string
	Level   string // debug, info, warn, error
	Format  string // json (default) or text
}

// New returns a logger writing to w.
func New(w io.Writer, o Options) (*slog.Logger, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(o.Level)); err != nil {
		return nil, fmt.Errorf("invalid log level %q: %w", o.Level, err)
	}
	ho := &slog.HandlerOptions{Level: level, ReplaceAttr: replaceAttr}
	var h slog.Handler
	switch strings.ToLower(o.Format) {
	case "", "json":
		h = slog.NewJSONHandler(w, ho)
	case "text":
		h = slog.NewTextHandler(w, ho)
	default:
		return nil, fmt.Errorf("invalid log format %q (want json or text)", o.Format)
	}
	return slog.New(contextHandler{h}).With(slog.String("service", o.Service)), nil
}

// secretToken matches the bearer secrets the control plane issues: login
// session tokens (rols_), worker keys (rowk_) and connect poll tokens (rocp_),
// base64url after the prefix.
// The prefixes are owned by internal/controlplane/auth, whose tests check that
// this stays in step. Logging cannot import it: workers use this package too.
// There is no word boundary before the prefix, so a token glued to other
// text (token_rols_…, %3Drols_… in a URL) is still caught; the 16-character
// floor keeps ordinary words like "controls_" out.
var secretToken = regexp.MustCompile(`(rols|rowk|rocp)_[A-Za-z0-9_-]{16,}`)

func redact(s string) string { return secretToken.ReplaceAllString(s, "${1}_[REDACTED]") }

// Redact masks the secrets the log redactor masks, for text that is stored
// rather than logged, such as an agent's final message on a run's timeline.
func Redact(s string) string { return redact(s) }

// redactAny renders v as the handler might (fmt, or JSON for the JSON
// handler), and if either shows a token returns the masked text to log in
// its place. An error always becomes its masked message. Values without a
// token keep their own form. This covers headers, URLs, slices, structs
// and []byte, which a check of strings alone misses.
func redactAny(v any) (out string, replaced bool) {
	// This runs before slog's own panic recovery, so a method that panics
	// here (a typed-nil error's Error, a MarshalText) must not take the
	// program down. fmt recovers such panics itself, so its text is the
	// fallback.
	defer func() {
		if recover() != nil {
			out, replaced = redact(fmt.Sprintf("%+v", v)), true
		}
	}()
	switch x := v.(type) {
	case error:
		return redact(x.Error()), true
	case encoding.TextMarshaler:
		// The text handler prints MarshalText's output.
		if b, err := x.MarshalText(); err == nil && secretToken.Match(b) {
			return redact(string(b)), true
		}
	}
	// Any byte slice, named or not: the text handler prints it as a string,
	// while fmt shows numbers and JSON base64, so neither check below sees it.
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() == reflect.Uint8 {
		s := string(rv.Bytes())
		return redact(s), secretToken.MatchString(s)
	}
	s := fmt.Sprintf("%+v", v) // fmt recovers a panicking String or Format
	if secretToken.MatchString(s) {
		return redact(s), true
	}
	b, err, panicked := marshalJSON(v)
	if panicked {
		// The JSON handler would call MarshalJSON again: log the formatted
		// text instead.
		return redact(s), true
	}
	if err == nil && secretToken.Match(b) {
		return redact(string(b)), true
	}
	return "", false
}

// marshalJSON is json.Marshal, reporting a panic from a MarshalJSON method
// instead of passing it on.
func marshalJSON(v any) (b []byte, err error, panicked bool) {
	defer func() {
		if recover() != nil {
			b, err, panicked = nil, nil, true
		}
	}()
	b, err = json.Marshal(v)
	return b, err, false
}

func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	// Secrets must never reach a log, whatever attribute or group carries them.
	switch a.Value.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(redact(a.Value.String()))
	case slog.KindAny:
		if s, ok := redactAny(a.Value.Any()); ok {
			a.Value = slog.StringValue(s)
		}
	}
	if len(groups) > 0 {
		return a
	}
	switch a.Key {
	case slog.MessageKey:
		a.Key = "message"
	case slog.LevelKey:
		a.Value = slog.StringValue(strings.ToLower(a.Value.String()))
	}
	return a
}

type ctxKey struct{}

// WithAttrs returns a context whose log records will include attrs.
func WithAttrs(ctx context.Context, attrs ...slog.Attr) context.Context {
	existing, _ := ctx.Value(ctxKey{}).([]slog.Attr)
	merged := make([]slog.Attr, 0, len(existing)+len(attrs))
	merged = append(merged, existing...)
	merged = append(merged, attrs...)
	return context.WithValue(ctx, ctxKey{}, merged)
}

// contextHandler adds attributes stored with WithAttrs to each record.
type contextHandler struct{ slog.Handler }

func (h contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if attrs, ok := ctx.Value(ctxKey{}).([]slog.Attr); ok {
		r.AddAttrs(attrs...)
	}
	return h.Handler.Handle(ctx, r)
}

func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{h.Handler.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{h.Handler.WithGroup(name)}
}
