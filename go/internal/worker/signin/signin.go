// Package signin finds the sign-in a supervised run's agent runs on
// (design §8, D-077), as the executor's Credentials.
//
// Per agent, the first source found wins:
//
//   - Claude Code: ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN (a gateway's)
//     or CLAUDE_CODE_OAUTH_TOKEN in the worker's environment, or
//     CLAUDE_CODE_USE_BEDROCK, CLAUDE_CODE_USE_VERTEX or
//     CLAUDE_CODE_USE_FOUNDRY switched on (the cloud's own credentials),
//     which the run inherits as they are (D-045, D-049), so nothing is
//     added (source env); else a long-lived token
//     from `claude setup-token`, stored with `ro-worker sign-in
//     claude-code` in the worker's state directory and given to the run as
//     CLAUDE_CODE_OAUTH_TOKEN, with no file (setup_token); else a cut-down
//     copy of the worker user's own .credentials.json: claudeAiOauth alone,
//     and of it only the keys the CLI needs, never its refresh token
//     (copy).
//   - Codex: OPENAI_API_KEY or CODEX_API_KEY in the worker's environment
//     (env); else a cut-down copy of the worker user's own auth.json: its
//     API key alone if it signs in with one (auth_mode apikey), else its
//     tokens with the refresh token present but empty (copy).
//
// A copy can never refresh, so it must outlive the run: its access token
// must expire after the run's wall-clock limit plus Margin, or the dispatch
// is refused before anything starts. A token from the environment or a
// setup-token is not checked: its expiry is not known here.
//
// Nothing here puts a token, a file's contents or the path it came from in
// an error: an error is the refusal's detail, which the control plane
// records. Sources are named only by Source*.
package signin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
)

// The agents that need a sign-in from the worker, by agent_type.
const (
	ClaudeCode = "claude-code"
	Codex      = "codex"
)

// Source names, the only thing ever said about where a sign-in came from.
const (
	SourceEnv        = "env"
	SourceSetupToken = "setup_token"
	SourceCopy       = "copy"
)

// Margin is how long a copied access token must outlive the run's
// wall-clock limit (D-077). The check is made when the dispatch arrives,
// but the wall clock starts only once the run's clone is made and its
// agent is up, and Claude Code treats its token as expired some minutes
// before expiresAt and then tries to refresh, which a copy cannot. Fifteen
// minutes covers both.
const Margin = 15 * time.Minute

// maxFile bounds what is read of a credentials file. Claude's holds every
// MCP server's OAuth tokens too, so it is not small, but it is never this.
const maxFile = 4 << 20

// The files a copy is read from and written as.
const (
	claudeFile = ".credentials.json"
	codexFile  = "auth.json"
)

// Fixes, in a refusal's detail.
const (
	claudeFix = "make a long-lived token with `claude setup-token` and store it on the worker with `ro-worker sign-in claude-code`, or set ANTHROPIC_API_KEY in the worker's environment"
	codexFix  = "open Codex once on the worker as its own user so it refreshes its sign-in, or set OPENAI_API_KEY in the worker's environment"
)

// Sources finds a run's sign-in on this worker. The zero value reads the
// worker's own environment and home, and no stored setup-token.
type Sources struct {
	// StateDir is the worker's state directory, where a setup-token is
	// stored (SetupTokenPath). Empty: no setup-token source.
	StateDir string
	// Getenv reads the worker's environment; nil is os.Getenv.
	Getenv func(string) string
	// HomeDir is the worker user's home; nil is os.UserHomeDir.
	HomeDir func() (string, error)
	// Now is the clock a copy's expiry is checked on; nil is time.Now.
	Now func() time.Time
}

var _ executor.Credentials = Sources{}

// SignIn finds the sign-in for agentType that a run of duration needs. An
// agent other than Claude Code and Codex (the mock) needs nothing.
func (s Sources) SignIn(agentType string, duration time.Duration) (executor.SignIn, error) {
	switch agentType {
	case ClaudeCode:
		return s.claude(duration)
	case Codex:
		return s.codex(duration)
	}
	return executor.SignIn{}, nil
}

