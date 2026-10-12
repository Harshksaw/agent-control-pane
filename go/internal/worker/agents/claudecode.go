package agents

type claudeCode struct{}

func (claudeCode) Name() string { return "claude-code" }

func (claudeCode) AgentCommand() (string, []string) { return "claude", nil }
