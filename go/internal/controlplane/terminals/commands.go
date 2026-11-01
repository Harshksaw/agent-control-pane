package terminals

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
)

// Errors from Commands. A store.ErrNotFound means an unknown worker or
// session, or another account's.
var (
	ErrWorkerOffline     = errors.New("the worker is not connected")
	ErrNotSupported      = errors.New("the worker does not support parallel terminals; update it")
	ErrBusy              = errors.New("a request for this terminal is already in progress")
	ErrLimitReached      = errors.New("the worker already runs as many agents as it allows")
	ErrFolderInUse       = errors.New("an agent is already running in that folder")
	ErrNotLive           = errors.New("that terminal session is not the one to act on")
	ErrAgentNotInstalled = errors.New("that agent is not installed on the worker")
	ErrInvalidDirectory  = errors.New("the folder must be an absolute path or start with ~/")
	// The Home slot (D-046).
	ErrHomeNotSupported = errors.New("the worker cannot run a Home tab; update it")
	ErrHomeExists       = errors.New("the worker already runs a Home tab")
	ErrHomeFolder       = errors.New("the Home tab always runs in the projects root")
	ErrNotAwaiting      = errors.New("that request is not waiting for the owner's answer")
)

const (
	// pendingFor is how long a request waits for the worker before it is
	// forgotten; the browser can then try again.
	pendingFor = 30 * time.Second
	// refusedFor is how long a worker's refusal stays visible.
	refusedFor = 5 * time.Minute
)

// Request kinds and states, as the API shows them.
const (
	KindStart   = "start"
	KindRestart = "restart"
	KindEnd     = "end"

	StatePending = "pending"
	StateRefused = "refused"
	// StateAwaitingOwner is the Home agent's end request while it waits for
	// the owner's answer (D-046).
	StateAwaitingOwner = "awaiting_owner"

	// RequestedByHome marks a request the Home agent made (D-046).
	RequestedByHome = "home"
)

// Request is a browser's request to start or end a terminal session, held in
// memory while the worker carries it out, and for a while after a refusal.
type Request struct {
	ID        string
	Kind      string
	WorkerID  string
	AgentType string
	Directory string
	// SessionID is the session ended or replaced, if any.
	SessionID string
	// TmuxName is the slot; empty for a new one.
	TmuxName string
	State    string
	// Reason and Detail say why the worker refused, in its words.
	Reason string
	Detail string
	At     time.Time
	// Role is store.RoleHome for a start or restart of the Home slot.
	Role string
	// RequestedBy is RequestedByHome for a request the Home agent made,
	// else "": the owner's. HomeSessionID is the Home session that asked,
	// and EndReason its reason for an end, which the owner reads.
	RequestedBy   string
	HomeSessionID string
	EndReason     string

	// creates says that carrying it out adds a live session: a start, or a
	// restart of an ended session. Such requests count against the limit
	// while pending.
	creates bool
}

// Projects is a worker's latest project list (ProjectsReport).
type Projects struct {
	Root      string
	Items     []Project
	Truncated bool
}

// Project is one folder the browser may offer.
type Project struct {
	Path string
	Git  bool
}

// Commands starts and ends terminal sessions on a worker from the browser
// (D-035). It sends SessionStart and SessionEnd through the gateway, records
// who asked in the ledger, and keeps in memory what the API shows while the
// worker works: pending requests, the worker's refusals, and the folders the
// worker offers. A control plane restart forgets them, which costs nothing
// but a request the browser has to send again.
type Commands struct {
	svc *Service
	reg *gateway.Registry
	log *slog.Logger

	mu sync.Mutex
	// requests holds each worker's requests, oldest first. The pointers are
	// private to the map: every read or write of a held request is under mu,
	// and nothing outside mu ever sees one. Callers get copies.
	requests map[string][]*Request
	projects map[string]Projects // worker id -> latest list, while online
	// outcomes holds each worker's finished Home requests, oldest first,
	// for request_status (home.go).
	outcomes map[string][]outcome
	// homeAsks holds when each worker's Home agent last asked to open or
	// end an agent, within the last minute.
	homeAsks map[string][]time.Time
}

