package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
)

// A whole run through the command: statuses go to the fake GitHub, the
// check command is a shell script, and the logs can be read back.
func TestRunPostsStatusesAndLogsCanBeRead(t *testing.T) {
	var mu sync.Mutex
	posted := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/o/r/statuses/abc123" || r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		var s map[string]string
		_ = json.NewDecoder(r.Body).Decode(&s)
		mu.Lock()
		posted[s["context"]] = s["state"]
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Stands in for ro-ci-check, and fails the python check only.
	check := filepath.Join(dir, "check.sh")
	if err := os.WriteFile(check, []byte("#!/bin/sh\necho \"checked $1 $2 $3\"\n[ \"$1\" != python ]\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The mirror fetches from a local repository instead of GitHub.
	origin := filepath.Join(dir, "origin")
	for _, args := range [][]string{{"init", "-q", "-b", "main", origin}, {"-C", origin, "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	env := config.FromMap(map[string]string{
		"RO_CI_REPO": "o/r", "RO_CI_GITHUB_API": srv.URL, "RO_CI_TOKEN_FILE": token,
		"RO_CI_LOG_DIR": filepath.Join(dir, "logs"), "RO_CI_CHECK_COMMAND": "sh " + check,
		"RO_CI_MIRROR": filepath.Join(dir, "repo.git"), "RO_CI_REPO_URL": origin,
	})
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"run", "abc123", "12"}, env, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "did not pass") {
		t.Fatalf("run = %v, want a failed run\n%s", err, errOut.String())
	}
	mu.Lock()
	if posted["Go"] != "success" || posted["Python"] != "failure" || len(posted) != 5 {
		t.Errorf("statuses = %v", posted)
	}
	mu.Unlock()

	out.Reset()
	if err := run(context.Background(), []string{"logs", "abc", "python"}, env, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if out.String() != "===== Python =====\nchecked python abc123 pr\n" {
		t.Errorf("logs = %q", out.String())
	}
	out.Reset()
	if err := run(context.Background(), []string{"logs", "abc123"}, env, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "=====") != 10 {
		t.Errorf("all logs = %q, want five sections", out.String())
	}
	if err := run(context.Background(), []string{"logs", "zzz"}, env, &out, io.Discard); err == nil {
		t.Error("logs for an unknown commit: no error")
	}
}

func TestUsageAndBadArguments(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	_ = os.WriteFile(token, []byte("x"), 0o600)
	env := config.FromMap(map[string]string{"RO_CI_TOKEN_FILE": token, "RO_CI_LOG_DIR": dir})
	for _, args := range [][]string{nil, {"bogus"}, {"run"}, {"run", "abc", "notanumber"}, {"watch", "extra"}, {"logs"}} {
		if err := run(context.Background(), args, env, io.Discard, io.Discard); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
	missing := config.FromMap(map[string]string{"RO_CI_TOKEN_FILE": filepath.Join(dir, "nope")})
	if err := run(context.Background(), []string{"watch"}, missing, io.Discard, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "GitHub token") {
		t.Errorf("no token file = %v", err)
	}
}

func TestReleaseRefusesAnUnknownMainDeploySetting(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := config.FromMap(map[string]string{"RO_CI_TOKEN_FILE": token, "RO_RELEASE_DEPLOY_MAIN": "yes"})
	err := run(context.Background(), []string{"release"}, env, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "RO_RELEASE_DEPLOY_MAIN") {
		t.Fatalf("run = %v, want the setting refused", err)
	}
}

func TestReleaseRefusesUnusableDeployRetrySettings(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{
		{"RO_RELEASE_DEPLOY_TRIES", "0"},
		{"RO_RELEASE_DEPLOY_BACKOFF", "0s"},
		{"RO_RELEASE_DEPLOY_MAX_BACKOFF", "1s"},
	} {
		env := config.FromMap(map[string]string{"RO_CI_TOKEN_FILE": token, kv[0]: kv[1]})
		if err := run(context.Background(), []string{"release"}, env, io.Discard, io.Discard); err == nil {
			t.Errorf("%s=%s: no error", kv[0], kv[1])
		}
	}
}

func TestReleaseRefusesUnusableAutoTagSettings(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{
		{"RO_RELEASE_AUTO_TAG", "yes"},
		{"RO_RELEASE_AUTO_RETRY", "0s"},
	} {
		env := config.FromMap(map[string]string{"RO_CI_TOKEN_FILE": token, kv[0]: kv[1]})
		err := run(context.Background(), []string{"release"}, env, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), kv[0]) {
			t.Errorf("%s=%s: run = %v, want the setting refused", kv[0], kv[1], err)
		}
	}
}
