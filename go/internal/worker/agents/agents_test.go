package agents_test

import (
	"slices"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
)

func TestGetClaudeCode(t *testing.T) {
	a, err := agents.Get("claude-code")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if a.Name() != "claude-code" {
		t.Fatalf("Name = %q, want claude-code", a.Name())
	}
	prog, _ := a.AgentCommand()
	if prog != "claude" {
		t.Fatalf("prog = %q, want claude", prog)
	}
}

func TestGetUnknownAdapter(t *testing.T) {
	if _, err := agents.Get("nope"); err == nil {
		t.Fatal("want an error for an unknown adapter")
	}
}

func TestNamesIncludesClaudeCode(t *testing.T) {
	if !slices.Contains(agents.Names(), "claude-code") {
		t.Fatalf("Names() = %v, want it to contain claude-code", agents.Names())
	}
}

// Names feeds worker capabilities, so its order must not depend on map
// iteration.
func TestNamesAreSorted(t *testing.T) {
	names := agents.Names()
	if !slices.IsSorted(names) {
		t.Fatalf("Names() = %v, want sorted", names)
	}
}

// Every registered adapter must be reachable by the name it reports, and
// names must be lowercase kebab-case (docs/architecture/naming.md).
func TestRegisteredNamesRoundTrip(t *testing.T) {
	for _, n := range agents.Names() {
		a, err := agents.Get(n)
		if err != nil {
			t.Fatalf("Get(%q): %v", n, err)
		}
		if a.Name() != n {
			t.Fatalf("Get(%q).Name() = %q", n, a.Name())
		}
		for _, r := range n {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				t.Fatalf("adapter name %q is not lowercase kebab-case", n)
			}
		}
	}
}
