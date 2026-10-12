package pty_test

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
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
	// The terminal echoes "ping" by itself, so the test waits for a reply only
	// the child can produce.
	s, err := pty.Start(ctx, pty.Spec{
		Prog: "sh", Args: []string{"-c", `read line; printf 'child got <%s>\n' "$line"`},
		Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()

	if _, err := s.Write([]byte("ping\r")); err != nil {
		t.Fatalf("write: %v", err)
	}
	readUntil(t, s, "child got <ping>")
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

func TestStartReplacesDumbTerm(t *testing.T) {
	ctx := context.Background()
	s, err := pty.Start(ctx, pty.Spec{
		Prog: "sh", Args: []string{"-c", `printf 'term=%s.\n' "$TERM"`},
		Env:  []string{"PATH=" + os.Getenv("PATH"), "TERM=dumb"},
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

func TestStartUsesDefaultTermWhenTheLastTermIsEmpty(t *testing.T) {
	ctx := context.Background()
	s, err := pty.Start(ctx, pty.Spec{
		Prog: "sh", Args: []string{"-c", `printf 'term=%s.\n' "$TERM"`},
		Env:  []string{"PATH=" + os.Getenv("PATH"), "TERM=vt100", "TERM="},
		Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = s.Close() }()
	readUntil(t, s, "term="+pty.DefaultTerm+".")
}

// readUntil reads until want appears, failing the test on a read error or
// after five seconds, so it does not depend on how the kernel chunks pty
// reads. A pty Read blocks with no deadline, so reads run in a goroutine and
// the deadline is enforced here. That goroutine ends when the session is
// closed; call readUntil at most once per reader, or a leftover read could
// take the next call's output.
func readUntil(t *testing.T, r io.Reader, want string) string {
	t.Helper()
	type chunk struct {
		data []byte
		err  error
	}
	chunks := make(chan chunk, 16)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			chunks <- chunk{append([]byte(nil), buf[:n]...), err}
			if err != nil {
				return
			}
		}
	}()

	deadline := time.After(5 * time.Second)
	var b strings.Builder
	for {
		select {
		case c := <-chunks:
			b.Write(c.data)
			if strings.Contains(b.String(), want) {
				return b.String()
			}
			if c.err != nil {
				t.Fatalf("read failed before %q appeared: %v; got %q", want, c.err, b.String())
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q, got %q", want, b.String())
		}
	}
}

// Close alone does not reap the child; Wait does. A child that has exited
// but not been waited for is a zombie, which still answers kill(pid, 0).
func TestWaitReapsAndCloseAloneDoesNot(t *testing.T) {
	ctx := context.Background()
	s, err := pty.Start(ctx, pty.Spec{Prog: "sh", Args: []string{"-c", "exit 0"}, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	pid := s.Pid()
	_ = s.Close()
	time.Sleep(200 * time.Millisecond) // long enough for sh to exit
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("kill(pid, 0) = %v before Wait; expected a zombie to still exist", err)
	}
	_ = s.Wait() // the exit status does not matter here, only the reaping
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("kill(pid, 0) = %v after Wait, want ESRCH", err)
	}
}
