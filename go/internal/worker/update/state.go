package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// StateFile records an update in progress, in the worker's state directory.
const StateFile = "update.json"

// maxAttempts is how many starts of a new version may fail to register
// before the previous binary is put back.
const maxAttempts = 3

// Status values in the state file.
const (
	statusPending = "pending" // swapped in, not yet registered
	statusDone    = "done"
)

// State is update.json.
type State struct {
	Status   string    `json:"status,omitempty"`
	From     string    `json:"from,omitempty"`
	To       string    `json:"to,omitempty"`
	Attempts int       `json:"attempts,omitempty"`
	At       time.Time `json:"at,omitzero"`
	// Failed lists versions that did not start; they are never installed
	// automatically again. install.sh clears the file.
	Failed []string `json:"failed,omitempty"`
}

func loadState(dir string) (State, error) {
	var s State
	b, err := os.ReadFile(filepath.Join(dir, StateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("%s: %w", StateFile, err)
	}
	return s, nil
}

// saveState writes the file atomically, so a crash never leaves half of it.
func saveState(dir string, s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".update-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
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
	return os.Rename(tmp.Name(), filepath.Join(dir, StateFile))
}

func (s State) failed(v string) bool { return slices.Contains(s.Failed, v) }

func (s *State) markFailed(v string) {
	if !s.failed(v) {
		s.Failed = append(s.Failed, v)
	}
}

// Startup runs before the worker connects. When the running binary is a
// version that has now failed to register maxAttempts times, it puts the
// previous binary back and reports rolledBack: the caller must then re-exec
// so the previous version runs. Otherwise it counts this start.
func Startup(stateDir, binary, current string) (rolledBack bool, err error) {
	s, err := loadState(stateDir)
	if err != nil || s.Status != statusPending {
		return false, err
	}
	switch current {
	case s.To:
		if s.Attempts >= maxAttempts {
			if err := restorePrevious(binary); err != nil {
				return false, fmt.Errorf("roll back from %s: %w", current, err)
			}
			s.markFailed(s.To)
			s.Status = ""
			return true, saveState(stateDir, s)
		}
		s.Attempts++
		return false, saveState(stateDir, s)
	case s.From:
		// The swap did not take (or was rolled back by hand): this version
		// is not coming up, so do not try it again.
		s.markFailed(s.To)
		s.Status = ""
		return false, saveState(stateDir, s)
	}
	// Some other version: installed by hand since. Forget the update.
	s.Status = ""
	return false, saveState(stateDir, s)
}

// Registered records that current reached the control plane. It returns the
// version it was updated from, or "" when no update was pending for it.
func Registered(stateDir, current string) (from string, err error) {
	s, err := loadState(stateDir)
	if err != nil || s.Status != statusPending || s.To != current {
		return "", err
	}
	s.Status = statusDone
	return s.From, saveState(stateDir, s)
}

// Rollback puts the previous binary back by hand (ro-worker rollback) and
// marks current failed. The caller restarts the worker.
func Rollback(stateDir, binary, current string) (string, error) {
	prev, err := versionOf(prevPath(binary))
	if err != nil {
		return "", fmt.Errorf("no previous binary to roll back to (%s): %w", prevPath(binary), err)
	}
	if err := restorePrevious(binary); err != nil {
		return "", err
	}
	s, err := loadState(stateDir)
	if err != nil {
		return prev, err
	}
	s.markFailed(current)
	s.Status = ""
	return prev, saveState(stateDir, s)
}