func (s Sources) getenv(k string) string {
	if s.Getenv == nil {
		return os.Getenv(k)
	}
	return s.Getenv(k)
}

func (s Sources) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

// configDir is the worker user's config folder for an agent: the variable
// that names it, or dflt under the home.
func (s Sources) configDir(env, dflt string) (string, error) {
	if d := s.getenv(env); d != "" {
		return d, nil
	}
	home := os.UserHomeDir
	if s.HomeDir != nil {
		home = s.HomeDir
	}
	h, err := home()
	if err != nil || h == "" {
		return "", errors.New("the worker user has no home folder")
	}
	return filepath.Join(h, dflt), nil
}

// claudeEnvSignIn reports whether the worker's environment signs Claude
// Code in on its own: a key or token, or a cloud provider switched on,
// whose credentials (AWS_*, Google's, Azure's) the run inherits too.
func (s Sources) claudeEnvSignIn() bool {
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if s.getenv(k) != "" {
			return true
		}
	}
	for _, k := range []string{"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		if truthy(s.getenv(k)) {
			return true
		}
	}
	return false
}

// truthy is how Claude Code reads a switch in its environment.
func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func (s Sources) claude(duration time.Duration) (executor.SignIn, error) {
	if s.claudeEnvSignIn() {
		return executor.SignIn{Source: SourceEnv}, nil
	}
	if s.StateDir != "" {
		tok, ok, err := ReadSetupToken(s.StateDir)
		if err != nil {
			return executor.SignIn{}, fmt.Errorf("%s: the setup-token stored on this worker cannot be read (%w): store it again with `ro-worker sign-in claude-code`", ClaudeCode, err)
		}
		if ok {
			return executor.SignIn{Source: SourceSetupToken, Env: []string{"CLAUDE_CODE_OAUTH_TOKEN=" + tok}}, nil
		}
	}
	dir, err := s.configDir("CLAUDE_CONFIG_DIR", ".claude")
	if err != nil {
		return executor.SignIn{}, fmt.Errorf("%s: no sign-in on this worker (%w): %s", ClaudeCode, err, claudeFix)
	}
	b, found, err := readFile(filepath.Join(dir, claudeFile))
	if err != nil {
		return executor.SignIn{}, fmt.Errorf("%s: the worker user's own Claude sign-in cannot be read (%w): %s", ClaudeCode, err, claudeFix)
	}
	if !found {
		return executor.SignIn{}, fmt.Errorf("%s: no sign-in on this worker: %s (on macOS Claude Code keeps its sign-in in the Keychain, which is never copied)", ClaudeCode, claudeFix)
	}
	out, expires, err := CutClaude(b)
	if err != nil {
		return executor.SignIn{}, fmt.Errorf("%s: the worker user's own Claude sign-in %w: %s", ClaudeCode, err, claudeFix)
	}
	if err := s.outlives(ClaudeCode, expires, duration, claudeFix); err != nil {
		return executor.SignIn{}, err
	}
	return executor.SignIn{Source: SourceCopy, Files: map[string][]byte{claudeFile: out}}, nil
}

func (s Sources) codex(duration time.Duration) (executor.SignIn, error) {
	if s.getenv("OPENAI_API_KEY") != "" || s.getenv("CODEX_API_KEY") != "" {
		return executor.SignIn{Source: SourceEnv}, nil
	}
	dir, err := s.configDir("CODEX_HOME", ".codex")
	if err != nil {
		return executor.SignIn{}, fmt.Errorf("%s: no sign-in on this worker (%w): %s", Codex, err, codexFix)
	}
	b, found, err := readFile(filepath.Join(dir, codexFile))
	if err != nil {
		return executor.SignIn{}, fmt.Errorf("%s: the worker user's own Codex sign-in cannot be read (%w): %s", Codex, err, codexFix)
	}
	if !found {
		return executor.SignIn{}, fmt.Errorf("%s: no sign-in on this worker: sign in to Codex on the worker as its own user (`codex login`), or set OPENAI_API_KEY in the worker's environment", Codex)
	}
	out, expires, err := CutCodex(b)
	if err != nil {
		return executor.SignIn{}, fmt.Errorf("%s: the worker user's own Codex sign-in %w: %s", Codex, err, codexFix)
	}
	if !expires.IsZero() {
		if err := s.outlives(Codex, expires, duration, codexFix); err != nil {
			return executor.SignIn{}, err
		}
	}
	return executor.SignIn{Source: SourceCopy, Files: map[string][]byte{codexFile: out}}, nil
}

