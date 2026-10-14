package main

import (
	"errors"
	"fmt"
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

func TestJoinNeedsServerAndCode(t *testing.T) {
	for _, args := range [][]string{
		{"join"}, {"join", "--server", "https://ro.example.com"}, {"join", "--code", "AAAA-BBBB"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "usage: ro-worker join") {
			t.Errorf("%v: err = %v, want the usage", args, err)
		}
	}
}
