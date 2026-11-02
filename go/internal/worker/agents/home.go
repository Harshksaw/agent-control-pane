package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// HomeServer is the name the Home tools' MCP server is loaded under, in
// every agent (D-046). The brief names it.
const HomeServer = "run_control"

// HomeLauncher is implemented by adapters that can run as the Home agent
// (D-046). The H0 spike confirmed Claude Code 2.1.314, codex-cli 0.165.0 and
// OpenCode 2.0.32 each load the Home tools and brief this way, keep the
// owner's own MCP servers, and start the server below the tmux pane's
// process (docs/research/2026-10-30-home-agent-h0-spike.md).
type HomeLauncher interface {
	// HomeCommand is AgentCommand plus what loads the Home tools and brief:
	// the program, its arguments, and environment variables (NAME=value)
	// for the agent's process.
	HomeCommand(h HomeLaunch) (prog string, args, env []string, err error)
}

// HomeLaunch is what a Home agent is started with.
type HomeLaunch struct {
	// Worker is the absolute path of the running ro-worker binary; the
	// agent runs `<Worker> mcp --state-dir <StateDir>` as its Home tools'
	// server.
	Worker string
	// StateDir is the worker's state directory, where the server finds the
	// Home socket and token. It travels as an argument: the tab's
	// environment need not hold the worker's RO_WORKER_STATE_DIR, and an
	// agent may not pass its environment on to its MCP servers. The path is
	// not a secret; the token stays in the directory.
	StateDir string
	// Brief is the Home brief (package home).
	Brief string
	// BriefFile is the absolute path of a file holding Brief, for an agent
	// that reads its instructions from a file (OpenCode).
	BriefFile string
}

func (h HomeLaunch) check() error {
	if !filepath.IsAbs(h.Worker) {
		return fmt.Errorf("the Home tools need ro-worker's absolute path, not %q", h.Worker)
	}
	if !filepath.IsAbs(h.StateDir) {
		return fmt.Errorf("the Home tools need the worker's absolute state directory, not %q", h.StateDir)
	}
	if strings.TrimSpace(h.Brief) == "" {
		return errors.New("the Home brief is empty")
	}
	return nil
}

// serverArgs are the Home tools' server's arguments, after Worker.
func (h HomeLaunch) serverArgs() []string { return []string{"mcp", "--state-dir", h.StateDir} }

func (claudeCode) HomeCommand(h HomeLaunch) (string, []string, []string, error) {
	if err := h.check(); err != nil {
		return "", nil, nil, err
	}
	cfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
		HomeServer: map[string]any{"command": h.Worker, "args": h.serverArgs()},
	}})
	if err != nil {
		return "", nil, nil, err
	}
	// No --strict-mcp-config: the owner's own servers load too.
	return "claude", []string{"--mcp-config", string(cfg), "--append-system-prompt", h.Brief}, nil, nil
}

func (codex) HomeCommand(h HomeLaunch) (string, []string, []string, error) {
	if err := h.check(); err != nil {
		return "", nil, nil, err
	}
	// -c values are TOML. developer_instructions adds to Codex's own prompt;
	// base_instructions would replace it. Without the update check, an
	// "Update available" prompt would hold the MCP server back until someone
	// answers it (H0 addendum).
	args := make([]string, 0, 3)
	for _, a := range h.serverArgs() {
		args = append(args, tomlString(a))
	}
	return "codex", []string{
		"-c", "check_for_update_on_startup=false",
		"-c", "mcp_servers." + HomeServer + ".command=" + tomlString(h.Worker),
		"-c", "mcp_servers." + HomeServer + ".args=[" + strings.Join(args, ",") + "]",
		"-c", "developer_instructions=" + tomlString(h.Brief),
	}, nil, nil
}

func (openCode) HomeCommand(h HomeLaunch) (string, []string, []string, error) {
	if err := h.check(); err != nil {
		return "", nil, nil, err
	}
	if !filepath.IsAbs(h.BriefFile) {
		return "", nil, nil, fmt.Errorf("OpenCode reads the Home brief from a file, and %q is not an absolute path", h.BriefFile)
	}
	cfg, err := json.Marshal(map[string]any{
		"mcp": map[string]any{HomeServer: map[string]any{
			"type": "local", "command": append([]string{h.Worker}, h.serverArgs()...), "enabled": true,
		}},
		"instructions": []string{h.BriefFile},
	})
	if err != nil {
		return "", nil, nil, err
	}
	// The shared background service never sees the variable; a private
	// server does. OpenCode merges it with the owner's own configuration.
	return "opencode", []string{"--standalone"}, []string{"OPENCODE_CONFIG_CONTENT=" + string(cfg)}, nil
}

// tomlString quotes s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
