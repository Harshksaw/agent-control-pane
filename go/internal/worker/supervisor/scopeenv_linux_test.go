//go:build linux

package supervisor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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

// systemd-run's command line, as a pure function so a clean CI run (no user
// manager, every real-scope test skipped) still checks the env(1) wrap.
func TestScopeArgs(t *testing.T) {
	head := []string{
		"--user", "--scope", "--quiet",
		"--unit=ro-exec-exec_1.scope",
		"--description=supervised execution exec_1",
		"-p", "RuntimeMaxSec=60.000s",
		"-p", "TimeoutStopSec=5.000s",
		"--",
	}
	bus := []string{"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"}
	tests := []struct {
		name  string
		path  string
		args  []string
		unset []string
		want  []string // after head
	}{
		{
			name:  "env unsets each lent variable, then ends its options",
			path:  "/usr/bin/npx",
			args:  []string{"-y", "@zed-industries/claude-code-acp"},
			unset: bus,
			want: []string{"/usr/bin/env", "-u", "DBUS_SESSION_BUS_ADDRESS", "-u", "XDG_RUNTIME_DIR", "--",
				"/usr/bin/npx", "-y", "@zed-industries/claude-code-acp"},
		},
		{
			name:  "one variable lent",
			path:  "npx",
			unset: []string{"XDG_RUNTIME_DIR"},
			want:  []string{"/usr/bin/env", "-u", "XDG_RUNTIME_DIR", "--", "npx"},
		},
		{
			name:  "a path starting with - is the command, not an option",
			path:  "-agent",
			args:  []string{"--help"},
			unset: bus,
			want:  []string{"/usr/bin/env", "-u", "DBUS_SESSION_BUS_ADDRESS", "-u", "XDG_RUNTIME_DIR", "--", "-agent", "--help"},
		},
		{
			name:  "the agent's arguments pass through unchanged",
			path:  "/bin/agent",
			args:  []string{"K=V", "-u", "PATH", "--", "-i", "a=b=c"},
			unset: bus,
			want: []string{"/usr/bin/env", "-u", "DBUS_SESSION_BUS_ADDRESS", "-u", "XDG_RUNTIME_DIR", "--",
				"/bin/agent", "K=V", "-u", "PATH", "--", "-i", "a=b=c"},
		},
		{
			name: "nothing to unset: no env",
			path: "/bin/agent",
			args: []string{"x=y"},
			want: []string{"/bin/agent", "x=y"},
		},
		{
			name: "nothing to unset: a path with = is fine",
			path: "/opt/a=b/agent",
			want: []string{"/opt/a=b/agent"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec := Spec{ExecutionID: "exec_1", Path: tc.path, Args: tc.args, RuntimeMax: time.Minute}
			got, err := scopeArgs("ro-exec-exec_1.scope", spec, 5*time.Second, "/usr/bin/env", tc.unset)
			if err != nil {
				t.Fatal(err)
			}
			if want := append(slices.Clone(head), tc.want...); !slices.Equal(got, want) {
				t.Fatalf("scopeArgs =\n  %q\nwant\n  %q", got, want)
			}
		})
	}
}

// Under env(1), a path with '=' would be taken as a variable and something
// else run: it is refused. So is a wrap without env.
func TestScopeArgsRefuses(t *testing.T) {
	unset := []string{"XDG_RUNTIME_DIR"}
	spec := Spec{ExecutionID: "exec_1", Path: "/opt/a=b/agent", RuntimeMax: time.Minute}
	if _, err := scopeArgs("u.scope", spec, time.Second, "/usr/bin/env", unset); err == nil || !strings.Contains(err.Error(), "'='") {
		t.Fatalf("path with '=': err = %v", err)
	}
	spec.Path = "/bin/agent"
	if _, err := scopeArgs("u.scope", spec, time.Second, "", unset); err == nil {
		t.Fatal("a wrap without env was accepted")
	}
}

// env(1) is /usr/bin/env, never a shim earlier on the worker's PATH (which
// may start with the agent-writable ~/.local/bin). PATH is only the
// fallback.
func TestFindEnvPrefersUsrBin(t *testing.T) {
	shimDir := t.TempDir()
	shim := filepath.Join(shimDir, "env")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+":/usr/bin:/bin")

	fixed := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(fixed, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := envPath
	t.Cleanup(func() { envPath = old })

	envPath = fixed
	if got, err := findEnv(); err != nil || got != fixed {
		t.Fatalf("findEnv = %q, %v; want %q", got, err, fixed)
	}
	envPath = filepath.Join(t.TempDir(), "missing")
	if got, err := findEnv(); err != nil || got != shim {
		t.Fatalf("fallback: findEnv = %q, %v; want %q", got, err, shim)
	}
	if old != "/usr/bin/env" {
		t.Fatalf("envPath = %q, want /usr/bin/env", old)
	}
}
