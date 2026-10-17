package agents

// ACP is how to run an adapter's ACP server for a supervised run.
type ACP struct {
	Prog string
	Args []string
	// ConfigDirEnv names the variable that points the adapter at its config
	// directory. Each execution gets its own (design §8).
	ConfigDirEnv string
	// Mode is the session mode the run is pinned to (design §6).
	Mode string
}

// ACPAdapter is implemented by adapters that can run supervised. The
// versions are the ones the ACP compatibility spike (#40) tested; re-run its
// matrix before changing them.
type ACPAdapter interface {
	// ACP returns how to run the adapter under the named approval policy.
	ACP(policy string) ACP
}

// Approval policy names (design §6). Evaluating them is the executor's.
const (
	PolicyReadOnly = "read-only"
	PolicyAsk      = "ask"
	PolicyTrusted  = "trusted"
)

// KnownPolicy reports whether name is one of the approval policies.
func KnownPolicy(name string) bool {
	switch name {
	case PolicyReadOnly, PolicyAsk, PolicyTrusted:
		return true
	}
	return false
}

// Claude's mode is always "default": it asks before changes. Never
// acceptEdits or bypassPermissions.
func (claudeCode) ACP(string) ACP {
	return ACP{
		Prog:         "npx",
		Args:         []string{"-y", "@agentclientprotocol/claude-agent-acp@0.90.0"},
		ConfigDirEnv: "CLAUDE_CONFIG_DIR",
		Mode:         "default",
	}
}

// Codex runs workspace-write under the ask and trusted policies and
// read-only under anything else, so a misspelt policy never grants writes.
// Never agent-full-access. codex-acp 2.2.2 declares caret ranges
// for its own dependencies, so this pins the package, not its whole tree.
func (codex) ACP(policy string) ACP {
	mode := "read-only"
	if policy == PolicyAsk || policy == PolicyTrusted {
		mode = "workspace-write"
	}
	return ACP{
		Prog:         "npx",
		Args:         []string{"-y", "@agentclientprotocol/codex-acp@2.2.2"},
		ConfigDirEnv: "CODEX_HOME",
		Mode:         mode,
	}
}