func newCommands(svc *Service, reg *gateway.Registry, log *slog.Logger) *Commands {
	return &Commands{svc: svc, reg: reg, log: log, requests: map[string][]*Request{}, projects: map[string]Projects{},
		outcomes: map[string][]outcome{}, homeAsks: map[string][]time.Time{}}
}

// StartNew starts agentType in a new slot on the worker, in directory.
func (c *Commands) StartNew(ctx context.Context, accountID, workerID, agentType, directory string) (Request, error) {
	return c.startNew(ctx, accountID, Request{Kind: KindStart, WorkerID: workerID, AgentType: agentType, Directory: directory})
}

// startNew is StartNew for r, which the Home agent may have asked for.
func (c *Commands) startNew(ctx context.Context, accountID string, r Request) (Request, error) {
	if err := c.svc.checkOwner(ctx, r.WorkerID, accountID); err != nil {
		return Request{}, err
	}
	if err := checkDirectory(r.Directory, true); err != nil {
		return Request{}, err
	}
	live, max, err := c.ready(ctx, accountID, r.WorkerID, r.AgentType)
	if err != nil {
		return Request{}, err
	}
	if err := folderFree(live, r.Directory, ""); err != nil {
		return Request{}, err
	}
	r.creates = true
	return c.send(ctx, accountID, r, "", func() error { return c.belowLimitLocked(r.WorkerID, live, max) })
}

// StartHome starts agentType in the worker's Home slot (D-046): one per
// worker, always in the projects root, which the worker chooses.
func (c *Commands) StartHome(ctx context.Context, accountID, workerID, agentType string) (Request, error) {
	if err := c.svc.checkOwner(ctx, workerID, accountID); err != nil {
		return Request{}, err
	}
	if err := c.homeOnline(workerID); err != nil {
		return Request{}, err
	}
	live, max, err := c.ready(ctx, accountID, workerID, agentType)
	if err != nil {
		return Request{}, err
	}
	for _, s := range live {
		if s.Role == store.RoleHome {
			return Request{}, ErrHomeExists
		}
	}
	r := Request{Kind: KindStart, WorkerID: workerID, AgentType: agentType, TmuxName: HomeTmuxName,
		Role: store.RoleHome, creates: true}
	return c.send(ctx, accountID, r, "", func() error { return c.belowLimitLocked(workerID, live, max) })
}

// belowLimitLocked checks that one more live session keeps the worker
// within max, counting pending requests that add one.
func (c *Commands) belowLimitLocked(workerID string, live []store.TerminalSessionRecord, max uint32) error {
	if max > 0 && len(live)+c.pendingCreatesLocked(workerID) >= int(max) {
		return ErrLimitReached
	}
	return nil
}

// Restart ends sessionID if it is live and starts agentType in its slot, in
// directory or, if empty, the same folder. The same agent and folder restart
// it. An ended session can be started again only if it is the latest in its
// slot.
func (c *Commands) Restart(ctx context.Context, accountID, sessionID, agentType, directory string) (Request, error) {
	rec, err := c.svc.GetOwned(ctx, sessionID, accountID)
	if err != nil {
		return Request{}, err
	}
	if err := checkDirectory(directory, false); err != nil {
		return Request{}, err
	}
	home := rec.Role == store.RoleHome
	if home {
		if directory != "" {
			return Request{}, ErrHomeFolder
		}
		if err := c.homeOnline(rec.WorkerID); err != nil {
			return Request{}, err
		}
	}
	live, max, err := c.ready(ctx, accountID, rec.WorkerID, agentType)
	if err != nil {
		return Request{}, err
	}
	if !rec.Live() {
		latest, err := c.latestIn(ctx, rec)
		if err != nil {
			return Request{}, err
		}
		if latest.ID != rec.ID {
			return Request{}, ErrNotLive
		}
	}
	dir := directory
	if dir == "" {
		dir = rec.WorkspaceDir
	}
	if !home {
		if err := folderFree(live, dir, rec.ID); err != nil {
			return Request{}, err
		}
	}
	// An ended tab may no longer exist on the worker (an extra tab is
	// removed when its agent ends, and none survives a reboot), so starting
	// it again names its folder rather than leaving it to the worker.
	sendDir := directory
	if sendDir == "" && !rec.Live() && !home { // the worker chooses Home's
		sendDir = rec.WorkspaceDir
	}
	creates := !rec.Live()
	r := Request{Kind: KindRestart, WorkerID: rec.WorkerID, AgentType: agentType, Directory: sendDir,
		SessionID: rec.ID, TmuxName: rec.TmuxName, Role: rec.Role, creates: creates}
	replaces := ""
	if rec.Live() {
		replaces = rec.ID
	}
	return c.send(ctx, accountID, r, replaces, func() error {
		if creates {
			return c.belowLimitLocked(rec.WorkerID, live, max)
		}
		return nil
	})
}

