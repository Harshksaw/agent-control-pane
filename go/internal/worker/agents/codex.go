package agents

// codex runs OpenAI's Codex CLI in its interactive terminal UI. Like
// claude-code it is started with no arguments: the worker's tmux session
// is the terminal it draws in, and its own configuration (~/.codex) decides
// models, sandbox and approval policy.
type codex struct{}

func (codex) Name() string { return "codex" }

func (codex) AgentCommand() (string, []string) { return "codex", nil }
