package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
)

func TestARefusedCredentialExitsWithStatus3(t *testing.T) {
	if got := exitCode(fmt.Errorf("run: %w", connection.ErrCredentialRefused)); got != 3 {
		t.Errorf("refused credential: exit %d, want 3", got)
	}
	if got := exitCode(errors.New("anything else")); got != 1 {
		t.Errorf("other error: exit %d, want 1", got)
	}
}

// join needs --server; without --code it connects through the browser
// (D-029), so that alone is not a usage error.
func TestJoinNeedsAServer(t *testing.T) {
	for _, args := range [][]string{
		{"join"}, {"join", "--code", "AAAA-BBBB"}, {"join", "--server", "https://ro.example.com", "extra"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "usage: ro-worker join") {
			t.Errorf("%v: err = %v, want the usage", args, err)
		}
	}
}

// mcp needs the worker's state directory, absolute: the Home tab passes it.
func TestMCPNeedsAnAbsoluteStateDir(t *testing.T) {
	for _, args := range [][]string{{"mcp"}, {"mcp", "--state-dir", "state"}, {"mcp", "--state-dir", "/s", "extra"}} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "usage: ro-worker mcp") {
			t.Errorf("%v: err = %v, want the usage", args, err)
		}
	}
}

func TestSetupRunUserNeedsRootAndNoStrayArguments(t *testing.T) {
	if err := setupRunUser([]string{"ro-agent"}, io.Discard); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("a stray argument: %v", err)
	}
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("checks the refusal of a non-root user on Linux")
	}
	if err := setupRunUser([]string{"--worker-user", "ro-agent"}, io.Discard); err == nil || !strings.Contains(err.Error(), "as root") {
		t.Fatalf("not root: %v", err)
	}
}
