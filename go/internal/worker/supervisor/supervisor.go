package supervisor

import (
	"context"
	"io"
	"slices"
	"strings"
	"time"
)

// EnvExecutionID is the environment tag every execution process carries.
const EnvExecutionID = "RO_EXECUTION_ID"

// Kind names a containment, as recorded and as shown in the UI.
type Kind string

// Containment kinds.
const (
	KindProcessGroup Kind = "process_group"
	// KindSystemdScope is the containment of SystemdScope (Linux).
	KindSystemdScope Kind = "systemd_scope"
)

// Spec is what to run for one execution.
type Spec struct {
	ExecutionID string
	Path        string
	Args        []string
	Dir         string
	// Env is the agent's complete environment. Start adds the execution
	// tag (and systemd-run the scope's INVOCATION_ID). What a launcher
	// such as systemd-run needs for itself is unset before the agent runs.
	Env    []string
	Stderr io.Writer
	// RuntimeMax is the backstop deadline that holds even if the worker
	// dies, where the containment can enforce one. Zero means none.
	RuntimeMax time.Duration
}

// Handle identifies an execution's processes. It is persisted in the
// execution record, so a restarted worker can find them.
type Handle struct {
	Kind Kind `json:"kind"`
	PID  int  `json:"pid"`
	PGID int  `json:"pgid,omitempty"`
	// Unit and CGroup name a systemd scope and its cgroup.
	Unit   string `json:"unit,omitempty"`
	CGroup string `json:"cgroup,omitempty"`
}

// Process is a started agent process with its protocol pipes.
type Process struct {
	Handle Handle
	Stdin  io.WriteCloser
	Stdout io.ReadCloser

	exited chan struct{}
	err    error
}

// Exited is closed once the agent process itself has exited and been
// reaped. Its descendants may still be running.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// Err is the agent's exit status, valid after Exited is closed.
func (p *Process) Err() error {
	<-p.exited
	return p.err
}

// Termination is the result of a stop.
type Termination struct {
	// Verified is true only when the containment confirmed that nothing of
	// the execution is left.
	Verified bool `json:"verified"`
	// Leftover lists processes seen alive after the stop.
	Leftover []int  `json:"leftover_pids,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// StartError is a failed Start. Termination says what the containment
// verified of the execution's processes after the failure: Verified only
// when it checked that nothing of the execution is left, and Leftover what
// it found alive.
type StartError struct {
	Err         error
	Termination Termination
}

func (e *StartError) Error() string { return e.Err.Error() }
func (e *StartError) Unwrap() error { return e.Err }

// nothingStarted is the StartError of a start that failed before any
// process of the execution existed.
func nothingStarted(err error) *StartError {
	return &StartError{Err: err, Termination: Termination{Verified: true, Detail: "nothing was started"}}
}

// Recovered is what a restarted worker found of an execution an earlier
// worker process ran.
type Recovered struct {
	// Found is true if anything of the execution was still there.
	Found bool
	// TimedOut is true if the backstop deadline had already ended it.
	TimedOut bool
	// Termination is the result of stopping what was found.
	Termination Termination
}

// Containment starts and stops the processes of executions.
type Containment interface {
	Kind() Kind
	// Start launches spec.Path. The returned process belongs to the
	// execution's containment from its first instruction. A failure is a
	// *StartError saying what was verified of anything the attempt left;
	// a caller treats any other error as unverified.
	Start(spec Spec) (*Process, error)
	// Stop ends everything in the execution's containment: SIGTERM, a
	// grace period, SIGKILL, then verification. ctx bounds the whole stop.
	Stop(ctx context.Context, executionID string, h Handle) Termination
	// Recover finds and stops what an earlier worker process left of an
	// execution. h is nil if the earlier process died before recording it.
	Recover(ctx context.Context, executionID string, h *Handle) Recovered
	// Release drops what the containment keeps after an end, such as a
	// failed scope systemd holds for inspection. It is called once the end
	// report is acknowledged. An error means it may not be released yet,
	// and the caller retries later.
	Release(ctx context.Context, executionID string, h *Handle) error
}

// StopTimings bound the steps of a stop. The zero value means the
// defaults.
type StopTimings struct {
	// TermGrace is how long processes get between SIGTERM and SIGKILL.
	TermGrace time.Duration
	// KillWait is how long to wait for SIGKILLed processes to disappear
	// before reporting leftovers.
	KillWait time.Duration
	// Poll is how often to check.
	Poll time.Duration
}

// Default stop timings (design §5).
const (
	DefaultTermGrace = 5 * time.Second
	DefaultKillWait  = 2 * time.Second
	defaultPoll      = 20 * time.Millisecond
)

func (t StopTimings) withDefaults() StopTimings {
	if t.TermGrace <= 0 {
		t.TermGrace = DefaultTermGrace
	}
	if t.KillWait <= 0 {
		t.KillWait = DefaultKillWait
	}
	if t.Poll <= 0 {
		t.Poll = defaultPoll
	}
	return t
}

// TagEnv returns env with any inherited execution tag replaced by id's.
func TagEnv(env []string, executionID string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(kv, EnvExecutionID+"=")
	})
	return append(out, EnvExecutionID+"="+executionID)
}

// waitFor polls cond until it is true, timeout passes or ctx ends.
func waitFor(ctx context.Context, timeout, poll time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return cond()
		}
		select {
		case <-ctx.Done():
		case <-time.After(poll):
		}
	}
}
