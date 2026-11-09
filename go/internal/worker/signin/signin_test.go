package signin_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/signin"
)

// Every test runs on fixture homes in temporary folders, with its own
// environment and clock: never the real ~/.claude or ~/.codex.

var now = time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

const run = time.Hour

// Secrets the fixtures hold that a run must never get, and that no error
// may carry.
const (
	claudeAccess  = "sk-ant-oat01-ACCESS-fixture"
	claudeRefresh = "sk-ant-ort01-REFRESH-fixture"
	mcpSecret     = "mcp-oauth-SECRET-fixture"
	codexRefresh  = "codex-REFRESH-fixture"
	codexOther    = "codex-OTHER-fixture"
	setupToken    = "sk-ant-oat01-SETUP-fixture"
)

// fixture is a worker: its environment, home and state directory.
type fixture struct {
	t     *testing.T
	env   map[string]string
	home  string
	state string
}

func newFixture(t *testing.T) *fixture {
	return &fixture{t: t, env: map[string]string{}, home: t.TempDir(), state: t.TempDir()}
}

func (f *fixture) sources() signin.Sources {
	return signin.Sources{
		StateDir: f.state,
		Getenv:   func(k string) string { return f.env[k] },
		HomeDir:  func() (string, error) { return f.home, nil },
		Now:      func() time.Time { return now },
	}
}

func (f *fixture) write(path string, data []byte) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// claudeCredentials is a .credentials.json as Claude Code keeps it.
func claudeCredentials(expires time.Time) []byte {
	return fmt.Appendf(nil, `{
  "claudeAiOauth": {
    "accessToken": %q,
    "refreshToken": %q,
    "expiresAt": %d,
    "refreshTokenExpiresAt": %d,
    "scopes": ["user:inference", "user:profile"],
    "subscriptionType": "max"
  },
  "mcpOAuth": {"gitkraken|abc": {"accessToken": %q, "refreshToken": %q}},
  "organizationUuid": "org-fixture"
}`, claudeAccess, claudeRefresh, expires.UnixMilli(), expires.Add(30*24*time.Hour).UnixMilli(), mcpSecret, mcpSecret)
}

// jwt is an unsigned JWT with claims.
func jwt(claims string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(claims)) + ".c2ln"
}

func codexAccess(exp time.Time) string {
	return jwt(fmt.Sprintf(`{"exp":%d,"sub":"user-fixture"}`, exp.Unix()))
}

// codexAuth is an auth.json as Codex keeps it.
func codexAuth(exp time.Time) []byte {
	return fmt.Appendf(nil, `{
  "auth_mode": "chatgpt",
  "OPENAI_API_KEY": null,
  "tokens": {
    "id_token": %q,
    "access_token": %q,
    "refresh_token": %q,
    "account_id": "acct-fixture",
    "other_secret": %q
  },
  "last_refresh": "2026-11-08T10:00:00Z",
  "agent_identity": %q
}`, jwt(`{"email":"owner@example.invalid"}`), codexAccess(exp), codexRefresh, codexOther, codexOther)
}

func (f *fixture) claudeCopy(expires time.Time) {
	f.write(filepath.Join(f.home, ".claude", ".credentials.json"), claudeCredentials(expires))
}

func (f *fixture) codexCopy(exp time.Time) {
	f.write(filepath.Join(f.home, ".codex", "auth.json"), codexAuth(exp))
}

// noSecrets fails if s holds any fixture secret.
func noSecrets(t *testing.T, what, s string) {
	t.Helper()
	for _, secret := range []string{claudeAccess, claudeRefresh, mcpSecret, codexRefresh, codexOther, setupToken, "eyJ"} {
		if strings.Contains(s, secret) {
			t.Fatalf("%s holds a secret (%s…): %s", what, secret[:6], s)
		}
	}
}

