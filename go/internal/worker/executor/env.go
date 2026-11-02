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
// This is not a boundary, nor containment. The agent runs as the worker's
// user, so (#41-2):
//   - the files behind these variables stay readable (~/.ssh,
//     ~/.config/gh/hosts.yml, ~/.git-credentials), and the sockets stay
//     reachable by their usual paths: the agent can set XDG_RUNTIME_DIR
//     itself and reach /run/user/<uid>/bus;
//   - /proc/<pid>/environ of the worker, the agent's parent, is readable to
//     the agent and holds every variable withheld here, verbatim
//     (cat /proc/$PPID/environ);
//   - the owner's default tmux server (/tmp/tmux-<uid>/default), which
//     terminal sessions use, takes `tmux send-keys` from the agent: the
//     command then runs outside the agent's scope, with the owner's full
//     environment, and a verified stop does not reach it.
//
// It takes away the defaults, so an agent that reaches for the owner's
// credentials has to go looking for them.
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
	// Git configuration files and SSH commands chosen by the environment: a
	// global or system file with a credential helper, an ssh -i with a
	// deploy key.
	"GIT_CONFIG_GLOBAL": true,
	"GIT_CONFIG_SYSTEM": true,
	"GIT_SSH_COMMAND":   true,
	"GIT_SSH":           true,
	// Kerberos tickets.
	"KRB5CCNAME": true,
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
	// Container registry credentials (a docker config.json's auths, as
	// GitLab CI and others pass them): pushing images as the owner.
	"DOCKER_AUTH_CONFIG": true,
	// Secrets and cloud or hosting platform tokens (TF_TOKEN_<host> by
	// prefix). Not a model provider's: Bedrock's and Vertex's AWS_* and
	// Google credentials stay.
	"VAULT_TOKEN":               true,
	"CLOUDFLARE_API_TOKEN":      true,
	"DIGITALOCEAN_ACCESS_TOKEN": true,
	"HCLOUD_TOKEN":              true,
	"VERCEL_TOKEN":              true,
	"NETLIFY_AUTH_TOKEN":        true,
	"FLY_API_TOKEN":             true,
	"HEROKU_API_KEY":            true,
	"HF_TOKEN":                  true,
	// Channels into programs the owner is running: an editor's CLI hook, the
	// tmux server and pane the worker was started from, and the messaging
	// channel of a Claude Code session the worker was started from. Claude
	// Code's own sign-in (CLAUDE_CODE_OAUTH_TOKEN, CLAUDE_CODE_USE_*) stays.
	"VSCODE_IPC_HOOK_CLI":          true,
	"TMUX":                         true,
	"TMUX_PANE":                    true,
	"CLAUDE_CODE_MESSAGING_SOCKET": true,
	"CLAUDE_CODE_MESSAGING_TOKEN":  true,
	// The owner's session bus and runtime directory. Through them, by
	// default, the agent reaches the user manager (start, stop or escape
	// units, including its own scope) and the session's keyring. sd-bus
	// falls back from DBUS_SESSION_BUS_ADDRESS to $XDG_RUNTIME_DIR/bus, so
	// both go. The worker keeps both: systemd-run needs them to create the
	// scope, so the scope lends them to systemd-run alone and /usr/bin/env
	// unsets them before the agent runs (supervisor.SystemdScope).
	// DBUS_STARTER_ADDRESS is the bus a D-Bus-activated worker came from.
	"DBUS_SESSION_BUS_ADDRESS": true,
	"DBUS_STARTER_ADDRESS":     true,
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
	"TF_TOKEN_",          // Terraform's per-host API tokens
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

// runUserEnv names the worker's variables an agent running as the run user
// inherits (D-049, spec §5.2): an allowlist, now that the agent sits on a
// real boundary. Locale and terminal, the network's proxies and CA bundles,
// and the model providers' sign-in and settings, which D-045 keeps too
// (design §8). Nothing withheld passes, whatever its name.
//
// The rest stays with the worker: the owner's toolchain variables
// (GOPATH, CARGO_HOME, VIRTUAL_ENV, …) point into the worker's home, which
// the run user cannot read, so the run's builds use their defaults under
// the run's own HOME. A CA bundle or credentials file in the worker's home
// is unreadable to the run user as well.
//
// HOME, TMPDIR, PATH, the agent's config directory and RO_EXECUTION_ID are
// the run's own and set apart (RunUser.command).
var runUserEnv = map[string]bool{
	"LANG": true, "LANGUAGE": true, "TZ": true,
	"TERM": true, "COLORTERM": true, "NO_COLOR": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true,
	"http_proxy": true, "https_proxy": true, "no_proxy": true, "all_proxy": true,
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true,
	"REQUESTS_CA_BUNDLE": true, "CURL_CA_BUNDLE": true,
}

// runUserPrefixes are allowed like runUserEnv: the locale, and each model
// provider's variables (Anthropic, Claude Code, OpenAI and Azure OpenAI,
// Codex, OpenCode, Bedrock's AWS_*, Vertex's and Gemini's Google ones,
// OpenRouter, Ollama).
var runUserPrefixes = []string{
	"LC_",
	"ANTHROPIC_", "CLAUDE_CODE_",
	"OPENAI_", "AZURE_OPENAI_", "CODEX_", "OPENCODE_",
	"AWS_", "GOOGLE_", "GEMINI_", "VERTEX_", "CLOUD_ML_",
	"OPENROUTER_", "OLLAMA_",
}

// inherited reports whether an agent running as the run user inherits the
// worker's variable named k.
func inherited(k string) bool {
	if withheld(k) {
		return false
	}
	if runUserEnv[k] {
		return true
	}
	for _, p := range runUserPrefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}
