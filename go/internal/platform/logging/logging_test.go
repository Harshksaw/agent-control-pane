package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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
