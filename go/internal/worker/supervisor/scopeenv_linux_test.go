//go:build linux

package supervisor

import (
	"slices"
	"testing"
)

// systemd-run is lent the worker's user bus only where the agent's
// environment lacks it, and exactly those variables are unset again before
// the agent runs (D-045).
func TestScopeEnv(t *testing.T) {
	const (
		dbus = "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"
		xdg  = "XDG_RUNTIME_DIR=/run/user/1000"
	)
	worker := []string{"PATH=/bin", "SSH_AUTH_SOCK=/tmp/ssh/agent", xdg, dbus}
	tests := []struct {
		name      string
		agent     []string
		worker    []string
		wantEnv   []string
		wantUnset []string
	}{
		{
			name:      "lent and unset",
			agent:     []string{"PATH=/usr/bin"},
			worker:    worker,
			wantEnv:   []string{"PATH=/usr/bin", dbus, xdg},
			wantUnset: []string{"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"},
		},
		{
			name:    "the agent's own values are kept",
			agent:   []string{"PATH=/usr/bin", "DBUS_SESSION_BUS_ADDRESS=unix:path=/x", "XDG_RUNTIME_DIR=/y"},
			worker:  worker,
			wantEnv: []string{"PATH=/usr/bin", "DBUS_SESSION_BUS_ADDRESS=unix:path=/x", "XDG_RUNTIME_DIR=/y"},
		},
		{
			name:      "only what the worker has",
			agent:     []string{"PATH=/usr/bin"},
			worker:    []string{xdg},
			wantEnv:   []string{"PATH=/usr/bin", xdg},
			wantUnset: []string{"XDG_RUNTIME_DIR"},
		},
		{
			name:    "nothing to lend",
			agent:   []string{"PATH=/usr/bin"},
			worker:  []string{"PATH=/bin", "XDG_RUNTIME_DIRX=/z"},
			wantEnv: []string{"PATH=/usr/bin"},
		},
		{
			name:    "only the user bus is lent",
			agent:   nil,
			worker:  []string{"SSH_AUTH_SOCK=/tmp/ssh/agent", "GH_TOKEN=x"},
			wantEnv: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			agent := slices.Clone(tc.agent)
			env, unset := scopeEnv(agent, tc.worker)
			if !slices.Equal(env, tc.wantEnv) || !slices.Equal(unset, tc.wantUnset) {
				t.Fatalf("scopeEnv = %q, %q; want %q, %q", env, unset, tc.wantEnv, tc.wantUnset)
			}
			if !slices.Equal(agent, tc.agent) {
				t.Fatalf("the agent's environment was changed: %q", agent)
			}
		})
	}
}
