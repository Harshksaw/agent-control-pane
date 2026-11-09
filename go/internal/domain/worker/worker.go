// Package worker models machines that execute work (Workers) and their
// connections to the control plane (Sessions).
//
// A Worker is a stable identity. A Session is one live connection; it is
// disposable process state. Liveness belongs to the session, so "is this
// worker online" means "does it have an open session with a recent
// heartbeat". Future leases bind to sessions, not workers, so a worker that
// reconnects does not silently inherit work its previous session owned.
package worker

import (
	"errors"
	"slices"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// ProtocolV1 is the only worker protocol version the control plane speaks.
const ProtocolV1 = "orchestrator.worker.v1"

// Worker is a registered execution host.
type Worker struct {
	ID          string
	DisplayName string // what the machine reports on every connect; descriptive only, never an identifier
	// Name and Icon belong to the owner (D-032): a hello never writes them,
	// and an upsert sets them only when it creates the worker. Empty means
	// not set.
	Name string
	Icon string // "glyph:colour"; see ParseIcon
	// Tags and Notes belong to the owner too (D-034), and a new worker has
	// none. See NormalizeTags and NormalizeNotes.
	Tags  []string
	Notes string
	// ViewTab and ViewPanel are the owner's last selected tab (a tmux name)
	// and panel on the worker's page (D-078); see CheckView. Empty means
	// not set.
	ViewTab       string
	ViewPanel     string
	OS            string
	Architecture  string
	WorkerVersion string
	Capabilities  Capabilities
	FirstSeenAt   time.Time
	// LastConnectedAt is when the worker last opened a session. Heartbeat
	// freshness lives on the Session, so heartbeats never rewrite this row.
	LastConnectedAt time.Time
}

// Capabilities is what a worker claims it can do. Claims inform scheduling;
// they are not authorization.
type Capabilities struct {
	Agents      []string
	Features    []string
	CPUCount    uint32
	MemoryBytes uint64 // zero when unknown
}

// EndReason records why a session ended.
type EndReason string

// Session end reasons.
const (
	// EndClosedByWorker: the worker closed the connection cleanly (shutdown).
	EndClosedByWorker EndReason = "closed_by_worker"
	// EndDisconnected: the connection broke without a clean close.
	EndDisconnected EndReason = "disconnected"
	// EndHeartbeatTimeout: no heartbeat within the session timeout.
	EndHeartbeatTimeout EndReason = "heartbeat_timeout"
	// EndSuperseded: the same worker opened a newer session.
	EndSuperseded EndReason = "superseded"
	// EndControlPlaneRestart: the control plane restarted and could not know
	// whether the connection survived.
	EndControlPlaneRestart EndReason = "control_plane_restart"
)

// Session is one connection from a worker.
type Session struct {
	ID              string
	WorkerID        string
	ProtocolVersion string
	WorkerVersion   string
	StartedAt       time.Time
	LastHeartbeatAt time.Time
	LastSequence    uint64
	EndedAt         *time.Time
	EndReason       EndReason
}

// Open reports whether the session has not ended.
func (s Session) Open() bool { return s.EndedAt == nil }

// Status is a worker's derived liveness.
type Status string

// Worker statuses.
const (
	StatusOnline  Status = "online"
	StatusOffline Status = "offline"
)

// StatusAt derives a worker's status from its most recent session. A session
// that is open but has not heartbeated within timeout counts as offline even
// before anything has formally ended it, so status is never more optimistic
// than the evidence.
func StatusAt(latest *Session, now time.Time, timeout time.Duration) Status {
	if latest == nil || !latest.Open() {
		return StatusOffline
	}
	if now.Sub(latest.LastHeartbeatAt) > timeout {
		return StatusOffline
	}
	return StatusOnline
}

// Hello-validation errors.
var (
	ErrInvalidWorkerID     = errors.New("worker_id must be an opaque worker_ id")
	ErrMissingPlatform     = errors.New("os and architecture are required")
	ErrMissingVersion      = errors.New("worker_version is required")
	ErrUnsupportedProtocol = errors.New("no mutually supported protocol version")
	// ErrRemoved refuses a hello from a worker its owner removed (D-060).
	// It cannot happen with a live credential but in a race with the
	// removal; joining again restores the worker.
	ErrRemoved = errors.New("the worker was removed by its owner; join it again to bring it back")
)

// Hello is a worker's request to open a session.
type Hello struct {
	WorkerID                  string
	WorkerVersion             string
	SupportedProtocolVersions []string
	OS                        string
	Architecture              string
	DisplayName               string
	Capabilities              Capabilities
}

// Validate checks the hello and returns the protocol version to use.
func (h Hello) Validate(serverVersions []string) (string, error) {
	if !ids.Valid(ids.Worker, h.WorkerID) {
		return "", ErrInvalidWorkerID
	}
	if h.OS == "" || h.Architecture == "" {
		return "", ErrMissingPlatform
	}
	if h.WorkerVersion == "" {
		return "", ErrMissingVersion
	}
	// Server preference order wins.
	for _, v := range serverVersions {
		if slices.Contains(h.SupportedProtocolVersions, v) {
			return v, nil
		}
	}
	return "", ErrUnsupportedProtocol
}
