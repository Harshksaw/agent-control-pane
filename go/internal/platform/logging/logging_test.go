package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestJSONShapeAndContextAttrs(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, Options{Service: "ro-worker", Level: "info"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithAttrs(context.Background(), slog.String(WorkerID, "worker_x"))
	log.InfoContext(ctx, "heartbeat sent")

	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %v: %s", err, buf.String())
	}
	want := map[string]any{
		"level": "info", "service": "ro-worker",
		"worker_id": "worker_x", "message": "heartbeat sent",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

func TestInvalidOptions(t *testing.T) {
	if _, err := New(&bytes.Buffer{}, Options{Level: "loud"}); err == nil {
		t.Error("expected error for bad level")
	}
	if _, err := New(&bytes.Buffer{}, Options{Level: "info", Format: "xml"}); err == nil {
		t.Error("expected error for bad format")
	}
}

func TestRedactsTokens(t *testing.T) {
	const login = "rols_" + "Q2hhbmdlIG1lOiB0aGlzIGlzIG5vdCBhIHJlYWwgdG9r"
	const worker = "rowk_" + "c2VjcmV0LXNlY3JldC1zZWNyZXQtc2VjcmV0LXNlY3I"
	var buf bytes.Buffer
	log, err := New(&buf, Options{Service: "control-plane", Level: "info", Format: "text"})
	if err != nil {
		t.Fatal(err)
	}
	log.Info("cookie "+login, "secret", worker, "err", errors.New("lookup "+worker),
		slog.Group("req", slog.String("auth", "Bearer "+login)))
	out := buf.String()
	for _, leak := range []string{login[5:], worker[5:]} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaks a token: %s", out)
		}
	}
	if !strings.Contains(out, "rols_[REDACTED]") || !strings.Contains(out, "rowk_[REDACTED]") {
		t.Errorf("want the prefix kept and the rest masked: %s", out)
	}
}

// Tokens hide in more than strings and errors: headers, URLs, structs,
// slices, raw bytes, and text that runs straight into the prefix.
func TestRedactsTokensInAnyValue(t *testing.T) {
	const tok = "rols_" + "Q2hhbmdlIG1lOiB0aGlzIGlzIG5vdCBhIHJlYWwgdG9r"
	u, _ := url.Parse("https://ro.example.com/cb?next=%2F&token=" + tok)
	type creds struct{ User, Token string }
	values := map[string]any{
		"header":  http.Header{"Authorization": {"Bearer " + tok}},
		"url":     u,
		"struct":  creds{User: "owner", Token: tok},
		"pointer": &creds{Token: tok},
		"slice":   []string{"a", tok},
		"bytes":   []byte(`{"token":"` + tok + `"}`),
		"glued":   "token_" + tok,
		"encoded": "next%3D" + tok,
	}
	for _, format := range []string{"json", "text"} {
		for name, v := range values {
			var buf bytes.Buffer
			log, err := New(&buf, Options{Service: "control-plane", Level: "info", Format: format})
			if err != nil {
				t.Fatal(err)
			}
			log.Info("request", "v", v)
			if strings.Contains(buf.String(), tok[5:]) {
				t.Errorf("%s/%s: log leaks the token: %s", format, name, buf.String())
			}
		}
	}
	// Ordinary words and values without a token are left alone.
	var buf bytes.Buffer
	log, _ := New(&buf, Options{Service: "control-plane", Level: "info"})
	log.Info("controls_panel", "n", 3, "ids", []string{"wrk_1"})
	if !strings.Contains(buf.String(), "controls_panel") || !strings.Contains(buf.String(), `"ids":["wrk_1"]`) {
		t.Errorf("a value without a token changed: %s", buf.String())
	}
}

type panicky struct{}

func (panicky) MarshalJSON() ([]byte, error) { panic("boom") }

// A value whose MarshalJSON panics must not crash the program from inside
// redaction, which runs before slog's own panic recovery.
func TestRedactionSurvivesAPanickingMarshaler(t *testing.T) {
	for _, format := range []string{"json", "text"} {
		var buf bytes.Buffer
		log, err := New(&buf, Options{Service: "control-plane", Level: "info", Format: format})
		if err != nil {
			t.Fatal(err)
		}
		log.Info("value", "v", panicky{})
		if !strings.Contains(buf.String(), "value") {
			t.Errorf("%s: record not written: %q", format, buf.String())
		}
	}
}

type nilErr struct{ msg string }

func (e *nilErr) Error() string { return e.msg }

type rawBytes []byte

type textToken struct{ tok string }

func (t textToken) MarshalText() ([]byte, error) { return []byte(t.tok), nil }
func (t textToken) MarshalJSON() ([]byte, error) { return []byte(`"opaque"`), nil }

// Cases the first version missed: a typed-nil error (its Error panics), a
// named byte slice, and a type whose text form differs from its JSON.
func TestRedactionEdgeCases(t *testing.T) {
	const tok = "rowk_" + "c2VjcmV0LXNlY3JldC1zZWNyZXQtc2VjcmV0LXNlY3I"
	for _, format := range []string{"json", "text"} {
		var buf bytes.Buffer
		log, err := New(&buf, Options{Service: "control-plane", Level: "info", Format: format})
		if err != nil {
			t.Fatal(err)
		}
		var typedNil *nilErr
		log.Info("typed nil", "err", typedNil)
		log.Info("named bytes", "v", rawBytes("secret="+tok))
		log.Info("text form", "v", textToken{tok: tok})
		if strings.Contains(buf.String(), tok[5:]) {
			t.Errorf("%s: log leaks the token: %s", format, buf.String())
		}
		if !strings.Contains(buf.String(), "typed nil") {
			t.Errorf("%s: the typed-nil record was not written: %s", format, buf.String())
		}
	}
}
