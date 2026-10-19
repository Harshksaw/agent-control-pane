package session_test

import (
	"slices"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/slots"
)

func TestNewRecordsTheAgentOnlyWhenAsked(t *testing.T) {
	cfg := session.Config{Agent: "codex", TmuxSession: "ro-main", WorkspaceDir: t.TempDir(), Record: true}
	want := []pty.UserOption{{Name: slots.OptionAgent, Value: "codex"}, {Name: slots.OptionDir, Value: cfg.WorkspaceDir}}
	if got := session.BackendOptionsForTest(t, cfg); !slices.Equal(got, want) {
		t.Fatalf("options = %v, want %v", got, want)
	}
	cfg.Record = false
	if got := session.BackendOptionsForTest(t, cfg); len(got) != 0 {
		t.Fatalf("options without Record = %v, want none", got)
	}
}
