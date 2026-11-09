package signin_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/signin"
)

func TestSetupTokenIsStoredForTheWorkerOnly(t *testing.T) {
	state := t.TempDir()
	if _, ok, err := signin.ReadSetupToken(state); ok || err != nil {
		t.Fatalf("before: %v, %v", ok, err)
	}
	if err := signin.StoreSetupToken(state, "  \n"+setupToken+"\r\n"); err != nil {
		t.Fatal(err)
	}
	path := signin.SetupTokenPath(state)
	if path != filepath.Join(state, "sign-in", "claude-code") {
		t.Fatalf("path = %s", path)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, %v; want 0600", fi.Mode(), err)
	}
	if di, err := os.Stat(filepath.Dir(path)); err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode = %v, %v; want 0700", di.Mode(), err)
	}
	tok, ok, err := signin.ReadSetupToken(state)
	if err != nil || !ok || tok != setupToken {
		t.Fatalf("read back: ok %v, err %v, same %v", ok, err, tok == setupToken)
	}
	// Replacing it leaves no temporary file.
	if err := signin.StoreSetupToken(state, setupToken+"2"); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("the folder holds %d files", len(entries))
	}
	removed, err := signin.RemoveSetupToken(state)
	if err != nil || !removed {
		t.Fatalf("remove: %v, %v", removed, err)
	}
	if removed, err := signin.RemoveSetupToken(state); err != nil || removed {
		t.Fatalf("remove again: %v, %v", removed, err)
	}
	if _, ok, _ := signin.ReadSetupToken(state); ok {
		t.Fatal("still there")
	}
}

func TestOnlyATokenIsStored(t *testing.T) {
	state := t.TempDir()
	for name, in := range map[string]string{
		"empty":       "",
		"blank":       " \n\t ",
		"two words":   "Your token: " + setupToken,
		"two lines":   setupToken + "\n" + setupToken,
		"control":     setupToken + "\x1b[0m",
		"far too big": strings.Repeat("a", 5000),
	} {
		err := signin.StoreSetupToken(state, in)
		if err == nil {
			t.Fatalf("%s: stored", name)
		}
		noSecrets(t, name, err.Error())
	}
	if _, err := os.Stat(signin.SetupTokenPath(state)); err == nil {
		t.Fatal("something was stored")
	}
}

// A sign-in folder that belongs to another user (made by running the
// command as root, say) is refused with what to do, not left to block
// every later write, and the token in it is left as it was.
func TestStoreRefusesAFolderOfAnotherUser(t *testing.T) {
	state := t.TempDir()
	if err := signin.StoreSetupToken(state, setupToken); err != nil {
		t.Fatal(err)
	}
	signin.SetEUIDForTest(t, os.Geteuid()+1)
	err := signin.StoreSetupToken(state, setupToken+"2")
	if err == nil || !strings.Contains(err.Error(), "belongs to another user") || !strings.Contains(err.Error(), "worker's user") {
		t.Fatalf("err = %v", err)
	}
	noSecrets(t, "the error", err.Error())
	signin.SetEUIDForTest(t, os.Geteuid())
	if tok, ok, err := signin.ReadSetupToken(state); err != nil || !ok || tok != setupToken {
		t.Fatalf("the stored token changed: ok %v, err %v", ok, err)
	}
}

// A stored file that is not a token is an error, never a fall-back to a
// copy: the owner chose the setup-token.
func TestAStoredFileThatIsNotATokenRefuses(t *testing.T) {
	f := newFixture(t)
	f.claudeCopy(now.Add(10 * time.Hour))
	f.write(signin.SetupTokenPath(f.state), []byte("\n"))
	_, err := f.sources().SignIn(signin.ClaudeCode, run)
	if msg := refused(t, err, signin.ClaudeCode); !strings.Contains(msg, "ro-worker sign-in claude-code") {
		t.Fatalf("refusal = %s", msg)
	}
}