// refused checks a refusal names the agent and holds no secret, and
// returns its detail.
func refused(t *testing.T, err error, agent string) string {
	t.Helper()
	if err == nil {
		t.Fatal("not refused")
	}
	var rf *executor.RefusalError
	if errors.As(err, &rf) {
		t.Fatalf("refused as %s: the executor gives a sign-in error its own reason", rf.Reason)
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, agent+": ") {
		t.Fatalf("refusal does not name %s: %s", agent, msg)
	}
	noSecrets(t, "the refusal", msg)
	if strings.Contains(msg, os.TempDir()) {
		t.Fatalf("the refusal names a path: %s", msg)
	}
	return msg
}

func TestClaudeSourcesInOrder(t *testing.T) {
	later := now.Add(10 * time.Hour)
	for _, tc := range []struct {
		name   string
		setup  func(*fixture)
		source string
		env    []string
		files  []string
	}{
		{"api key", func(f *fixture) { f.env["ANTHROPIC_API_KEY"] = "sk-ant-api"; f.store(); f.claudeCopy(later) }, signin.SourceEnv, nil, nil},
		{"oauth token", func(f *fixture) { f.env["CLAUDE_CODE_OAUTH_TOKEN"] = "x"; f.store(); f.claudeCopy(later) }, signin.SourceEnv, nil, nil},
		{"setup-token", func(f *fixture) { f.store(); f.claudeCopy(later) }, signin.SourceSetupToken, []string{"CLAUDE_CODE_OAUTH_TOKEN=" + setupToken}, nil},
		{"copy", func(f *fixture) { f.claudeCopy(later) }, signin.SourceCopy, nil, []string{".credentials.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f)
			s, err := f.sources().SignIn(signin.ClaudeCode, run)
			if err != nil {
				t.Fatal(err)
			}
			if s.Source != tc.source || !slices.Equal(s.Env, tc.env) || !slices.Equal(names(s.Files), tc.files) {
				t.Fatalf("got source %q env %d files %v, want %q %d %v", s.Source, len(s.Env), names(s.Files), tc.source, len(tc.env), tc.files)
			}
		})
	}
}

func (f *fixture) store() {
	f.t.Helper()
	if err := signin.StoreSetupToken(f.state, setupToken); err != nil {
		f.t.Fatal(err)
	}
}

func names(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestNoSignInRefuses(t *testing.T) {
	f := newFixture(t)
	_, err := f.sources().SignIn(signin.ClaudeCode, run)
	if msg := refused(t, err, signin.ClaudeCode); !strings.Contains(msg, "claude setup-token") || !strings.Contains(msg, "ro-worker sign-in claude-code") {
		t.Fatalf("no fix: %s", msg)
	}
	_, err = f.sources().SignIn(signin.Codex, run)
	if msg := refused(t, err, signin.Codex); !strings.Contains(msg, "OPENAI_API_KEY") {
		t.Fatalf("no fix: %s", msg)
	}
	// An empty variable is no sign-in.
	f.env["ANTHROPIC_API_KEY"], f.env["OPENAI_API_KEY"] = "", ""
	if _, err := f.sources().SignIn(signin.ClaudeCode, run); err == nil {
		t.Fatal("an empty ANTHROPIC_API_KEY counted")
	}
	if _, err := f.sources().SignIn(signin.Codex, run); err == nil {
		t.Fatal("an empty OPENAI_API_KEY counted")
	}
}

// The mock and any agent but Claude Code and Codex need nothing.
func TestOtherAgentsNeedNothing(t *testing.T) {
	f := newFixture(t)
	for _, a := range []string{"mock", "opencode", ""} {
		s, err := f.sources().SignIn(a, run)
		if err != nil || s.Source != "" || s.Env != nil || s.Files != nil {
			t.Fatalf("%q: %+v, %v", a, s, err)
		}
	}
}

// The agent types are the adapter registry's supervised ones.
func TestAgentNamesAreTheAdapters(t *testing.T) {
	for _, name := range []string{signin.ClaudeCode, signin.Codex} {
		a, err := agents.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := a.(agents.ACPAdapter); !ok {
			t.Fatalf("%s does not run supervised", name)
		}
	}
}

func TestClaudeCopyIsCutDown(t *testing.T) {
	f := newFixture(t)
	expires := now.Add(3 * time.Hour)
	f.claudeCopy(expires)
	s, err := f.sources().SignIn(signin.ClaudeCode, run)
	if err != nil {
		t.Fatal(err)
	}
	b := s.Files[".credentials.json"]
	for _, gone := range []string{claudeRefresh, mcpSecret, "refreshToken", "refreshTokenExpiresAt", "mcpOAuth", "organizationUuid"} {
		if strings.Contains(string(b), gone) {
			t.Fatalf("the copy holds %s: %s", gone, b)
		}
	}
	var got map[string]map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("the copy has keys other than claudeAiOauth: %s", b)
	}
	o := got["claudeAiOauth"]
	if o["accessToken"] != claudeAccess || o["expiresAt"] != float64(expires.UnixMilli()) || o["subscriptionType"] != "max" || o["scopes"] == nil {
		t.Fatalf("the copy lost what the CLI needs: %s", b)
	}
	if len(o) != 4 {
		t.Fatalf("claudeAiOauth = %v", o)
	}
}

