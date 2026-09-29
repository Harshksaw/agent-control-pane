// Package identity generates and persists a worker's stable identity.
//
// The worker ID is generated once and stored in the worker's state
// directory. Hostnames are never used as identity: machines get renamed and
// reimaged, and two machines can share a name.
//
// Today the identity is self-asserted. Enrollment will bind it to a
// credential issued by the control plane (see SECURITY.md).
package identity

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// FileName is the identity file inside the state directory.
const FileName = "identity.json"

// Identity is the persisted worker identity.
type Identity struct {
	WorkerID  string    `json:"worker_id"`
	CreatedAt time.Time `json:"created_at"`
}

// DefaultStateDir returns the per-user state directory for ro-worker. A
// service install should set RO_WORKER_STATE_DIR explicitly instead.
func DefaultStateDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find user config dir (set RO_WORKER_STATE_DIR): %w", err)
	}
	return filepath.Join(base, "remote-orchestrator", "worker"), nil
}

// Load reads the identity in dir.
func Load(dir string) (Identity, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return Identity{}, err
	}
	var id Identity
	if err := json.Unmarshal(data, &id); err != nil {
		return Identity{}, fmt.Errorf("parse %s: %w", FileName, err)
	}
	if !ids.Valid(ids.Worker, id.WorkerID) {
		return Identity{}, fmt.Errorf("%s contains invalid worker_id %q", FileName, id.WorkerID)
	}
	return id, nil
}

// LoadOrCreate returns the identity in dir, creating it if absent. It
// reports whether a new identity was created.
func LoadOrCreate(dir string, now time.Time) (Identity, bool, error) {
	id, err := Load(dir)
	if err == nil {
		return id, false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return Identity{}, false, err
	}
	id = Identity{WorkerID: ids.NewAt(ids.Worker, now), CreatedAt: now.UTC()}
	if err := write(dir, id); err != nil {
		return Identity{}, false, err
	}
	return id, true, nil
}

func write(dir string, id Identity) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	data, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return err
	}
	// Write-then-rename so a crash never leaves a half-written identity.
	tmp, err := os.CreateTemp(dir, FileName+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, FileName))
}
