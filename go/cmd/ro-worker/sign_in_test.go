package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/signin"
)

const token = "sk-ant-oat01-SETUP-cli-fixture"

// workerState is a state directory as `ro-worker join` leaves it: it
// holds the worker's credential.
func workerState(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, identity.CredentialFileName), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func stateDirIs(dirs ...string) func() ([]string, error) {
	return func() ([]string, error) { return dirs, nil }
}

func TestSignInStoresTheTokenForTheWorkerOnly(t *testing.T) {
	state := workerState(t)
	var out bytes.Buffer
	if err := signInWith([]string{"claude-code"}, strings.NewReader(token+"\n"), false, &out, stateDirIs(state)); err != nil {
		t.Fatal(err)
	}
	path := signin.SetupTokenPath(state)
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, %v; want 0600", fi.Mode(), err)
	}
	if got, ok, err := signin.ReadSetupToken(state); err != nil || !ok || got != token {
		t.Fatalf("stored: ok %v, err %v, same %v", ok, err, got == token)
	}
	if strings.Contains(out.String(), token) {
		t.Fatalf("the token was echoed: %s", out.String())
	}
	// --remove deletes it, and says so; again, says there was none.
	out.Reset()
	if err := signInWith([]string{"claude-code", "--remove"}, strings.NewReader(""), false, &out, stateDirIs(state)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) || !strings.Contains(out.String(), "Removed") {
		t.Fatalf("after --remove: %v, %q", err, out.String())
	}
	out.Reset()
	if err := signInWith([]string{"claude-code", "--remove"}, strings.NewReader(""), false, &out, stateDirIs(state)); err != nil || !strings.Contains(out.String(), "No Claude Code token") {
		t.Fatalf("--remove again: %v, %q", err, out.String())
	}
}

func TestSignInRefusesAnEmptyToken(t *testing.T) {
	state := workerState(t)
	for _, in := range []string{"", "  \n", "Your token: " + token} {
		var out bytes.Buffer
		err := signInWith([]string{"claude-code"}, strings.NewReader(in), false, &out, stateDirIs(state))
		if err == nil {
			t.Fatalf("%q: stored", in)
		}
		if strings.Contains(err.Error()+out.String(), token) {
			t.Fatalf("the token was echoed: %v %s", err, out.String())
		}
	}
	if _, err := os.Stat(signin.SetupTokenPath(state)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("something was stored: %v", err)
	}
}

func TestSignInUsage(t *testing.T) {
	state := workerState(t)
	for _, args := range [][]string{{}, {"codex"}, {"claude-code", "extra"}, {"claude-code", "--bogus"}} {
		err := signInWith(args, strings.NewReader(token), false, &bytes.Buffer{}, stateDirIs(state))
		if err == nil || !strings.Contains(err.Error(), "usage: ro-worker sign-in") {
			t.Errorf("%v: err = %v, want the usage", args, err)
		}
	}
	// --state-dir wins over the worker's, and must be absolute.
	other := workerState(t)
	if err := signInWith([]string{"claude-code", "--state-dir", other}, strings.NewReader(token), false, &bytes.Buffer{}, stateDirIs(state)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(other, "sign-in", "claude-code")); err != nil {
		t.Fatal(err)
	}
	if err := signInWith([]string{"claude-code", "--state-dir", "rel"}, strings.NewReader(token), false, &bytes.Buffer{}, stateDirIs(state)); err == nil {
		t.Fatal("a relative state directory was taken")
	}
	// Reached from the command line.
	if err := run([]string{"sign-in"}); err == nil || !strings.Contains(err.Error(), "usage: ro-worker sign-in") {
		t.Fatalf("run sign-in: %v", err)
	}
}

// The token goes where the worker reads it, or nowhere: a state directory
// without the worker's credential (another user's own, say root's) is
// refused, with the command to run as the worker's user.
func TestSignInRefusesADirectoryThatIsNotTheWorkers(t *testing.T) {
	for _, args := range [][]string{{"claude-code"}, {"claude-code", "--remove"}} {
		state := t.TempDir()
		err := signInWith(args, strings.NewReader(token), false, &bytes.Buffer{}, stateDirIs(state))
		if err == nil || !strings.Contains(err.Error(), identity.CredentialFileName) || !strings.Contains(err.Error(), "su - ro-agent -c 'ro-worker sign-in claude-code'") {
			t.Fatalf("%v: err = %v", args, err)
		}
		if strings.Contains(err.Error(), token) {
			t.Fatalf("the token was echoed: %v", err)
		}
		if entries, _ := os.ReadDir(state); len(entries) != 0 {
			t.Fatalf("%v: wrote %d entries into it", args, len(entries))
		}
	}
}

// Nor is the worker's state directory when this is not the worker's user.
func TestSignInRefusesAStateDirectoryOfAnotherUser(t *testing.T) {
	prev := ownedByMe
	ownedByMe = func(os.FileInfo) bool { return false }
	t.Cleanup(func() { ownedByMe = prev })
	state := workerState(t)
	err := signInWith([]string{"claude-code"}, strings.NewReader(token), false, &bytes.Buffer{}, stateDirIs(state))
	if err == nil || !strings.Contains(err.Error(), "belongs to another user") || !strings.Contains(err.Error(), "su - ro-agent") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(signin.SetupTokenPath(state)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("something was stored: %v", err)
	}
}

// On macOS the daemon's default (~/Library/Application Support) is not
// where install.sh keeps the worker (~/.config, through worker.env): the
// first candidate holding the worker's credential is used (#187's
// challenge, M1).
func TestSignInFindsTheInstallersStateDirectory(t *testing.T) {
	osDefault := filepath.Join(t.TempDir(), "Library", "Application Support", "remote-orchestrator", "worker")
	state := workerState(t)
	var out bytes.Buffer
	if err := signInWith([]string{"claude-code"}, strings.NewReader(token), false, &out, stateDirIs(osDefault, state)); err != nil {
		t.Fatalf("sign-in: %v", err)
	}
	if _, err := os.Stat(signin.SetupTokenPath(state)); err != nil {
		t.Fatalf("the token is not in the installer's state directory: %v", err)
	}
	if _, err := os.Stat(osDefault); !os.IsNotExist(err) {
		t.Fatalf("the OS default was created or used: %v", err)
	}
}

// Neither candidate is the worker's: the refusal names both and --state-dir.
func TestSignInListsWhereItLookedAndTheFlag(t *testing.T) {
	a, b := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	err := signInWith([]string{"claude-code"}, strings.NewReader(token), false, &bytes.Buffer{}, stateDirIs(a, b))
	if err == nil {
		t.Fatal("signed in without a worker state directory")
	}
	for _, want := range []string{a, b, "--state-dir", "worker.env"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), token) {
		t.Fatal("the refusal holds the token")
	}
}

// Both candidates hold a worker's credential (a hand-run join once, then
// install.sh): which one the running worker reads is not known here, so
// it asks for --state-dir rather than guess (#187's re-check, LOW).
func TestSignInRefusesTwoWorkerStateDirectories(t *testing.T) {
	a, b := workerState(t), workerState(t)
	err := signInWith([]string{"claude-code"}, strings.NewReader(token), false, &bytes.Buffer{}, stateDirIs(a, b))
	if err == nil || !strings.Contains(err.Error(), "--state-dir") {
		t.Fatalf("want a refusal naming --state-dir, got %v", err)
	}
	for _, d := range []string{a, b} {
		if _, err := os.Stat(signin.SetupTokenPath(d)); !os.IsNotExist(err) {
			t.Fatalf("a token was stored in %s: %v", d, err)
		}
	}
}
