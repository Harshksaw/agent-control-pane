// Package home holds what the Home agent (D-046) is started with: its brief.
// The Home slot itself is a session.Manager slot, and its tools are
// `ro-worker mcp`.
package home

import (
	_ "embed"
	"strings"
)

//go:embed brief.md
var brief string

// Brief is the Home brief for an agent running in the projects root root.
// It names the run_control server and each of its tools: Claude Code finds
// MCP tools by searching when many servers load, and OpenCode reaches them
// through its own tool (H0).
func Brief(root string) string {
	return strings.ReplaceAll(brief, "{{ROOT}}", root)
}