func TestClaudeConfigDirIsTheVariables(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(t.TempDir(), "claude-config")
	f.env["CLAUDE_CONFIG_DIR"] = dir
	f.claudeCopy(now.Add(10 * time.Hour)) // in ~/.claude: not read
	if _, err := f.sources().SignIn(signin.ClaudeCode, run); err == nil {
		t.Fatal("read ~/.claude although CLAUDE_CONFIG_DIR is set")
	}
	f.write(filepath.Join(dir, ".credentials.json"), claudeCredentials(now.Add(10*time.Hour)))
	if s, err := f.sources().SignIn(signin.ClaudeCode, run); err != nil || s.Source != signin.SourceCopy {
		t.Fatalf("%+v, %v", s.Source, err)
	}
}

func TestCodexSourcesInOrder(t *testing.T) {
	for _, k := range []string{"OPENAI_API_KEY", "CODEX_API_KEY"} {
		f := newFixture(t)
		f.env[k] = "sk-key"
		f.codexCopy(now.Add(240 * time.Hour))
		s, err := f.sources().SignIn(signin.Codex, run)
		if err != nil || s.Source != signin.SourceEnv || s.Env != nil || s.Files != nil {
			t.Fatalf("%s: %+v, %v", k, s, err)
		}
	}
	f := newFixture(t)
	f.store() // Claude's: Codex has no setup-token
	f.codexCopy(now.Add(240 * time.Hour))
	s, err := f.sources().SignIn(signin.Codex, run)
	if err != nil || s.Source != signin.SourceCopy || s.Env != nil || !slices.Equal(names(s.Files), []string{"auth.json"}) {
		t.Fatalf("copy: %+v, %v", s.Source, err)
	}
	// CODEX_HOME names the folder.
	f = newFixture(t)
	dir := filepath.Join(t.TempDir(), "codex-home")
	f.env["CODEX_HOME"] = dir
	f.codexCopy(now.Add(240 * time.Hour))
	if _, err := f.sources().SignIn(signin.Codex, run); err == nil {
		t.Fatal("read ~/.codex although CODEX_HOME is set")
	}
	f.write(filepath.Join(dir, "auth.json"), codexAuth(now.Add(240*time.Hour)))
	if s, err := f.sources().SignIn(signin.Codex, run); err != nil || s.Source != signin.SourceCopy {
		t.Fatalf("CODEX_HOME: %v, %v", s.Source, err)
	}
}

