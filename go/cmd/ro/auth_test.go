package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// isolate points the user config dir at a temporary directory and feeds the
// prompts, so tests never touch the real cli.json.
func isolate(t *testing.T, input, password string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData")) // os.UserConfigDir on Windows
	t.Setenv("RO_CONTROL_PLANE_URL", "")
	oldIn, oldPw := stdin, readPassword
	stdin = strings.NewReader(input)
	readPassword = func() (string, error) { return password, nil }
	t.Cleanup(func() { stdin, readPassword = oldIn, oldPw })
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "remote-orchestrator", "cli.json")
}

func TestLoginStoresTheTokenForThatServer(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Email, Password string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/login" || r.Header.Get("Origin") != srv.URL ||
			body.Email != "owner@example.com" || body.Password != "correct horse battery" {
			t.Errorf("login request %s %s origin=%q body=%+v", r.Method, r.URL.Path, r.Header.Get("Origin"), body)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "ro_session", Value: "rols_abc", HttpOnly: true})
		_, _ = w.Write([]byte(`{"id":"acct_x","email":"owner@example.com"}`))
	}))
	defer srv.Close()
	path := isolate(t, "owner@example.com\n", "correct horse battery")

	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", srv.URL + "/", "login"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "owner@example.com") {
		t.Errorf("output %q does not say who signed in", out.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c cliConfig
	if err := json.Unmarshal(data, &c); err != nil || c.ServerURL != srv.URL || c.Token != "rols_abc" {
		t.Fatalf("cli.json = %s, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Errorf("cli.json mode %v, want 0600", fi.Mode().Perm())
		}
	}
}

func TestLoginRefusedWritesNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	path := isolate(t, "owner@example.com\n", "wrong password!")
	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", srv.URL, "login"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "incorrect") {
		t.Fatalf("exit %d: %q", code, errOut.String())
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused login wrote cli.json: %v", err)
	}
}

func saveTestConfig(t *testing.T, path, server string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(cliConfig{ServerURL: server, Token: "rols_abc"})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStatusUsesTheSignedInServerAndToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rols_abc" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"control_plane":{"status":"ok"},"workers":{"total":2,"online":1}}`))
	}))
	defer srv.Close()
	saveTestConfig(t, isolate(t, "", ""), srv.URL)
	var out, errOut bytes.Buffer
	if code := run([]string{"status"}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "1 online / 2 registered") {
		t.Fatalf("exit %d: %q %q", code, out.String(), errOut.String())
	}
}

func TestUnauthorizedSaysRunLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	isolate(t, "", "")
	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", srv.URL, "status"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "run ro login") {
		t.Fatalf("exit %d: %q", code, errOut.String())
	}
}

// A token belongs to the server that issued it; pointing ro elsewhere must
// not hand it over.
func TestTheTokenIsNotSentToAnotherServer(t *testing.T) {
	var got string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer other.Close()
	saveTestConfig(t, isolate(t, "", ""), "https://ro.example.com")
	var out, errOut bytes.Buffer
	run([]string{"--control-plane", other.URL, "status"}, &out, &errOut)
	if got != "" {
		t.Fatalf("sent %q to a server that did not issue it", got)
	}
}

func TestLogoutRevokesAndForgetsTheToken(t *testing.T) {
	var revoked bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/logout" && r.Header.Get("Authorization") == "Bearer rols_abc" {
			revoked = true
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	path := isolate(t, "", "")
	saveTestConfig(t, path, srv.URL)
	var out, errOut bytes.Buffer
	if code := run([]string{"logout"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %q", code, errOut.String())
	}
	if !revoked {
		t.Error("logout did not revoke the session on the server")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("cli.json still exists: %v", err)
	}
}

// The request timeout must not start before the password prompt: a person
// typing slowly is not an unreachable control plane.
func TestSlowPasswordEntryDoesNotTimeOut(t *testing.T) {
	old := requestTimeout
	requestTimeout = 50 * time.Millisecond
	t.Cleanup(func() { requestTimeout = old })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "ro_session", Value: "rols_abc"})
		_, _ = w.Write([]byte(`{"email":"owner@example.com"}`))
	}))
	defer srv.Close()
	isolate(t, "owner@example.com\n", "")
	readPassword = func() (string, error) { time.Sleep(200 * time.Millisecond); return "correct horse battery", nil }
	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", srv.URL, "login"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
}

// A failed logout keeps the token, so it can be retried; the session is
// still live on the server.
func TestLogoutKeepsTheTokenWhenTheServerFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	path := isolate(t, "", "")
	saveTestConfig(t, path, srv.URL)
	var out, errOut bytes.Buffer
	if code := run([]string{"logout"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "still signed in") {
		t.Fatalf("exit %d: %q; want a failure that says still signed in", code, errOut.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("cli.json removed after a failed logout: %v", err)
	}
}

// Logging out of another server than the saved one must not forget the
// saved token, which would stay live with no way to revoke it from here.
func TestLogoutOfAnotherServerKeepsTheSavedToken(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer other.Close()
	path := isolate(t, "", "")
	saveTestConfig(t, path, "https://ro.example.com")
	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", other.URL, "logout"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "signed in to https://ro.example.com") {
		t.Fatalf("exit %d: %q", code, errOut.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("cli.json removed: %v", err)
	}
}

// A redirect is not followed: Go would resend the token to the same host
// on another scheme or port.
func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Authorization") != ""
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	saveTestConfig(t, isolate(t, "", ""), srv.URL)
	var out, errOut bytes.Buffer
	if code := run([]string{"status"}, &out, &errOut); code != 1 {
		t.Errorf("status through a redirect: exit %d, want 1", code)
	}
	if leaked {
		t.Error("the token followed the redirect")
	}
}

// A corrupt cli.json is reported, not fatal: login still works and replaces it.
func TestCorruptConfigDoesNotBreakLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "ro_session", Value: "rols_new"})
		_, _ = w.Write([]byte(`{"email":"owner@example.com"}`))
	}))
	defer srv.Close()
	path := isolate(t, "owner@example.com\n", "correct horse battery")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", srv.URL, "login"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "unreadable cli.json") {
		t.Errorf("stderr %q does not mention the unreadable file", errOut.String())
	}
	if c, err := loadCLIConfig(); err != nil || c.Token != "rols_new" {
		t.Errorf("after login: %+v, %v", c, err)
	}
}

// Signing in again revokes the session the new one replaces, on the server
// that issued it.
func TestLoginRevokesTheTokenItReplaces(t *testing.T) {
	revoked := make(chan string, 1)
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/logout" {
			revoked <- r.Header.Get("Authorization")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer old.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "ro_session", Value: "rols_new"})
		_, _ = w.Write([]byte(`{"email":"owner@example.com"}`))
	}))
	defer srv.Close()
	saveTestConfig(t, isolate(t, "owner@example.com\n", "correct horse battery"), old.URL)
	var out, errOut bytes.Buffer
	if code := run([]string{"--control-plane", srv.URL, "login"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	select {
	case got := <-revoked:
		if got != "Bearer rols_abc" {
			t.Errorf("old server saw logout %q, want the replaced token revoked", got)
		}
	default:
		t.Error("the replaced token was not revoked")
	}
}

// Ctrl-C while a prompt waits gives up at once instead of being ignored.
func TestPromptGivesUpWhenInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	block := make(chan struct{})
	defer close(block)
	go cancel()
	if _, err := prompt(ctx, func() (string, error) { <-block; return "", nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("prompt = %v, want context.Canceled", err)
	}
}