// End ends a live session.
func (c *Commands) End(ctx context.Context, accountID, sessionID string) (Request, error) {
	rec, err := c.svc.GetOwned(ctx, sessionID, accountID)
	if err != nil {
		return Request{}, err
	}
	if !rec.Live() {
		return Request{}, ErrNotLive
	}
	if err := c.online(rec.WorkerID); err != nil {
		return Request{}, err
	}
	r := Request{Kind: KindEnd, WorkerID: rec.WorkerID, SessionID: rec.ID, TmuxName: rec.TmuxName}
	return c.send(ctx, accountID, r, "", nil)
}

// Why End all skipped a live session (D-057).
const (
	// SkipBusy: a request for its slot is already pending.
	SkipBusy = "busy"
	// SkipNotLive: it ended while End all was running.
	SkipNotLive = "not_live"
	// SkipWorkerOffline: the worker went offline while End all was running.
	SkipWorkerOffline = "worker_offline"
	// SkipFailed: the end request could not be sent; the log says why.
	SkipFailed = "failed"
)

// Skipped is a live session End all did not end, and why.
type Skipped struct {
	SessionID string
	Reason    string
}

// EndAll ends every live session on the account's worker, the main one
// included, each exactly as End does (D-057). A slot with a request already
// pending is skipped as busy, not failed. A worker that is offline, or
// without parallel terminals, gets nothing. The ledger records the counts
// in worker.end_all_requested, on top of each End's own event.
func (c *Commands) EndAll(ctx context.Context, accountID, workerID string) (ended []Request, skipped []Skipped, err error) {
	if err := c.svc.checkOwner(ctx, workerID, accountID); err != nil {
		return nil, nil, err
	}
	if err := c.online(workerID); err != nil {
		return nil, nil, err
	}
	all, err := c.svc.List(ctx, workerID)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range all {
		if !s.Live() {
			continue
		}
		r, err := c.End(ctx, accountID, s.ID)
		switch {
		case err == nil:
			ended = append(ended, r)
			continue
		case errors.Is(err, ErrBusy):
			skipped = append(skipped, Skipped{SessionID: s.ID, Reason: SkipBusy})
		case errors.Is(err, ErrNotLive):
			skipped = append(skipped, Skipped{SessionID: s.ID, Reason: SkipNotLive})
		case errors.Is(err, ErrWorkerOffline), errors.Is(err, ErrNotSupported):
			skipped = append(skipped, Skipped{SessionID: s.ID, Reason: SkipWorkerOffline})
		case ctx.Err() != nil:
			return ended, skipped, ctx.Err()
		default:
			c.log.Error("end all: a session's end request was not sent", slog.String(logging.WorkerID, workerID),
				slog.String("session_id", s.ID), slog.Any("error", err))
			skipped = append(skipped, Skipped{SessionID: s.ID, Reason: SkipFailed})
		}
	}
	ev := events.New(events.WorkerEndAllRequested, events.SubjectWorker, workerID, c.svc.clock.Now(), map[string]any{
		"account_id": accountID, "ended": len(ended), "skipped": len(skipped),
	})
	// The ends are on their way already, each on the record: a failure here
	// loses only the summary, so the owner still hears what was sent.
	if err := c.svc.store.InTx(ctx, func(tx store.Tx) error { return tx.AppendEvents(ctx, ev) }); err != nil {
		c.log.Error("end all: recording the summary", slog.String(logging.WorkerID, workerID), slog.Any("error", err))
	}
	c.log.Info("end all agents", slog.String(logging.WorkerID, workerID), slog.Int("ended", len(ended)), slog.Int("skipped", len(skipped)))
	return ended, skipped, nil
}

