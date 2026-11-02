package home_test

import (
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/home"
)

// The brief names the server and every tool: Claude Code finds deferred MCP
// tools by searching, and OpenCode reaches them through its own tool (H0).
func TestTheBriefNamesTheRootTheServerAndEveryTool(t *testing.T) {
	b := home.Brief("/home/ro-agent/projects")
	for _, want := range []string{"/home/ro-agent/projects", agents.HomeServer,
		"list_projects", "list_agents", "open_agent", "end_agent", "request_status"} {
		if !strings.Contains(b, want) {
			t.Errorf("the brief does not name %q", want)
		}
	}
	if strings.Contains(b, "{{") || strings.HasSuffix(strings.TrimSpace(b), ";") {
		t.Errorf("brief:\n%s", b)
	}
	if n := len(b); n > 4<<10 {
		t.Errorf("the brief is %d bytes; it travels in the agent's arguments", n)
	}
}
