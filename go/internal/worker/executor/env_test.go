package executor

import (
	"slices"
	"testing"
)

// What the agent inherits from the worker (D-045): ambient credentials and
// the owner's session bus are withheld; the toolchain, the agent's own
// provider sign-in and the adapter's additions stay.
func TestAgentEnv(t *testing.T) {
	spec := AgentSpec{ConfigDirEnv: "CLAUDE_CONFIG_DIR"}
	tests := []struct {
		name string
		base []string
		spec AgentSpec
		want []string
	}{
		{
			name: "toolchain and locale stay",
			base: []string{"PATH=/usr/bin:/bin", "HOME=/home/u", "USER=u", "LANG=C.UTF-8", "LC_ALL=C", "TERM=dumb", "TMPDIR=/tmp/u",
				"GOPATH=/home/u/go", "CARGO_HOME=/home/u/.cargo", "VIRTUAL_ENV=/v", "HTTPS_PROXY=http://p:3128", "NO_PROXY=localhost", "SSL_CERT_FILE=/etc/ca.pem"},
			spec: spec,
			want: []string{"PATH=/usr/bin:/bin", "HOME=/home/u", "USER=u", "LANG=C.UTF-8", "LC_ALL=C", "TERM=dumb", "TMPDIR=/tmp/u",
				"GOPATH=/home/u/go", "CARGO_HOME=/home/u/.cargo", "VIRTUAL_ENV=/v", "HTTPS_PROXY=http://p:3128", "NO_PROXY=localhost", "SSL_CERT_FILE=/etc/ca.pem",
				"CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "the agent's own provider sign-in stays",
			base: []string{"ANTHROPIC_API_KEY=sk-ant", "ANTHROPIC_BASE_URL=https://proxy", "OPENAI_API_KEY=sk-oai", "CLAUDE_CODE_USE_BEDROCK=1",
				"AWS_ACCESS_KEY_ID=AK", "AWS_SECRET_ACCESS_KEY=s", "AWS_REGION=us-east-1", "GOOGLE_APPLICATION_CREDENTIALS=/k.json"},
			spec: spec,
			want: []string{"ANTHROPIC_API_KEY=sk-ant", "ANTHROPIC_BASE_URL=https://proxy", "OPENAI_API_KEY=sk-oai", "CLAUDE_CODE_USE_BEDROCK=1",
				"AWS_ACCESS_KEY_ID=AK", "AWS_SECRET_ACCESS_KEY=s", "AWS_REGION=us-east-1", "GOOGLE_APPLICATION_CREDENTIALS=/k.json",
				"CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "the worker's settings go",
			base: []string{"RO_SERVER=https://cp", "RO_WORKER_TOKEN=rowk_x", "RO_EXECUTION_ID=exec_old", "ROUTE=keep"},
			spec: spec,
			want: []string{"ROUTE=keep", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "the SSH agent and askpass helpers go",
			base: []string{"SSH_AUTH_SOCK=/tmp/ssh-x/agent.1", "SSH_AGENT_PID=42", "GIT_ASKPASS=/code/askpass.sh", "SSH_ASKPASS=/usr/bin/ksshaskpass",
				"VSCODE_GIT_IPC_HANDLE=/run/vscode-git.sock", "VSCODE_GIT_ASKPASS_MAIN=/code/main.js", "SSH_CONNECTION=1.2.3.4 5 6.7.8.9 22"},
			spec: spec,
			want: []string{"SSH_CONNECTION=1.2.3.4 5 6.7.8.9 22", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "git configuration from the environment goes",
			base: []string{"GIT_CONFIG_PARAMETERS='http.extraheader'='Authorization: x'", "GIT_CONFIG_COUNT=1",
				"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=store", "GIT_AUTHOR_NAME=Owner"},
			spec: spec,
			want: []string{"GIT_AUTHOR_NAME=Owner", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "forge and registry tokens go",
			base: []string{"GH_TOKEN=ghp_1", "GITHUB_TOKEN=ghp_2", "GH_ENTERPRISE_TOKEN=e", "GITHUB_ENTERPRISE_TOKEN=e", "GITLAB_TOKEN=glpat",
				"GITLAB_ACCESS_TOKEN=glpat", "GL_TOKEN=gl", "CI_JOB_TOKEN=cj", "GITEA_TOKEN=g", "BITBUCKET_TOKEN=b",
				"NPM_TOKEN=npm", "NODE_AUTH_TOKEN=npm", "CARGO_REGISTRY_TOKEN=c", "TWINE_PASSWORD=pypi", "UV_PUBLISH_TOKEN=pypi",
				"UV_PUBLISH_PASSWORD=pypi", "GEM_HOST_API_KEY=r", "POETRY_PYPI_TOKEN_PYPI=pypi", "POETRY_HTTP_BASIC_INTERNAL_PASSWORD=p",
				"GH_HOST=github.com"},
			spec: spec,
			want: []string{"GH_HOST=github.com", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "container registry credentials go",
			base: []string{`DOCKER_AUTH_CONFIG={"auths":{"registry.example.com":{"auth":"dTpw"}}}`, "DOCKER_CONFIG=/home/u/.docker"},
			spec: spec,
			want: []string{"DOCKER_CONFIG=/home/u/.docker", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "git config files, SSH commands and Kerberos tickets go",
			base: []string{"GIT_CONFIG_GLOBAL=/home/u/.gitconfig-work", "GIT_CONFIG_SYSTEM=/etc/gitconfig", "GIT_SSH_COMMAND=ssh -i ~/.ssh/deploy",
				"GIT_SSH=/usr/bin/ssh", "KRB5CCNAME=FILE:/tmp/krb5cc_1000", "GIT_EDITOR=vi"},
			spec: spec,
			want: []string{"GIT_EDITOR=vi", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "secrets and platform tokens go",
			base: []string{"VAULT_TOKEN=hvs", "CLOUDFLARE_API_TOKEN=cf", "DIGITALOCEAN_ACCESS_TOKEN=do", "HCLOUD_TOKEN=h",
				"VERCEL_TOKEN=v", "NETLIFY_AUTH_TOKEN=n", "FLY_API_TOKEN=f", "HEROKU_API_KEY=h", "HF_TOKEN=hf",
				"TF_TOKEN_app_terraform_io=tf", "VAULT_ADDR=https://vault"},
			spec: spec,
			want: []string{"VAULT_ADDR=https://vault", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "channels into the owner's programs go; Claude Code's own sign-in stays",
			base: []string{"VSCODE_IPC_HOOK_CLI=/run/user/1000/vscode-ipc.sock", "TMUX=/tmp/tmux-1000/default,123,0", "TMUX_PANE=%3",
				"CLAUDE_CODE_MESSAGING_SOCKET=/tmp/cc.sock", "CLAUDE_CODE_MESSAGING_TOKEN=t",
				"CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat", "CLAUDE_CODE_USE_VERTEX=1", "CODEX_API_KEY=sk-codex"},
			spec: spec,
			want: []string{"CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat", "CLAUDE_CODE_USE_VERTEX=1", "CODEX_API_KEY=sk-codex",
				"CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "the owner's session bus goes",
			base: []string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus", "DBUS_STARTER_ADDRESS=unix:path=/run/user/1000/bus", "XDG_RUNTIME_DIR=/run/user/1000", "XDG_CONFIG_HOME=/home/u/.config"},
			spec: spec,
			want: []string{"XDG_CONFIG_HOME=/home/u/.config", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "names match exactly and case-sensitively",
			base: []string{"MY_GH_TOKEN=keep", "GH_TOKENS=keep", "gh_token=keep", "XDG_RUNTIME_DIRX=keep", "RO=keep"},
			spec: spec,
			want: []string{"MY_GH_TOKEN=keep", "GH_TOKENS=keep", "gh_token=keep", "XDG_RUNTIME_DIRX=keep", "RO=keep", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "an inherited config pointer is replaced by the execution's",
			base: []string{"CLAUDE_CONFIG_DIR=/home/u/.claude", "CODEX_HOME=/home/u/.codex"},
			spec: spec,
			want: []string{"CODEX_HOME=/home/u/.codex", "CLAUDE_CONFIG_DIR=/ws/agent-config"},
		},
		{
			name: "the adapter's additions are kept as given",
			base: []string{"GH_TOKEN=ghp_owner", "PATH=/bin"},
			spec: AgentSpec{ConfigDirEnv: "CODEX_HOME", Env: []string{"MODE=x", "GH_TOKEN=from-the-adapter"}},
			want: []string{"PATH=/bin", "MODE=x", "GH_TOKEN=from-the-adapter", "CODEX_HOME=/ws/agent-config"},
		},
		{
			name: "no config pointer",
			base: []string{"PATH=/bin", "SSH_AUTH_SOCK=/s"},
			spec: AgentSpec{},
			want: []string{"PATH=/bin"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := agentEnv(tc.base, tc.spec, "/ws/agent-config")
			if !slices.Equal(got, tc.want) {
				t.Fatalf("agentEnv =\n  %q\nwant\n  %q", got, tc.want)
			}
		})
	}
}

// Every variable package signin takes as Claude Code's or Codex's sign-in
// from the environment (D-077), which copies nothing, reaches the agent on
// both paths: the run user's allowlist and the host's denylist.
func TestEnvSignInsReachTheAgent(t *testing.T) {
	for _, k := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
		"ANTHROPIC_BASE_URL", "ANTHROPIC_FOUNDRY_API_KEY", "ANTHROPIC_VERTEX_PROJECT_ID", "CLOUD_ML_REGION",
		"AWS_REGION", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_BEARER_TOKEN_BEDROCK",
		"OPENAI_API_KEY", "CODEX_API_KEY",
	} {
		if !inherited(k) {
			t.Errorf("the run user's agent does not inherit %s", k)
		}
		if withheld(k) {
			t.Errorf("a host agent does not inherit %s", k)
		}
	}
}
