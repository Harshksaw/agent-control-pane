package agents_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
)

func TestInstalledListsOnlyProgramsFound(t *testing.T) {
	found := map[string]bool{"codex": true, "opencode": true}
	got := agents.Installed(func(prog string) (string, error) {
		if found[prog] {
			return "/usr/bin/" + prog, nil
		}
		return "", errors.New("not found")
	})
	if want := []string{"codex", "opencode"}; !slices.Equal(got, want) {
		t.Fatalf("Installed = %v, want %v", got, want)
	}
	if got := agents.Installed(func(string) (string, error) { return "", errors.New("no") }); len(got) != 0 {
		t.Fatalf("Installed with nothing on PATH = %v, want none", got)
	}
}

// The shell is allowed per worker (on unless RO_SHELL=off, D-073): it is
// registered, so a session can be started with it, but looking at PATH never
// lists it.
func TestShellIsRegisteredButNeverInstalled(t *testing.T) {
	if _, err := agents.Get(agents.Shell); err != nil {
		t.Fatal(err)
	}
	got := agents.Installed(func(prog string) (string, error) { return "/bin/" + prog, nil })
	if slices.Contains(got, agents.Shell) {
		t.Fatalf("Installed = %v lists the shell", got)
	}
	a, _ := agents.Get(agents.Shell)
	if _, args := a.AgentCommand(); !slices.Equal(args, []string{"-l"}) {
		t.Fatalf("the shell runs as a login shell, got args %v", args)
	}
}