// Requests returns the worker's pending requests and recent refusals,
// oldest first.
func (c *Commands) Requests(workerID string) []Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked(workerID)
	out := make([]Request, 0, len(c.requests[workerID]))
	for _, r := range c.requests[workerID] {
		out = append(out, *r)
	}
	return out
}

// Projects returns the worker's latest project list, while it is online.
func (c *Commands) Projects(workerID string) (Projects, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.projects[workerID]
	return p, ok
}

// ready checks that the worker is online with parallel terminals and has
// agentType installed, and returns its live sessions and its limit.
func (c *Commands) ready(ctx context.Context, accountID, workerID, agentType string) ([]store.TerminalSessionRecord, uint32, error) {
	if err := c.online(workerID); err != nil {
		return nil, 0, err
	}
	w, err := c.svc.store.GetWorker(ctx, workerID, accountID)
	if err != nil {
		return nil, 0, err
	}
	if agentType == "" || !slices.Contains(w.Worker.Capabilities.Agents, agentType) {
		return nil, 0, fmt.Errorf("%w: %q", ErrAgentNotInstalled, agentType)
	}
	all, err := c.svc.List(ctx, workerID)
	if err != nil {
		return nil, 0, err
	}
	var live []store.TerminalSessionRecord
	for _, s := range all {
		if s.Live() {
			live = append(live, s)
		}
	}
	_, _, max := c.reg.Terminals(workerID)
	return live, max, nil
}

func (c *Commands) online(workerID string) error {
	connected, parallel, _ := c.reg.Terminals(workerID)
	switch {
	case !connected:
		return ErrWorkerOffline
	case !parallel:
		return ErrNotSupported
	}
	return nil
}

// latestIn returns the latest session in rec's slot: the live one if there
// is one, else the one that ended last. Start times can tie, so they do not
// decide.
func (c *Commands) latestIn(ctx context.Context, rec store.TerminalSessionRecord) (store.TerminalSessionRecord, error) {
	all, err := c.svc.List(ctx, rec.WorkerID)
	if err != nil {
		return store.TerminalSessionRecord{}, err
	}
	latest := rec
	for _, s := range all {
		switch {
		case s.TmuxName != rec.TmuxName:
		case s.Live():
			return s, nil
		case s.EndedAt.After(*latest.EndedAt):
			latest = s
		}
	}
	return latest, nil
}