func TestCodexCopyIsCutDown(t *testing.T) {
	f := newFixture(t)
	exp := now.Add(240 * time.Hour)
	f.codexCopy(exp)
	s, err := f.sources().SignIn(signin.Codex, run)
	if err != nil {
		t.Fatal(err)
	}
	b := s.Files["auth.json"]
	for _, gone := range []string{codexRefresh, codexOther, "agent_identity", "other_secret", "OPENAI_API_KEY"} {
		if strings.Contains(string(b), gone) {
			t.Fatalf("the copy holds %s: %s", gone, b)
		}
	}
	var got struct {
		AuthMode    string                     `json:"auth_mode"`
		LastRefresh string                     `json:"last_refresh"`
		Tokens      map[string]json.RawMessage `json:"tokens"`
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(b, &got) != nil || json.Unmarshal(b, &keys) != nil {
		t.Fatalf("not JSON: %s", b)
	}
	if len(keys) != 3 || got.AuthMode != "chatgpt" || got.LastRefresh != "2026-11-08T10:00:00Z" {
		t.Fatalf("the copy = %s", b)
	}
	// Present and empty: Codex reads a file without it as signed out.
	if r, ok := got.Tokens["refresh_token"]; !ok || string(r) != `""` {
		t.Fatalf("refresh_token = %s (present %v), want \"\"", r, ok)
	}
	if string(got.Tokens["access_token"]) != fmt.Sprintf("%q", codexAccess(exp)) || string(got.Tokens["account_id"]) != `"acct-fixture"` || got.Tokens["id_token"] == nil || len(got.Tokens) != 4 {
		t.Fatalf("tokens = %v", got.Tokens)
	}
}

func TestCodexKeepsAnAPIKeyOnlyIfSet(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.home, ".codex", "auth.json"), []byte(`{"OPENAI_API_KEY":"sk-file-key","auth_mode":"apikey"}`))
	s, err := f.sources().SignIn(signin.Codex, run)
	if err != nil || s.Source != signin.SourceCopy {
		t.Fatalf("%v, %v", s.Source, err)
	}
	if got := string(s.Files["auth.json"]); got != `{"OPENAI_API_KEY":"sk-file-key","auth_mode":"apikey"}` {
		t.Fatalf("the copy = %s", got)
	}
	// An empty key and no tokens: nothing to sign in with.
	f.write(filepath.Join(f.home, ".codex", "auth.json"), []byte(`{"OPENAI_API_KEY":"","tokens":null}`))
	_, err = f.sources().SignIn(signin.Codex, run)
	refused(t, err, signin.Codex)
}

// A copy's access token must expire after the run's limit plus 5 minutes.
func TestCopyMustOutliveTheRun(t *testing.T) {
	edge := now.Add(run + signin.Margin)
	for _, tc := range []struct {
		name    string
		expires time.Time
		ok      bool
	}{
		{"at the edge", edge, false},
		{"just before", edge.Add(-time.Second), false},
		{"expired", now.Add(-time.Hour), false},
		{"just after", edge.Add(time.Second), true},
	} {
		t.Run("claude "+tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.claudeCopy(tc.expires)
			_, err := f.sources().SignIn(signin.ClaudeCode, run)
			check(t, err, tc.ok, signin.ClaudeCode, tc.expires, "claude setup-token")
		})
		t.Run("codex "+tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.codexCopy(tc.expires)
			_, err := f.sources().SignIn(signin.Codex, run)
			check(t, err, tc.ok, signin.Codex, tc.expires, "open Codex once")
		})
	}
	// Claude's expiresAt is in milliseconds: one past the edge is enough.
	f := newFixture(t)
	f.claudeCopy(edge.Add(time.Millisecond))
	if _, err := f.sources().SignIn(signin.ClaudeCode, run); err != nil {
		t.Fatalf("a millisecond past the edge: %v", err)
	}
	// A longer run needs a longer-lived copy.
	if _, err := f.sources().SignIn(signin.ClaudeCode, run+time.Second); err == nil {
		t.Fatal("a run a second longer was not refused")
	}
}

