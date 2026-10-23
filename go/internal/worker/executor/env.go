package executor

import "strings"

// withheldEnv names the worker's variables a supervised agent never inherits
// (D-045). Each one hands a process ambient authority that tools use without
// being asked: `git push` signs in through the SSH agent, `gh` and `glab`
// read their token from the environment, `systemctl --user` finds the
// owner's user manager. The agent's task is its worktree; reaching past it
// with the owner's keys needs a deliberate step, not a default.
//
// It is a denylist, not an allowlist, on purpose. The agent runs the
// project's own builds and tests, which need the owner's toolchain variables
// (GOPATH, CARGO_HOME, JAVA_HOME, VIRTUAL_ENV, proxies, CA bundles, …), and
// it authenticates to its model provider through variables this list must
// not guess at (ANTHROPIC_API_KEY, OPENAI_API_KEY, base URLs, Bedrock's and
// Vertex's cloud credentials; design §8). Those stay.
//
// This is not a boundary. The agent runs as the worker's user, so the files
// behind these variables stay readable (~/.ssh, ~/.config/gh/hosts.yml,
// ~/.git-credentials) and the sockets stay reachable by their usual paths
// (/run/user/<uid>/bus); see #41-2. It takes away the defaults, so an agent
// that reaches for the owner's credentials has to go looking for them.
var withheldEnv = map[string]bool{
	// The SSH agent: push and sign in anywhere the owner's keys are
	// accepted.
	"SSH_AUTH_SOCK": true,
	"SSH_AGENT_PID": true,
	// Programs git and ssh run to ask for a password or token. An editor's
	// terminal sets these to a helper that answers with the editor's own
	// forge sign-in.
	"GIT_ASKPASS": true,
	"SSH_ASKPASS": true,
	// Git configuration from the environment, which can carry a credential
	// helper or an Authorization header (GIT_CONFIG_KEY_n / _VALUE_n are
	// withheld by prefix).
	"GIT_CONFIG_PARAMETERS": true,
	"GIT_CONFIG_COUNT":      true,
	// Forge tokens, read by gh, glab, tea and most forge clients.
	"GH_TOKEN":                true,
	"GITHUB_TOKEN":            true,
	"GH_ENTERPRISE_TOKEN":     true,
	"GITHUB_ENTERPRISE_TOKEN": true,
	"GITLAB_TOKEN":            true,
	"GITLAB_ACCESS_TOKEN":     true,
	"GL_TOKEN":                true,
	"CI_JOB_TOKEN":            true,
	"GITEA_TOKEN":             true,
	"BITBUCKET_TOKEN":         true,
	// Package registry publish tokens: publishing as the owner is pushing
	// code under their name, like a forge token.
	"NPM_TOKEN":            true,
	"NODE_AUTH_TOKEN":      true,
	"CARGO_REGISTRY_TOKEN": true,
	"TWINE_PASSWORD":       true,
	"UV_PUBLISH_TOKEN":     true,
	"UV_PUBLISH_PASSWORD":  true,
	"GEM_HOST_API_KEY":     true,
	// The owner's session bus and runtime directory. Through them the agent
	// reaches the user manager (start, stop or escape units, including its
	// own scope) and the session's keyring. sd-bus falls back from
	// DBUS_SESSION_BUS_ADDRESS to $XDG_RUNTIME_DIR/bus, so both go. The
	// worker keeps both: systemd-run needs them to create the scope, and the
	// scope lends them to systemd-run alone (supervisor.SystemdScope).
	"DBUS_SESSION_BUS_ADDRESS": true,
	"XDG_RUNTIME_DIR":          true,
}

// withheldPrefixes are withheld like withheldEnv. RO_ is the worker's own
// configuration and anything secret in it (design §8: the worker's rowk_
// secret is never in the agent's environment).
var withheldPrefixes = []string{
	"RO_",
	"GIT_CONFIG_KEY_",
	"GIT_CONFIG_VALUE_",
	"VSCODE_GIT_",        // VS Code's askpass channel to its GitHub sign-in
	"POETRY_PYPI_TOKEN_", // Poetry's per-repository publish tokens
	"POETRY_HTTP_BASIC_", // and passwords
}

// withheld reports whether the agent must not inherit the worker's variable
// named k.
func withheld(k string) bool {
	if withheldEnv[k] {
		return true
	}
	for _, p := range withheldPrefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// agentEnv builds the agent's environment: the worker's own (base), without
// what withheld names or an inherited agent config pointer, plus the spec's
// additions and the execution's own config directory. The spec's additions
// are the adapter's and are kept as given.
func agentEnv(base []string, spec AgentSpec, configDir string) []string {
	out := make([]string, 0, len(base)+len(spec.Env)+1)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if withheld(k) || (spec.ConfigDirEnv != "" && k == spec.ConfigDirEnv) {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, spec.Env...)
	if spec.ConfigDirEnv != "" {
		out = append(out, spec.ConfigDirEnv+"="+configDir)
	}
	return out
}
