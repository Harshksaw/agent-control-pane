package pty_test

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
)

func TestStartReadsOutput(t *testing.T) {
	ctx := context.Background()
	s, err := pty.Start(ctx, pty.Spec{
		Prog: "sh", Args: []string{"-c", "printf 'hello\\r\\n'"},
		Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()

	if got := readUntil(t, s, "hello"); !strings.Contains(got, "hello") {
		t.Fatalf("got %q, want it to contain hello", got)
	}
}

func TestWriteReachesTheChild(t *testing.T) {
	ctx := context.Background()
	s, err := pty.Start(ctx, pty.Spec{Prog: "cat", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()

	if _, err := s.Write([]byte("ping\r")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := readUntil(t, s, "ping"); !strings.Contains(got, "ping") {
		t.Fatalf("got %q, want it to contain ping", got)
	}
}

func TestStartSetsTermWhenTheEnvironmentHasNone(t *testing.T) {
	ctx := context.Background()
	s, err := pty.Start(ctx, pty.Spec{
		Prog: "sh", Args: []string{"-c", `printf 'term=%s.\n' "$TERM"`},
		Env:  []string{"PATH=" + os.Getenv("PATH")},
		Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	readUntil(t, s, "term="+pty.DefaultTerm+".")
}

func TestStartKeepsTermFromTheEnvironment(t *testing.T) {
	ctx := context.Background()
	s, err := pty.Start(ctx, pty.Spec{
		Prog: "sh", Args: []string{"-c", `printf 'term=%s.\n' "$TERM"`},
		Env:  []string{"PATH=" + os.Getenv("PATH"), "TERM=vt100"},
		Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	readUntil(t, s, "term=vt100.")
}

// readUntil reads until want appears or the deadline passes, so the test does
// not depend on how the kernel chunks pty reads.
func readUntil(t *testing.T, r io.Reader, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var b strings.Builder
	buf := make([]byte, 4096)
	for time.Now().Before(deadline) {
		n, err := r.Read(buf)
		b.Write(buf[:n])
		if strings.Contains(b.String(), want) {
			return b.String()
		}
		if err != nil {
			t.Fatalf("read failed before %q appeared: %v; got %q", want, err, b.String())
		}
	}
	t.Fatalf("timed out waiting for %q, got %q", want, b.String())
	return ""
}