// send records r as pending, writes the ledger event and sends the command.
// check runs under the lock, after the busy check, for limits that depend on
// other pending requests. replaces is the live session a restart ends.
//
// The map gets its own copy of r. Once the command is on its way the worker
// may refuse it, and refused updates that copy under the lock while send is
// still running; send works on, and returns, r as it was sent.
//
// A request the Home agent made comes with the id the worker gave it, which
// must not name a request the control plane already holds.
func (c *Commands) send(ctx context.Context, accountID string, r Request, replaces string, check func() error) (Request, error) {
	now := c.svc.clock.Now()
	if r.ID == "" {
		r.ID = ids.NewAt(ids.TerminalRequest, now)
	}
	r.State, r.At = StatePending, now
	c.mu.Lock()
	c.expireLocked(r.WorkerID)
	if c.busyLocked(r.WorkerID, r.TmuxName) || c.knownLocked(r.WorkerID, r.ID) {
		c.mu.Unlock()
		return Request{}, ErrBusy
	}
	if check != nil {
		if err := check(); err != nil {
			c.mu.Unlock()
			return Request{}, err
		}
	}
	held := r
	c.requests[r.WorkerID] = append(c.requests[r.WorkerID], &held)
	c.mu.Unlock()

	var msg *workerv1.ControlPlaneMessage
	var ev events.Event
	switch r.Kind {
	case KindEnd:
		msg = &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionEnd{SessionEnd: &workerv1.SessionEnd{
			RequestId: r.ID, SessionId: r.SessionID,
		}}}
		ev = events.New(events.TerminalSessionEndRequested, events.SubjectTerminalSession, r.SessionID, now,
			map[string]any{"account_id": accountID, "request_id": r.ID})
	default:
		start := &workerv1.SessionStart{
			RequestId: r.ID, AgentType: r.AgentType, TmuxName: r.TmuxName, ReplacesSessionId: replaces, Directory: r.Directory,
		}
		if r.Role == store.RoleHome {
			start.Role = workerv1.SessionRole_SESSION_ROLE_HOME
		}
		msg = &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_SessionStart{SessionStart: start}}
		ev = events.New(events.TerminalSessionStartRequested, events.SubjectWorker, r.WorkerID, now, map[string]any{
			"account_id": accountID, "request_id": r.ID, "agent_type": r.AgentType, "directory": r.Directory,
			"tmux_name": r.TmuxName, "replaces_session_id": replaces,
		})
		if r.Role != "" {
			ev.Payload["role"] = r.Role
		}
	}
	if r.RequestedBy != "" {
		ev.Payload["requested_by"], ev.Payload["home_session_id"] = r.RequestedBy, r.HomeSessionID
	}
	// The request is on the record before it reaches the worker.
	err := c.svc.store.InTx(ctx, func(tx store.Tx) error { return tx.AppendEvents(ctx, ev) })
	if err == nil {
		err = c.reg.Send(r.WorkerID, msg)
		switch {
		case errors.Is(err, gateway.ErrWorkerOffline):
			err = ErrWorkerOffline
		case errors.Is(err, gateway.ErrFeatureNotNegotiated):
			err = ErrNotSupported
		}
	}
	if err != nil {
		c.forget(r.WorkerID, r.ID)
		return Request{}, err
	}
	c.log.Info("terminal request sent", slog.String(logging.WorkerID, r.WorkerID), slog.String("request_id", r.ID),
		slog.String("kind", r.Kind), slog.String("agent_type", r.AgentType), slog.String("tmux_name", r.TmuxName),
		slog.String("requested_by", r.RequestedBy))
	return r, nil
}

// busyLocked reports a pending request for the slot (or, for a new slot,
// another pending new slot).
func (c *Commands) busyLocked(workerID, tmuxName string) bool {
	for _, r := range c.requests[workerID] {
		if r.State == StatePending && r.TmuxName == tmuxName {
			return true
		}
	}
	return false
}

// pendingCreatesLocked counts pending requests that will add a live session.
func (c *Commands) pendingCreatesLocked(workerID string) int {
	n := 0
	for _, r := range c.requests[workerID] {
		if r.State == StatePending && r.creates {
			n++
		}
	}
	return n
}

func (c *Commands) expireLocked(workerID string) {
	now := c.svc.clock.Now()
	c.requests[workerID] = slices.DeleteFunc(c.requests[workerID], func(r *Request) bool {
		switch r.State {
		case StatePending:
			if now.Sub(r.At) <= pendingFor {
				return false
			}
			r.Detail = "the worker did not report it done within 30 seconds; list_agents shows whether it happened"
			c.finishedLocked(r, homeRefused, "no_answer", "")
			return true
		case StateAwaitingOwner:
			if now.Sub(r.At) <= confirmFor {
				return false
			}
			c.log.Info("the owner did not answer the Home agent's end request", slog.String(logging.WorkerID, workerID),
				slog.String("request_id", r.ID), slog.String(logging.TerminalSessionID, r.SessionID))
			c.finishedLocked(r, homeExpired, "", "")
			return true
		}
		return now.Sub(r.At) > refusedFor
	})
	c.pruneOutcomesLocked(workerID)
	if len(c.requests[workerID]) == 0 {
		delete(c.requests, workerID)
	}
}

func (c *Commands) forget(workerID, requestID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests[workerID] = slices.DeleteFunc(c.requests[workerID], func(r *Request) bool { return r.ID == requestID })
}

