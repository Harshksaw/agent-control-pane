//go:build unix

package executor_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor/acptest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git/gittest"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/signin"
)

// A run's sign-in (D-077), through the executor: found when the dispatch is
// checked, refused before anything starts, and handed to the agent as
// variables and files in its config directory. The sources read fixture
// homes, never the real ~/.claude or ~/.codex.

const fixtureSetupToken = "sk-ant-oat01-SETUP-executor-fixture"

// noProviderEnv takes the test process's own provider sign-in out of its
// environment, which the run user's allowlist passes on: the agent's
// environment is written into the run's branch.
func noProviderEnv(t *testing.T) {
	for _, k := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CONFIG_DIR", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_HOME"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
}

// realAgentAsMock resolves claude-code and codex as the adapter registry
// does (their variables, config directory variable and _meta), but runs the
// mock agent from this test binary.
func realAgentAsMock(t *testing.T) executor.AgentResolver {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return func(d executor.Dispatch) (executor.AgentSpec, error) {
		s, err := executor.AdapterAgents(d)
		if err != nil {
			return s, err
		}
		s.Path, s.Args = self, nil
		s.Env = append(slices.Clip(s.Env), acptest.AgentEnv+"=1", "GORACE=atexit_sleep_ms=0")
		s.Mode = "default"
		return s, nil
	}
}

// signInHarness is a run-user harness whose real agents run as the mock,
// with sign-in sources on a fixture home. It returns the sources' home.
func signInHarness(t *testing.T) (*harness, string, string) {
	t.Helper()
	noProviderEnv(t)
	ru, calls := fakeSudo(t)
	home := t.TempDir()
	h := newHarness(t, withRunUser(ru))
	h.cfg.Agents = realAgentAsMock(t)
	h.cfg.Credentials = signin.Sources{
		StateDir: h.cfg.StateDir,
		Getenv:   func(string) string { return "" },
		HomeDir:  func() (string, error) { return home, nil },
		Now:      time.Now,
	}
	h.restart()
	return h, home, calls
}

