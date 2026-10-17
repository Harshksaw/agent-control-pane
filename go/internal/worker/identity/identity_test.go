package identity

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

func TestLoadOrCreateIsStable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	now := time.Now()

	first, created, err := LoadOrCreate(dir, now)
	if err != nil || !created {
		t.Fatalf("first: %v created=%v", err, created)
	}
	if !ids.Valid(ids.Worker, first.WorkerID) {
		t.Fatalf("invalid id %q", first.WorkerID)
	}
	second, created, err := LoadOrCreate(dir, now)
	if err != nil || created || second.WorkerID != first.WorkerID {
		t.Fatalf("second: %+v created=%v err=%v", second, created, err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, FileName))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("identity file mode = %o, want 600", perm)
		}
	}
}

func TestLoadRejectsCorruptIdentity(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"worker_id":"my-laptop"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadOrCreate(dir, time.Now()); err == nil {
		t.Fatal("expected error for invalid stored id; silently replacing it would change identity")
	}
}

func TestNewInstanceIDIsRandomAndFitsTheHello(t *testing.T) {
	a, b := NewInstanceID(), NewInstanceID()
	if a == b {
		t.Fatalf("two instance ids are both %q", a)
	}
	// The gateway refuses an instance_id over 64 bytes.
	if len(a) != 32 {
		t.Fatalf("instance id %q is %d bytes, want 32 hex characters", a, len(a))
	}
}
