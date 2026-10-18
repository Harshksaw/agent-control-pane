package agents

// openCode runs OpenCode (opencode.ai) in its interactive terminal UI. Like
// the others it is started with no arguments: the worker's tmux session is
// the terminal it draws in, and its own configuration and sign-in
// (`opencode auth login`) decide providers and models.
type openCode struct{}

func (openCode) Name() string { return "opencode" }

func (openCode) AgentCommand() (string, []string) { return "opencode", nil }