func writeClaudeCopy(t *testing.T, home string, expires time.Time) {
	t.Helper()
	dir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"sk-ant-oat01-ACCESS","refreshToken":"sk-ant-ort01-REFRESH","expiresAt":%d},"mcpOAuth":{"x":{"accessToken":"MCP"}}}`, expires.UnixMilli())
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// nothingStarted checks a refused dispatch left nothing behind: no record,
// no run folder or worktree, no branch, and no call as the run user.
func nothingStarted(t *testing.T, h *harness, d executor.Dispatch, calls string) {
	t.Helper()
	if _, err := h.ex.Record(d.ExecutionID); err == nil {
		t.Fatal("a refused dispatch has a record")
	}
	for _, dir := range []string{h.cfg.RunUser.RunsDir, h.cfg.WorkspaceRoot, filepath.Join(h.cfg.StateDir, "executions")} {
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("%s holds %d entries", dir, len(entries))
		}
	}
	if b := gittest.Run(t, h.repo, "branch", "--list", git.BranchName(d.ExecutionID)); b != "" {
		t.Fatalf("the run's branch was made: %q", b)
	}
	if _, err := os.Stat(calls); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("something ran as the run user: %v", err)
	}
}

func TestDispatchWithoutASignInIsRefusedBeforeAnythingStarts(t *testing.T) {
	for _, agent := range []string{signin.ClaudeCode, signin.Codex} {
		t.Run(agent, func(t *testing.T) {
			h, _, calls := signInHarness(t)
			d := h.runUserDispatch("scenario:commit file=work.txt")
			d.AgentType = agent
			r := h.ex.Dispatch(d)
			if r.State != "" || r.Reason != executor.RefusedSignIn || !strings.HasPrefix(r.Refused, agent+": no sign-in") {
				t.Fatalf("reply = %+v", r)
			}
			nothingStarted(t, h, d, calls)
		})
	}
}

func TestDispatchWithAShortLivedCopyIsRefusedBeforeAnythingStarts(t *testing.T) {
	h, home, calls := signInHarness(t)
	expires := time.Now().Add(30 * time.Minute)
	writeClaudeCopy(t, home, expires)
	d := h.runUserDispatch("scenario:commit file=work.txt")
	d.AgentType = signin.ClaudeCode
	d.Limits.Duration = time.Hour
	r := h.ex.Dispatch(d)
	if r.State != "" || r.Reason != executor.RefusedSignIn {
		t.Fatalf("reply = %+v", r)
	}
	for _, want := range []string{"claude-code: ", expires.UTC().Format(time.RFC3339), "claude setup-token", "ro-worker sign-in claude-code"} {
		if !strings.Contains(r.Refused, want) {
			t.Fatalf("refusal lacks %q: %s", want, r.Refused)
		}
	}
	if strings.Contains(r.Refused, "sk-ant") || strings.Contains(r.Refused, home) {
		t.Fatalf("refusal holds a token or a path: %s", r.Refused)
	}
	nothingStarted(t, h, d, calls)
	// The same run, shorter, outlives the copy, and is accepted.
	d.Limits.Duration = 10 * time.Minute
	if r := h.ex.Dispatch(d); r.State != executor.StateAccepted {
		t.Fatalf("reply = %+v", r)
	}
	h.wait(d.ExecutionID)
}

// sawEnv reads the agent's environment from what the commit scenario
// wrote.
func sawEnv(lines []string) map[string]string {
	env := map[string]string{}
	for _, l := range lines {
		if kv, ok := strings.CutPrefix(l, "env "); ok {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
	}
	return env
}

// A stored setup-token reaches Claude's environment, with no file, and
// Claude's claude.ai connectors are off.
func TestSetupTokenReachesTheAgentsEnvironment(t *testing.T) {
	h, home, _ := signInHarness(t)
	writeClaudeCopy(t, home, time.Now().Add(10*time.Hour)) // not used: the setup-token comes first
	if err := signin.StoreSetupToken(h.cfg.StateDir, fixtureSetupToken); err != nil {
		t.Fatal(err)
	}
	d := h.runUserDispatch("")
	d.AgentType = signin.ClaudeCode
	creds := filepath.Join(h.cfg.RunUser.RunsDir, d.ExecutionID, "agent-config", ".credentials.json")
	d.Task = "scenario:commit file=work.txt stat=" + creds
	rec := h.runAs(d)
	if rec.End.Outcome != executor.OutcomeSucceeded {
		t.Fatalf("end = %+v", rec.End)
	}
	saw := agentSaw(t, h.repo, rec.End.Branch, "work.txt")
	env := sawEnv(saw)
	for k, want := range map[string]string{
		"CLAUDE_CODE_OAUTH_TOKEN":     fixtureSetupToken,
		"ENABLE_CLAUDEAI_MCP_SERVERS": "false",
		"CLAUDE_CONFIG_DIR":           filepath.Join(h.cfg.RunUser.RunsDir, d.ExecutionID, "agent-config"),
	} {
		if env[k] != want {
			t.Errorf("agent's %s = %q, want %q", k, env[k], want)
		}
	}
	if !slices.Contains(saw, "stat "+creds+" missing") {
		t.Fatalf("a setup-token run has a credentials file: %q", saw)
	}
}

// A copy lands in the run user's config directory, 0640 for the run's
// group, cut down.
func TestCopyIsInTheRunUsersConfigDirectory(t *testing.T) {
	h, home, _ := signInHarness(t)
	writeClaudeCopy(t, home, time.Now().Add(10*time.Hour))
	d := h.runUserDispatch("")
	d.AgentType = signin.ClaudeCode
	cfg := filepath.Join(h.cfg.RunUser.RunsDir, d.ExecutionID, "agent-config")
	creds := filepath.Join(cfg, ".credentials.json")
	d.Task = "scenario:commit file=work.txt probe=" + creds + " stat=" + creds
	rec := h.runAs(d)
	saw := agentSaw(t, h.repo, rec.End.Branch, "work.txt")
	if !slices.Contains(saw, "read "+creds+" ok") || !slices.Contains(saw, "stat "+creds+" 0640") {
		t.Fatalf("the agent saw %q", saw)
	}
	env := sawEnv(saw)
	if _, ok := env["CLAUDE_CODE_OAUTH_TOKEN"]; ok || env["ENABLE_CLAUDEAI_MCP_SERVERS"] != "false" {
		t.Fatalf("agent's env: %v", env)
	}
	gone(t, cfg)
}

// staticSignIn gives every dispatch the same sign-in.
type staticSignIn executor.SignIn

func (s staticSignIn) SignIn(string, time.Duration) (executor.SignIn, error) {
	return executor.SignIn(s), nil
}

// Under host isolation a sign-in's file is the worker user's alone, and is
// deleted with the config directory.
func TestHostSignInFilesAreTheWorkersOnly(t *testing.T) {
	h := newHarness(t)
	h.cfg.Credentials = staticSignIn{Source: "copy", Env: []string{"FIXTURE_SIGN_IN=1"}, Files: map[string][]byte{"auth.json": []byte("{}")}}
	h.restart()
	d := h.dispatch("")
	cfg := filepath.Join(h.cfg.WorkspaceRoot, d.ExecutionID, "agent-config")
	file := filepath.Join(cfg, "auth.json")
	d.Task = "scenario:commit file=work.txt stat=" + file
	if r := h.ex.Dispatch(d); r.State != executor.StateAccepted {
		t.Fatalf("reply = %+v", r)
	}
	rec := h.wait(d.ExecutionID)
	saw := agentSaw(t, h.repo, rec.End.Branch, "work.txt")
	if !slices.Contains(saw, "stat "+file+" 0600") || sawEnv(saw)["FIXTURE_SIGN_IN"] != "1" {
		t.Fatalf("the agent saw %q", saw)
	}
	gone(t, cfg)
}

// A sign-in naming a file outside the config directory refuses the
// dispatch.
func TestSignInFileOutsideTheConfigDirectoryIsRefused(t *testing.T) {
	h := newHarness(t)
	for _, name := range []string{"../escape", "a/b", "..", ""} {
		h.cfg.Credentials = staticSignIn{Files: map[string][]byte{name: nil}}
		h.restart()
		d := h.dispatch("scenario:reply")
		if r := h.ex.Dispatch(d); r.State != "" || r.Reason != executor.RefusedSignIn {
			t.Fatalf("%q: reply = %+v", name, r)
		}
	}
}

// refusingSignIn refuses with err.
type refusingSignIn struct{ err error }

func (r refusingSignIn) SignIn(string, time.Duration) (executor.SignIn, error) {
	return executor.SignIn{}, r.err
}

// Any error refuses as sign_in_unavailable, unless it is a refusal of its
// own.
func TestSignInErrorsRefuse(t *testing.T) {
	h := newHarness(t)
	for _, tc := range []struct {
		err  error
		want executor.RefusalReason
	}{
		{errors.New("mock: none"), executor.RefusedSignIn},
		{&executor.RefusalError{Reason: executor.RefusedInvalid, Err: errors.New("bad")}, executor.RefusedInvalid},
	} {
		h.cfg.Credentials = refusingSignIn{tc.err}
		h.restart()
		d := h.dispatch("scenario:reply")
		if r := h.ex.Dispatch(d); r.State != "" || r.Reason != tc.want || r.Refused != tc.err.Error() {
			t.Fatalf("%v: reply = %+v", tc.err, r)
		}
	}
}
