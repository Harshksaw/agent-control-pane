package signin_test

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/signin"
)

// Claude's copy keeps only the keys its CLI needs, whatever else the file
// holds under claudeAiOauth: an unknown key, or a nested object with a
// refresh token in it, never reaches a run.
func TestClaudeCopyIsAnAllowlist(t *testing.T) {
	f := newFixture(t)
	expires := now.Add(10 * time.Hour)
	f.write(filepath.Join(f.home, ".claude", ".credentials.json"), fmt.Appendf(nil, `{
  "claudeAiOauth": {
    "accessToken": %q,
    "refreshToken": %q,
    "expiresAt": %d,
    "scopes": ["user:inference"],
    "subscriptionType": "max",
    "rateLimitTier": "default_claude_max_20x",
    "futureSecret": %q,
    "nested": {"refreshToken": %q, "deeper": {"refreshToken": %q}}
  }
}`, claudeAccess, claudeRefresh, expires.UnixMilli(), mcpSecret, claudeRefresh, claudeRefresh))
	s, err := f.sources().SignIn(signin.ClaudeCode, run)
	if err != nil {
		t.Fatal(err)
	}
	b := s.Files[".credentials.json"]
	noSecrets(t, "the copy (but its access token)", strings.ReplaceAll(string(b), claudeAccess, ""))
	for _, gone := range []string{"futureSecret", "nested", "refreshToken"} {
		if strings.Contains(string(b), gone) {
			t.Fatalf("the copy holds %s: %s", gone, b)
		}
	}
	var got map[string]map[string]json.RawMessage
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range got["claudeAiOauth"] {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"accessToken", "expiresAt", "rateLimitTier", "scopes", "subscriptionType"}; !slices.Equal(keys, want) {
		t.Fatalf("claudeAiOauth keys = %v, want %v", keys, want)
	}
}

// A run's limit near the largest duration never wraps the expiry check
// around: an expired copy is refused, not accepted.
func TestHugeLimitDoesNotOverflowTheExpiryCheck(t *testing.T) {
	for _, d := range []time.Duration{math.MaxInt64, math.MaxInt64 - signin.Margin + 1, math.MaxInt64 - time.Second} {
		f := newFixture(t)
		f.claudeCopy(now.Add(-time.Hour))
		f.codexCopy(now.Add(-time.Hour))
		if _, err := f.sources().SignIn(signin.ClaudeCode, d); err == nil {
			t.Fatalf("claude: an expired copy was taken for a run of %d ns", d)
		}
		if _, err := f.sources().SignIn(signin.Codex, d); err == nil {
			t.Fatalf("codex: an expired copy was taken for a run of %d ns", d)
		}
	}
}

// The margin covers the run's setup before its wall clock starts and the
// CLI treating a token as expired a few minutes early: a copy that has 10
// minutes to spare past the limit is not enough.
func TestMarginIsFifteenMinutes(t *testing.T) {
	if signin.Margin != 15*time.Minute {
		t.Fatalf("Margin = %s, want 15m", signin.Margin)
	}
	f := newFixture(t)
	f.claudeCopy(now.Add(run + 10*time.Minute))
	if _, err := f.sources().SignIn(signin.ClaudeCode, run); err == nil {
		t.Fatal("a copy with 10 minutes past the run's limit was taken")
	}
}

// Claude Code on Bedrock, Vertex or Foundry, or through a gateway with
// ANTHROPIC_AUTH_TOKEN, signs in from the environment: nothing is copied.
func TestClaudeCloudProvidersAndGatewaysAreEnvSignIns(t *testing.T) {
	for k, v := range map[string]string{
		"CLAUDE_CODE_USE_BEDROCK": "1",
		"CLAUDE_CODE_USE_VERTEX":  "true",
		"CLAUDE_CODE_USE_FOUNDRY": "YES",
		"ANTHROPIC_AUTH_TOKEN":    "gateway-token",
	} {
		f := newFixture(t)
		f.env[k] = v
		f.store()
		s, err := f.sources().SignIn(signin.ClaudeCode, run)
		if err != nil || s.Source != signin.SourceEnv || s.Env != nil || s.Files != nil {
			t.Fatalf("%s=%s: %+v, %v", k, v, s.Source, err)
		}
	}
	// A provider switch that is off is no sign-in.
	for _, v := range []string{"", "0", "false", "no", "off"} {
		f := newFixture(t)
		f.env["CLAUDE_CODE_USE_BEDROCK"] = v
		if _, err := f.sources().SignIn(signin.ClaudeCode, run); err == nil {
			t.Fatalf("CLAUDE_CODE_USE_BEDROCK=%q counted as a sign-in", v)
		}
	}
}

// Codex signed in with an API key (auth_mode apikey) gets the key alone:
// any tokens the file still holds are dropped, and their expiry is not
// checked.
func TestCodexAPIKeyModeCopiesTheKeyAlone(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.home, ".codex", "auth.json"), fmt.Appendf(nil,
		`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-file-key","last_refresh":"2026-11-08T10:00:00Z","tokens":{"access_token":%q,"refresh_token":%q}}`,
		codexAccess(now.Add(-time.Hour)), codexRefresh))
	s, err := f.sources().SignIn(signin.Codex, run)
	if err != nil || s.Source != signin.SourceCopy {
		t.Fatalf("%v, %v", s.Source, err)
	}
	if got := string(s.Files["auth.json"]); got != `{"OPENAI_API_KEY":"sk-file-key","auth_mode":"apikey"}` {
		t.Fatalf("the copy = %s", got)
	}
	// apikey with no key is nothing to sign in with.
	f.write(filepath.Join(f.home, ".codex", "auth.json"), fmt.Appendf(nil,
		`{"auth_mode":"apikey","OPENAI_API_KEY":"","tokens":{"access_token":%q}}`, codexAccess(now.Add(240*time.Hour))))
	_, err = f.sources().SignIn(signin.Codex, run)
	refused(t, err, signin.Codex)
}

// auth_mode, when there, is a string.
func TestCodexAuthModeIsAString(t *testing.T) {
	for _, mode := range []string{`5`, `{"x":1}`, `["apikey"]`, `true`} {
		f := newFixture(t)
		f.write(filepath.Join(f.home, ".codex", "auth.json"), fmt.Appendf(nil,
			`{"auth_mode":%s,"tokens":{"access_token":%q}}`, mode, codexAccess(now.Add(240*time.Hour))))
		_, err := f.sources().SignIn(signin.Codex, run)
		if msg := refused(t, err, signin.Codex); !strings.Contains(msg, "auth_mode") {
			t.Fatalf("auth_mode %s: %s", mode, msg)
		}
	}
}