// outlives refuses a copied token that expires before the run's limit plus
// Margin is up. The sum saturates rather than wrapping, so a limit near the
// largest duration never makes an expired token look fresh.
func (s Sources) outlives(agent string, expires time.Time, duration time.Duration, fix string) error {
	now := s.now()
	need := time.Duration(math.MaxInt64)
	if duration < need-Margin {
		need = duration + Margin
	}
	if expires.Sub(now) > need {
		return nil
	}
	when := "has expired"
	if left := expires.Sub(now); left > 0 {
		when = "has " + left.Round(time.Minute).String() + " left"
	}
	return fmt.Errorf("%s: the worker user's own sign-in, which a run gets a copy of that cannot refresh, expires at %s (it %s), before this run's %s limit plus %s is up: %s",
		agent, expires.UTC().Format(time.RFC3339), when, duration, Margin, fix)
}

// readFile reads a credentials file; found is false if there is none. Its
// error names no path.
func readFile(path string) (b []byte, found bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, cause(err)
	}
	defer f.Close()
	b, err = io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, false, cause(err)
	}
	if len(b) > maxFile {
		return nil, false, errors.New("the file is too large")
	}
	return b, true, nil
}

// cause is err without the path a *fs.PathError names.
func cause(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// claudeKeys are the keys of claudeAiOauth a run's copy keeps: an
// allowlist, so a key the CLI adds later, or a refresh token nested
// anywhere, never reaches a run.
var claudeKeys = []string{"accessToken", "expiresAt", "scopes", "subscriptionType", "rateLimitTier"}

// CutClaude cuts Claude Code's .credentials.json down to what a run may
// have: of the claudeAiOauth object, claudeKeys alone, so never
// refreshToken nor refreshTokenExpiresAt. Never mcpOAuth, nor any other
// key. It returns the
// file and when its access token expires (expiresAt, in milliseconds since
// the epoch). Its error says what is wrong in words, never with the file's
// contents.
func CutClaude(b []byte) ([]byte, time.Time, error) {
	var file map[string]json.RawMessage
	if err := json.Unmarshal(b, &file); err != nil {
		return nil, time.Time{}, errors.New("is not a JSON object")
	}
	raw, ok := file["claudeAiOauth"]
	if !ok || isNull(raw) {
		return nil, time.Time{}, errors.New("holds no claude.ai sign-in (claudeAiOauth)")
	}
	var oauth map[string]json.RawMessage
	if err := json.Unmarshal(raw, &oauth); err != nil {
		return nil, time.Time{}, errors.New("has a claudeAiOauth that is not a JSON object")
	}
	kept := make(map[string]json.RawMessage, len(claudeKeys))
	for _, k := range claudeKeys {
		if v, ok := oauth[k]; ok {
			kept[k] = v
		}
	}
	oauth = kept
	if !nonEmptyString(oauth["accessToken"]) {
		return nil, time.Time{}, errors.New("has no access token")
	}
	ms, err := number(oauth["expiresAt"])
	if err != nil {
		return nil, time.Time{}, errors.New("does not say when its access token expires (expiresAt)")
	}
	out, err := json.Marshal(map[string]any{"claudeAiOauth": oauth})
	if err != nil {
		return nil, time.Time{}, errors.New("cannot be written back")
	}
	return out, time.UnixMilli(ms), nil
}

// CutCodex cuts Codex's auth.json down to what a run may have. Signed in
// with an API key (auth_mode apikey): auth_mode and OPENAI_API_KEY alone,
// any tokens dropped. Else auth_mode, last_refresh, OPENAI_API_KEY only if
// it is set, and tokens with id_token, access_token and account_id, and
// refresh_token present but empty (Codex reads a file without it as signed
// out). It returns the file and when the access token expires (its JWT's
// exp, the signature unchecked), or the zero time for a file holding an
// API key and no tokens. Its error says what is wrong in words, never with
// the file's contents.
func CutCodex(b []byte) ([]byte, time.Time, error) {
	var file map[string]json.RawMessage
	if err := json.Unmarshal(b, &file); err != nil {
		return nil, time.Time{}, errors.New("is not a JSON object")
	}
	var mode string
	if raw, ok := file["auth_mode"]; ok && json.Unmarshal(raw, &mode) != nil {
		return nil, time.Time{}, errors.New("has an auth_mode that is not a string")
	}
	if mode == "apikey" {
		if !nonEmptyString(file["OPENAI_API_KEY"]) {
			return nil, time.Time{}, errors.New("signs in with an API key (auth_mode apikey) but holds none")
		}
		data, err := json.Marshal(map[string]json.RawMessage{"auth_mode": file["auth_mode"], "OPENAI_API_KEY": file["OPENAI_API_KEY"]})
		if err != nil {
			return nil, time.Time{}, errors.New("cannot be written back")
		}
		return data, time.Time{}, nil
	}
	out := map[string]json.RawMessage{}
	for _, k := range []string{"auth_mode", "last_refresh"} {
		if v, ok := file[k]; ok {
			out[k] = v
		}
	}
	if v := file["OPENAI_API_KEY"]; nonEmptyString(v) {
		out["OPENAI_API_KEY"] = v
	}
	var expires time.Time
	if raw, ok := file["tokens"]; ok && !isNull(raw) {
		var tokens map[string]json.RawMessage
		if err := json.Unmarshal(raw, &tokens); err != nil {
			return nil, time.Time{}, errors.New("has tokens that are not a JSON object")
		}
		access := tokens["access_token"]
		var jwt string
		if !nonEmptyString(access) || json.Unmarshal(access, &jwt) != nil {
			return nil, time.Time{}, errors.New("has no access token")
		}
		exp, err := jwtExpiry(jwt)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("does not say when its access token expires (%w)", err)
		}
		expires = exp
		cut := map[string]json.RawMessage{"refresh_token": json.RawMessage(`""`)}
		for _, k := range []string{"id_token", "access_token", "account_id"} {
			if v, ok := tokens[k]; ok {
				cut[k] = v
			}
		}
		t, err := json.Marshal(cut)
		if err != nil {
			return nil, time.Time{}, errors.New("cannot be written back")
		}
		out["tokens"] = t
	} else if _, ok := out["OPENAI_API_KEY"]; !ok {
		return nil, time.Time{}, errors.New("holds no sign-in (no tokens, no API key)")
	}
	data, err := json.Marshal(out)
	if err != nil {
		return nil, time.Time{}, errors.New("cannot be written back")
	}
	return data, expires, nil
}