// announced clears the start that a worker's announce carried out, which
// started sessionID.
func (c *Commands) announced(workerID, requestID, sessionID string) {
	if requestID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests[workerID] = slices.DeleteFunc(c.requests[workerID], func(r *Request) bool {
		if r.ID != requestID {
			return false
		}
		c.finishedLocked(r, homeDone, "", sessionID)
		return true
	})
}

// exited clears ends of sessionID, pending or waiting for the owner: the
// agent has ended either way.
func (c *Commands) exited(workerID, sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests[workerID] = slices.DeleteFunc(c.requests[workerID], func(r *Request) bool {
		if r.Kind != KindEnd || r.SessionID != sessionID || (r.State != StatePending && r.State != StateAwaitingOwner) {
			return false
		}
		c.finishedLocked(r, homeDone, "", sessionID)
		return true
	})
}

// refused records a worker's refusal against its request and in the ledger.
func (c *Commands) refused(ctx context.Context, workerID string, m *workerv1.SessionCommandRefused) {
	now := c.svc.clock.Now()
	reason := strings.ToLower(strings.TrimPrefix(m.GetReason().String(), "REASON_"))
	c.mu.Lock()
	for _, r := range c.requests[workerID] {
		if r.ID == m.GetRequestId() && r.State == StatePending {
			r.State, r.Reason, r.Detail, r.At = StateRefused, reason, m.GetDetail(), now
			c.finishedLocked(r, homeRefused, reason, "")
		}
	}
	c.mu.Unlock()
	err := c.svc.store.InTx(ctx, func(tx store.Tx) error {
		return tx.AppendEvents(ctx, events.New(events.TerminalSessionCommandRefused, events.SubjectWorker, workerID, now,
			map[string]any{"request_id": m.GetRequestId(), "reason": reason}))
	})
	if err != nil {
		c.log.Error("record a refused terminal request", slog.String(logging.WorkerID, workerID), slog.Any("error", err))
	}
	c.log.Info("worker refused a terminal request", slog.String(logging.WorkerID, workerID),
		slog.String("request_id", m.GetRequestId()), slog.String("reason", reason), slog.String("detail", m.GetDetail()))
}

// reported keeps the worker's latest project list.
func (c *Commands) reported(workerID string, m *workerv1.ProjectsReport) {
	p := Projects{Root: m.GetRoot(), Truncated: m.GetTruncated()}
	for _, it := range m.GetProjects() {
		p.Items = append(p.Items, Project{Path: it.GetPath(), Git: it.GetGit()})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.projects[workerID] = p
}

// gone forgets what the worker's connection reported. Pending requests stay
// until they expire: the worker may carry them out after it reconnects.
func (c *Commands) gone(workerID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.projects, workerID)
}

// checkDirectory accepts an absolute path or one starting with "~/";
// required says whether it may be empty.
func checkDirectory(dir string, required bool) error {
	switch {
	case dir == "":
		if required {
			return ErrInvalidDirectory
		}
		return nil
	case len(dir) > 4096 || strings.ContainsFunc(dir, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return ErrInvalidDirectory
	case dir == "~" || strings.HasPrefix(dir, "~/") || filepath.IsAbs(dir):
		return nil
	}
	return ErrInvalidDirectory
}

// folderFree checks dir against the folders of live sessions other than
// except. Only an absolute dir can be compared here; the worker checks
// every folder again after resolving it. The Home slot is left out: it runs
// in the projects root, which holds every project (D-046).
func folderFree(live []store.TerminalSessionRecord, dir, except string) error {
	if !filepath.IsAbs(dir) {
		return nil
	}
	dir = filepath.Clean(dir)
	for _, s := range live {
		if s.ID != except && s.Role != store.RoleHome && s.WorkspaceDir != "" && overlaps(filepath.Clean(s.WorkspaceDir), dir) {
			return fmt.Errorf("%w: %s runs in %s", ErrFolderInUse, s.AgentType, s.WorkspaceDir)
		}
	}
	return nil
}

func overlaps(a, b string) bool { return within(a, b) || within(b, a) }

func within(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
