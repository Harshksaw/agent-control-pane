package identity_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
)

func TestCredentialRoundTripsWithOwnerOnlyMode(t *testing.T) {
	dir := t.TempDir()
	if _, err := identity.LoadCredential(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("no file: %v, want fs.ErrNotExist", err)
	}
	first := identity.Credential{ServerURL: "https://ro.example.com", Secret: "rowk_first"}
	if err := identity.SaveCredential(dir, first); err != nil {
		t.Fatal(err)
	}
	got, err := identity.LoadCredential(dir)
	if err != nil || got != first {
		t.Fatalf("loaded %+v, %v; want %+v", got, err, first)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dir, identity.CredentialFileName))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, %v; want 0600", fi.Mode().Perm(), err)
		}
	}

	second := identity.Credential{ServerURL: "https://ro.example.com", Secret: "rowk_second"}
	if err := identity.SaveCredential(dir, second); err != nil {
		t.Fatal(err)
	}
	if got, _ := identity.LoadCredential(dir); got != second {
		t.Fatalf("after a second save: %+v, want %+v", got, second)
	}
}

func TestLoadCredentialRefusesAnIncompleteFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, identity.CredentialFileName), []byte(`{"server_url":"https://x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := identity.LoadCredential(dir); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want a parse refusal", err)
	}
}

func TestStateDirLockIsExclusive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the state-directory lock uses flock")
	}
	dir := t.TempDir()
	release, err := identity.LockStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identity.LockStateDir(dir); !errors.Is(err, identity.ErrStateDirLocked) {
		t.Fatalf("second lock: %v, want ErrStateDirLocked", err)
	}
	release()
	again, err := identity.LockStateDir(dir)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	again()
}
