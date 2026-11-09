package executor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

const (
	executionsDir = "executions"
	recordFile    = "record.json"
	// quarantineSuffix marks an execution directory moved aside because
	// it could not be loaded (Executor.quarantine). It is never loaded.
	quarantineSuffix = ".bad"
)

// Record is the worker's durable record of one execution. It is written
// and fsynced before any process of the execution starts, and after every
// change of state, so a repeat dispatch or a restarted worker always finds
// it (design §3, Q3).
type Record struct {
	Dispatch Dispatch `json:"dispatch"`
	State    State    `json:"state"`

	// InstanceID is the worker process that accepted the execution.
	InstanceID string `json:"instance_id"`
	// MachineID and BootID are the accepting host's, so a restarted worker
	// can tell a copied state directory (another machine) and a reboot
	// (every process gone) apart (failure model F4, F12).
	MachineID string `json:"machine_id"`
	BootID    string `json:"boot_id"`

	AcceptedAt time.Time  `json:"accepted_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`

	Worktree   string `json:"worktree,omitempty"`
	Branch     string `json:"branch,omitempty"`
	BaseCommit string `json:"base_commit,omitempty"`
	// RunDir is the run's folder under the runs root (IsolationRunUser),
	// recorded before it is made, so a restarted worker can collect it.
	RunDir string `json:"run_dir,omitempty"`
	// SignInFiles names the sign-in's files (SignIn.Files), recorded
	// before they are written into the agent's config directory, so every
	// end, a restarted worker's included, deletes them (D-077). Names
	// only, never contents.
	SignInFiles []string `json:"sign_in_files,omitempty"`

	// Process is the agent's containment handle, once it started.
	Process   *supervisor.Handle `json:"process,omitempty"`
	SessionID string             `json:"session_id,omitempty"`

	End *EndReport `json:"end,omitempty"`
	// Silent marks an end a restarted worker could not verify: it may not
	// be reported by this instance (failure model F12), and the control
	// plane decides `lost` on its own.
	Silent bool `json:"silent,omitempty"`
	// EndAcked is set once the control plane acknowledged the end report.
	EndAcked bool `json:"end_acked,omitempty"`
	// BufferLost marks an execution whose event buffer could not be
	// loaded at a start, and was set aside (events.jsonl.bad, acked.bad).
	// What was sent of its events is unknown, so its end is recorded
	// silent: never reported, and a dispatch for it gets no answer (D-063).
	// A running one is still recovered: its containment is stopped.
	BufferLost bool `json:"buffer_lost,omitempty"`
	// Forgotten marks an ended execution the control plane did not know
	// (the reconnect answer `unknown`, Forget). Like a silent end it is
	// never reported, held or acknowledged; its worktree and branch stay.
	Forgotten bool `json:"forgotten,omitempty"`
	// Released is set once what the execution held after its end (the
	// buffer, the sender pump, the containment's leftover scope) was
	// released: after EndAcked, or at once for a silent or forgotten end,
	// which is never acknowledged.
	Released bool `json:"released,omitempty"`
}

// recordStore keeps records under <state dir>/executions/<id>/.
type recordStore struct{ root string }

func (s recordStore) dir(id string) string { return filepath.Join(s.root, executionsDir, id) }

func (s recordStore) write(r *Record) error {
	dir := s.dir(r.Dispatch.ExecutionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, recordFile), append(data, '\n'))
}

func (s recordStore) read(id string) (*Record, error) {
	data, err := os.ReadFile(filepath.Join(s.dir(id), recordFile))
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("execution record %s: %w", id, err)
	}
	if r.Dispatch.ExecutionID != id {
		return nil, fmt.Errorf("execution record in %s names %q", id, r.Dispatch.ExecutionID)
	}
	return &r, nil
}

// list returns the ids of every execution directory holding a record. A
// directory without one is left from a crash before the first write and is
// skipped.
func (s recordStore) list() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, executionsDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.Contains(e.Name(), quarantineSuffix) {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.dir(e.Name()), recordFile)); err == nil {
			ids = append(ids, e.Name())
		}
	}
	return ids, nil
}

// quarantined returns the ids of the execution directories moved aside
// (<id>.bad, <id>.bad.<n>; Executor.quarantine), so every later start
// leaves them alone too.
func (s recordStore) quarantined() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, executionsDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if i := strings.Index(e.Name(), quarantineSuffix); e.IsDir() && i > 0 && !strings.HasPrefix(e.Name(), ".") {
			ids = append(ids, e.Name()[:i])
		}
	}
	return ids, nil
}

// HostIDs names the machine and the boot a worker runs on.
type HostIDs struct {
	MachineID string
	BootID    string
}

// ReadHostIDs reads /etc/machine-id and the kernel's boot id. Either is
// empty where the host has none; a restarted worker then recovers nothing,
// since it cannot tell a copied state directory from its own.
func ReadHostIDs() HostIDs {
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	return HostIDs{
		MachineID: read("/etc/machine-id"),
		BootID:    read("/proc/sys/kernel/random/boot_id"),
	}
}
