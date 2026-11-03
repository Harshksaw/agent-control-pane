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
	// SessionMeta is a JSON object sent as session/new's _meta, for
	// adapters that take session options there.
	SessionMeta string
	// RefuseRepoPaths are paths, from the repository's root, of agent
	// settings the adapter would load and has no way to be told to ignore.
	// The worker refuses a run in a repository carrying any of them (design
	// §6, plan task A7).
	RefuseRepoPaths []string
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
//
// A repository's own Claude settings (.claude/settings.json and
// settings.local.json, which can pre-allow commands, add hooks and MCP
// servers) are kept out rather than refused: claude-agent-acp passes
// _meta.claudeCode.options to the Claude Agent SDK over its own defaults,
// and settingSources ["user"] loads only the user's settings, which here
// are the execution's own CLAUDE_CONFIG_DIR holding nothing but the
// sign-in (design §8). allowDangerouslySkipPermissions false also takes
// bypassPermissions out of the session's modes. Checked against
// claude-agent-acp 0.90.0 on 3 Nov without a prompt (no model quota):
// session/new with this _meta starts the Claude CLI with
// --setting-sources=user and without --allow-dangerously-skip-permissions,
// and without it with --setting-sources=user,project,local. Not yet with a
// real prompt (plan task A0). The adapter still reads the project's
// settings for its own mode and model lists; the pinned mode is set and
// checked after session/new.
func (claudeCode) ACP(string) ACP {
	return ACP{
		Prog:         "npx",
		Args:         []string{"-y", "@agentclientprotocol/claude-agent-acp@0.90.0"},
		ConfigDirEnv: "CLAUDE_CONFIG_DIR",
		Mode:         "default",
		SessionMeta:  ClaudeSessionMeta,
	}
}

// ClaudeSessionMeta is the _meta claude-agent-acp's session/new gets: the
// SDK's setting sources limited to the user's own, and no bypass mode (see
// claudeCode.ACP).
const ClaudeSessionMeta = `{"claudeCode":{"options":{"settingSources":["user"],"allowDangerouslySkipPermissions":false}}}`

// CodexSettingsPaths are the repository paths Codex would read as its own
// project configuration (config.toml, rules). codex-acp has no option that
// keeps them out, so a repository carrying them is refused.
var CodexSettingsPaths = []string{".codex"}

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
		Prog:            "npx",
		Args:            []string{"-y", "@agentclientprotocol/codex-acp@2.2.2"},
		ConfigDirEnv:    "CODEX_HOME",
		Mode:            mode,
		RefuseRepoPaths: CodexSettingsPaths,
	}
}