func check(t *testing.T, err error, ok bool, agent string, expires time.Time, fix string) {
	t.Helper()
	if ok {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	msg := refused(t, err, agent)
	if !strings.Contains(msg, expires.UTC().Format(time.RFC3339)) || !strings.Contains(msg, fix) {
		t.Fatalf("the refusal lacks when or the fix: %s", msg)
	}
}

// Env and setup-token sign-ins are not checked: their expiry is not known.
func TestEnvAndSetupTokenAreNotChecked(t *testing.T) {
	f := newFixture(t)
	f.claudeCopy(now.Add(-time.Hour))
	f.codexCopy(now.Add(-time.Hour))
	f.env["OPENAI_API_KEY"] = "sk-key"
	f.store()
	if s, err := f.sources().SignIn(signin.ClaudeCode, 100*time.Hour); err != nil || s.Source != signin.SourceSetupToken {
		t.Fatalf("setup-token: %v, %v", s.Source, err)
	}
	if s, err := f.sources().SignIn(signin.Codex, 100*time.Hour); err != nil || s.Source != signin.SourceEnv {
		t.Fatalf("env: %v, %v", s.Source, err)
	}
}

func TestMalformedCopiesAreRefused(t *testing.T) {
	later := now.Add(10 * time.Hour).UnixMilli()
	claude := map[string]string{
		"not json":           `{"claudeAiOauth": {"accessToken": "` + claudeAccess + `"`,
		"not an object":      `["` + claudeAccess + `"]`,
		"no claudeAiOauth":   `{"mcpOAuth": {"x": {"accessToken": "` + mcpSecret + `"}}}`,
		"null claudeAiOauth": `{"claudeAiOauth": null}`,
		"oauth not object":   `{"claudeAiOauth": "` + claudeAccess + `"}`,
		"no access token":    fmt.Sprintf(`{"claudeAiOauth": {"refreshToken": %q, "expiresAt": %d}}`, claudeRefresh, later),
		"empty access token": fmt.Sprintf(`{"claudeAiOauth": {"accessToken": "", "expiresAt": %d}}`, later),
		"no expiresAt":       `{"claudeAiOauth": {"accessToken": "` + claudeAccess + `"}}`,
		"string expiresAt":   `{"claudeAiOauth": {"accessToken": "` + claudeAccess + `", "expiresAt": "soon"}}`,
		"empty file":         ``,
	}
	for name, body := range claude {
		t.Run("claude "+name, func(t *testing.T) {
			f := newFixture(t)
			f.write(filepath.Join(f.home, ".claude", ".credentials.json"), []byte(body))
			_, err := f.sources().SignIn(signin.ClaudeCode, run)
			refused(t, err, signin.ClaudeCode)
		})
	}
	codex := map[string]string{
		"not json":          `{"tokens": {"access_token": "` + codexOther,
		"tokens not object": `{"tokens": "` + codexOther + `"}`,
		"no access token":   `{"tokens": {"refresh_token": "` + codexRefresh + `"}}`,
		"not a jwt":         `{"tokens": {"access_token": "` + codexOther + `"}}`,
		"bad base64":        `{"tokens": {"access_token": "a.!!!.c"}}`,
		"claims not json":   `{"tokens": {"access_token": "a.` + base64.RawURLEncoding.EncodeToString([]byte(codexOther)) + `.c"}}`,
		"no exp":            `{"tokens": {"access_token": "` + jwt(`{"sub":"x"}`) + `"}}`,
		"nothing":           `{"auth_mode": "chatgpt"}`,
	}
	for name, body := range codex {
		t.Run("codex "+name, func(t *testing.T) {
			f := newFixture(t)
			f.write(filepath.Join(f.home, ".codex", "auth.json"), []byte(body))
			_, err := f.sources().SignIn(signin.Codex, run)
			refused(t, err, signin.Codex)
		})
	}
}

func TestUnreadableCopyIsRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	f := newFixture(t)
	f.claudeCopy(now.Add(10 * time.Hour))
	path := filepath.Join(f.home, ".claude", ".credentials.json")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	_, err := f.sources().SignIn(signin.ClaudeCode, run)
	if msg := refused(t, err, signin.ClaudeCode); !strings.Contains(msg, "permission denied") {
		t.Fatalf("refusal = %s", msg)
	}
}

func TestNoHomeIsRefused(t *testing.T) {
	f := newFixture(t)
	s := f.sources()
	s.HomeDir = func() (string, error) { return "", errors.New("$HOME is not defined") }
	for _, a := range []string{signin.ClaudeCode, signin.Codex} {
		_, err := s.SignIn(a, run)
		refused(t, err, a)
	}
}
