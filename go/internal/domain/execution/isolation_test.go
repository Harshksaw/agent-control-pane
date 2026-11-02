package execution

import (
	"errors"
	"strings"
	"testing"
)

func TestChooseIsolationPrefersTheRunUserAndNeverHostsARealAgent(t *testing.T) {
	for _, tc := range []struct {
		agent   string
		runUser bool
		want    Isolation
	}{
		{"claude-code", true, IsolationRunUser},
		{"codex", true, IsolationRunUser},
		{MockAgentType, true, IsolationRunUser},
		{MockAgentType, false, IsolationHost},
	} {
		if got, err := ChooseIsolation(tc.agent, tc.runUser); err != nil || got != tc.want {
			t.Errorf("ChooseIsolation(%q, %v) = %q, %v; want %q", tc.agent, tc.runUser, got, err, tc.want)
		}
	}
	for _, agent := range []string{"claude-code", "codex", "opencode", "", "Mock"} {
		got, err := ChooseIsolation(agent, false)
		if !errors.Is(err, ErrIsolationUnavailable) || got != "" || !strings.Contains(err.Error(), "setup-run-user") {
			t.Errorf("ChooseIsolation(%q, false) = %q, %v; want ErrIsolationUnavailable", agent, got, err)
		}
	}
}
