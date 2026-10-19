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
