// Package agents defines the agent adapter interface. Vendor-specific
// adapters live behind it, so nothing above this package knows which agent is
// running. Adapters name a program; they know nothing about pty, tmux or the
// control plane.
//
// This package owns the adapter names (docs/architecture/naming.md). The same
// strings are the RO_AGENT values and the terminal_sessions.agent_type values
// (D-004).
package agents

import (
	"fmt"
	"maps"
	"slices"
)

// Adapter describes one agent CLI.
type Adapter interface {
	// Name is the stable identifier reported in worker capabilities.
	Name() string
	// AgentCommand is the program to run and its arguments.
	AgentCommand() (prog string, args []string)
}

var registry = map[string]Adapter{
	claudeCode{}.Name(): claudeCode{},
	codex{}.Name():      codex{},
	openCode{}.Name():   openCode{},
	Shell:               shell{},
}

// Get returns the adapter registered under name.
func Get(name string) (Adapter, error) {
	a, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown agent adapter %q (known: %v)", name, Names())
	}
	return a, nil
}

// Names lists every registered adapter, sorted.
func Names() []string {
	return slices.Sorted(maps.Keys(registry))
}

// Installed lists, sorted, the adapters whose program lookPath finds:
// exec.LookPath in production. They are what the worker reports in
// capabilities.agents, so the dashboard offers only agents it can start.
func Installed(lookPath func(string) (string, error)) []string {
	var out []string
	for _, name := range Names() {
		if name == Shell {
			// Reported by the worker unless RO_SHELL=off, not found by looking.
			continue
		}
		prog, _ := registry[name].AgentCommand()
		if _, err := lookPath(prog); err == nil {
			out = append(out, name)
		}
	}
	return out
}
