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

func TestGetCodex(t *testing.T) {
	a, err := agents.Get("codex")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if prog, args := a.AgentCommand(); a.Name() != "codex" || prog != "codex" || len(args) != 0 {
		t.Fatalf("codex adapter = %q runs %q %v, want codex running codex with no arguments", a.Name(), prog, args)
	}
}

// Worker capabilities list every adapter, sorted.
func TestNamesListsBothAgents(t *testing.T) {
	if got := agents.Names(); !slices.Equal(got, []string{"claude-code", "codex"}) {
		t.Fatalf("Names() = %v, want [claude-code codex]", got)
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

// Supervised runs pin a mode that asks or confines, never one that skips
// approvals.
func TestACPPinsSafeModes(t *testing.T) {
	for _, name := range agents.Names() {
		a, _ := agents.Get(name)
		acp, ok := a.(agents.ACPAdapter)
		if !ok {
			t.Fatalf("%s cannot run supervised", name)
		}
		for _, policy := range []string{agents.PolicyReadOnly, agents.PolicyAsk, agents.PolicyTrusted, ""} {
			spec := acp.ACP(policy)
			if spec.Prog == "" || spec.ConfigDirEnv == "" {
				t.Fatalf("%s/%s: incomplete spec %+v", name, policy, spec)
			}
			switch spec.Mode {
			case "acceptEdits", "bypassPermissions", "agent-full-access", "":
				t.Fatalf("%s/%s pins mode %q", name, policy, spec.Mode)
			}
		}
	}
	codex, _ := agents.Get("codex")
	for _, policy := range []string{"", "readonly", "Trusted"} {
		if m := codex.(agents.ACPAdapter).ACP(policy).Mode; m != "read-only" {
			t.Fatalf("codex under unknown policy %q pins %q, want read-only", policy, m)
		}
		if agents.KnownPolicy(policy) {
			t.Fatalf("policy %q counted as known", policy)
		}
	}
	if m := codex.(agents.ACPAdapter).ACP(agents.PolicyReadOnly).Mode; m != "read-only" {
		t.Fatalf("codex read-only policy pins %q", m)
	}
}