// jwtExpiry reads a JWT's exp claim, without checking its signature: the
// worker only needs to know when the provider will stop taking it.
func jwtExpiry(token string) (time.Time, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, errors.New("the access token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}, errors.New("the access token's claims are not base64url")
	}
	var claims map[string]json.RawMessage
	if err := json.Unmarshal(payload, &claims); err != nil {
		return time.Time{}, errors.New("the access token's claims are not a JSON object")
	}
	exp, err := number(claims["exp"])
	if err != nil {
		return time.Time{}, errors.New("the access token has no exp")
	}
	return time.Unix(exp, 0), nil
}

// number reads a JSON number as an integer, dropping any fraction.
func number(raw json.RawMessage) (int64, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var n json.Number
	if err := d.Decode(&n); err != nil {
		return 0, err
	}
	if i, err := n.Int64(); err == nil {
		return i, nil
	}
	f, err := n.Float64()
	if err != nil || f < 0 || f > 1<<62 {
		return 0, errors.New("not a time")
	}
	return int64(f), nil
}

func isNull(raw json.RawMessage) bool { return string(bytes.TrimSpace(raw)) == "null" }

func nonEmptyString(raw json.RawMessage) bool {
	var s string
	return raw != nil && json.Unmarshal(raw, &s) == nil && s != ""
}
