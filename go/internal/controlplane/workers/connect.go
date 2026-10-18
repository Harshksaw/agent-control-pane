package workers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/auth"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ratelimit"
)

// Connecting a machine from the browser (D-029, design
// docs/superpowers/specs/2026-10-17-open-signup-and-browser-connect-design.md
// §4), shaped like the OAuth device flow: ro-worker starts a connect request
// and polls it; a signed-in person approves it by its user code; approval
// issues an ordinary join code, which never leaves the control plane: the
// next poll joins with it, for the worker that started the request, and
// hands that worker its secret. The approval therefore cannot be spent on
// another worker id, such as one the approver already owns. Requests live
// only in memory: a restart loses the pending ones, and the worker is told
// to run its command again.

const (
	// ConnectTTL is how long a connect request waits for a decision.
	ConnectTTL = 15 * time.Minute
	// ConnectPollInterval is how often the worker polls.
	ConnectPollInterval = 3 * time.Second

	maxPendingConnects = 1000
	// Starting requests is limited per IP; looking up unknown user codes,
	// per account and per IP, which makes guessing a live code hopeless.
	maxConnectStarts = 10
	maxConnectMisses = 10
	connectWindow    = 15 * time.Minute
	// maxConnectName bounds the display name shown on the approval page.
	maxConnectName = 128
)

var (
	// ErrConnectNotFound means the request is unknown, expired, or already
	// decided. They are not told apart.
	ErrConnectNotFound = errors.New("connect request is unknown, expired or already decided")
	// ErrConnectRateLimited means the IP has started too many requests lately.
	ErrConnectRateLimited = errors.New("too many connect requests from this address; try again later")
	// ErrConnectLookupLimited means too many unknown user codes were tried.
	ErrConnectLookupLimited = errors.New("too many unknown connect codes; try again later")
	// ErrConnectBusy means too many requests are pending at once.
	ErrConnectBusy = errors.New("too many machines are waiting to connect; try again shortly")
)

// ConnectStatus is what a poll reports.
type ConnectStatus string

const (
	ConnectPending  ConnectStatus = "pending"
	ConnectApproved ConnectStatus = "approved"
	ConnectDenied   ConnectStatus = "denied"
)

// ConnectRequest is what ro-worker sends to start: its own identity, as for
// a join.
type ConnectRequest struct {
	WorkerID     string
	DisplayName  string
	OS           string
	Architecture string
}

// ConnectStarted goes to the worker once. PollToken is never stored; the
// user code is what the person compares on the approval page.
type ConnectStarted struct {
	UserCode  string
	PollToken string
	ExpiresAt time.Time
	Interval  time.Duration
}

// ConnectPoll is a poll's answer. Joined is set once, on the poll that
// joins the worker after approval; its Secret is shown once.
type ConnectPoll struct {
	Status ConnectStatus
	Joined Joined
}

// ConnectInfo is what the approval page shows about the machine.
type ConnectInfo struct {
	UserCode     string
	DisplayName  string
	OS           string
	Architecture string
	IP           string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	// Replaces is set when the asking machine's worker id is already one of
	// the approver's workers: approving gives that worker a new key and
	// disconnects the machine holding the old one. The page must say so,
	// since the id, and the display name above, are the asker's to choose.
	Replaces *ReplacedWorker
}

// ReplacedWorker is the approver's existing worker that an approval re-keys.
type ReplacedWorker struct {
	WorkerID    string
	DisplayName string
}

type connectState int

const (
	statePending connectState = iota
	stateApproving
	stateApproved
	stateJoining
	stateDenied
)

type connectReq struct {
	info     ConnectInfo
	worker   JoinRequest // the requesting machine; Code is set on approval
	pollHash string
	state    connectState
}

// connects holds the pending requests, by user code and by poll token hash.
type connects struct {
	mu     sync.Mutex
	byCode map[string]*connectReq
	byPoll map[string]*connectReq
	starts *ratelimit.Limiter
	misses *ratelimit.Limiter
}

func newConnects() *connects {
	return &connects{
		byCode: map[string]*connectReq{}, byPoll: map[string]*connectReq{},
		starts: ratelimit.New(maxConnectStarts, connectWindow),
		misses: ratelimit.New(maxConnectMisses, connectWindow),
	}
}

// StartConnect opens a connect request for the machine described by req.
func (s *Service) StartConnect(_ context.Context, req ConnectRequest, ip string) (ConnectStarted, error) {
	if !ids.Valid(ids.Worker, req.WorkerID) {
		return ConnectStarted{}, worker.ErrInvalidWorkerID
	}
	if req.OS == "" || req.Architecture == "" {
		return ConnectStarted{}, worker.ErrMissingPlatform
	}
	now := s.clock.Now()
	c := s.connects
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweep(now)
	if len(c.byCode) >= maxPendingConnects {
		return ConnectStarted{}, ErrConnectBusy
	}
	if !c.starts.Reserve(now, ratelimit.IPKey(ip)) {
		return ConnectStarted{}, ErrConnectRateLimited
	}
	code, _ := auth.NewJoinCode()
	for c.byCode[code] != nil {
		code, _ = auth.NewJoinCode()
	}
	poll, pollHash := auth.NewToken(auth.ConnectPollPrefix)
	r := &connectReq{
		info: ConnectInfo{
			UserCode: code, DisplayName: shortName(req.DisplayName), OS: req.OS, Architecture: req.Architecture,
			IP: ip, CreatedAt: now, ExpiresAt: now.Add(ConnectTTL),
		},
		worker: JoinRequest{
			WorkerID: req.WorkerID, DisplayName: shortName(req.DisplayName), OS: req.OS, Architecture: req.Architecture,
		},
		pollHash: string(pollHash),
	}
	c.byCode[code] = r
	c.byPoll[r.pollHash] = r
	s.log.Info("connect request started", slog.String(logging.WorkerID, req.WorkerID), slog.String("ip", ip))
	return ConnectStarted{UserCode: code, PollToken: poll, ExpiresAt: r.info.ExpiresAt, Interval: ConnectPollInterval}, nil
}

// PollConnect reports a request's state to the worker holding its poll
// token. Once approved, the poll joins the worker that started the request
// (Join, with the approval's join code) and returns its secret. A denied or
// joined request ends with the poll that reports it; a join that fails for
// a reason other than ownership leaves the request to be retried.
func (s *Service) PollConnect(ctx context.Context, pollToken, ip string) (ConnectPoll, error) {
	now := s.clock.Now()
	c := s.connects
	c.mu.Lock()
	c.sweep(now)
	r := c.byPoll[string(auth.HashToken(pollToken))]
	if r == nil {
		c.mu.Unlock()
		return ConnectPoll{}, ErrConnectNotFound
	}
	switch r.state {
	case stateDenied:
		c.remove(r)
		c.mu.Unlock()
		return ConnectPoll{Status: ConnectDenied}, nil
	case stateApproved:
		// Joining keeps a parallel poll from joining twice, and the
		// request from being swept, while the join is written.
		r.state = stateJoining
	default:
		c.mu.Unlock()
		return ConnectPoll{Status: ConnectPending}, nil
	}
	req := r.worker
	c.mu.Unlock()

	j, err := s.Join(ctx, req, ip)

	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case errors.Is(err, ErrWorkerOwnedElsewhere):
		c.remove(r)
		return ConnectPoll{}, err
	case err != nil:
		r.state = stateApproved
		return ConnectPoll{}, err
	}
	c.remove(r)
	return ConnectPoll{Status: ConnectApproved, Joined: j}, nil
}

// ConnectInfo returns what the approval page shows about a pending request,
// including whether approving it would re-key one of accountID's workers.
func (s *Service) ConnectInfo(ctx context.Context, accountID, userCode, ip string) (ConnectInfo, error) {
	if accountID == "" {
		return ConnectInfo{}, errNoAccount
	}
	c := s.connects
	c.mu.Lock()
	r, err := c.find(s.clock.Now(), accountID, userCode, ip)
	if err != nil {
		c.mu.Unlock()
		return ConnectInfo{}, err
	}
	info, workerID := r.info, r.worker.WorkerID
	c.mu.Unlock()

	switch v, err := s.Get(ctx, workerID, accountID); {
	case err == nil:
		info.Replaces = &ReplacedWorker{WorkerID: v.Worker.ID, DisplayName: v.Worker.DisplayName}
	case !errors.Is(err, store.ErrNotFound):
		return ConnectInfo{}, fmt.Errorf("read connect request: %w", err)
	}
	return info, nil
}

// ApproveConnect joins the request's machine to accountID: it issues a join
// code for the account, recorded with worker.connect_approved, which the
// worker's next poll receives.
func (s *Service) ApproveConnect(ctx context.Context, accountID, userCode, ip string) error {
	if accountID == "" {
		return errNoAccount
	}
	c := s.connects
	c.mu.Lock()
	r, err := c.find(s.clock.Now(), accountID, userCode, ip)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	// Approving keeps the request from being decided twice, or swept, while
	// the join code is written.
	r.state = stateApproving
	info, workerID := r.info, r.worker.WorkerID
	c.mu.Unlock()

	jc, err := s.issueJoinCode(ctx, accountID, func(joinCodeID string, now time.Time) []events.Event {
		return []events.Event{events.New(events.WorkerConnectApproved, events.SubjectAccount, accountID, now, map[string]any{
			"join_code_id": joinCodeID, "worker_id": workerID, "display_name": info.DisplayName, "ip": info.IP,
		})}
	})

	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		r.state = statePending
		return err
	}
	r.state = stateApproved
	r.worker.Code = jc.Code
	// The worker has the join code's own lifetime to collect it.
	r.info.ExpiresAt = jc.ExpiresAt
	s.log.Info("connect request approved", slog.String("account_id", accountID))
	return nil
}

// DenyConnect refuses a pending request. The worker's next poll says so.
func (s *Service) DenyConnect(_ context.Context, accountID, userCode, ip string) error {
	if accountID == "" {
		return errNoAccount
	}
	c := s.connects
	c.mu.Lock()
	defer c.mu.Unlock()
	r, err := c.find(s.clock.Now(), accountID, userCode, ip)
	if err != nil {
		return err
	}
	r.state = stateDenied
	return nil
}

// find returns the pending request for a user code. Every lookup counts
// against the account and the IP until it finds one, so only misses are
// limited. Callers hold mu.
func (c *connects) find(now time.Time, accountID, userCode, ip string) (*connectReq, error) {
	c.sweep(now)
	keys := []string{"account:" + accountID, ratelimit.IPKey(ip)}
	if !c.misses.Reserve(now, keys...) {
		return nil, ErrConnectLookupLimited
	}
	code, err := auth.NormalizeJoinCode(userCode)
	if err != nil {
		return nil, ErrConnectNotFound
	}
	r := c.byCode[code]
	if r == nil || r.state != statePending {
		return nil, ErrConnectNotFound
	}
	c.misses.Refund(now, keys...)
	return r, nil
}

// sweep drops expired requests, except one being approved or joined.
// Callers hold mu.
func (c *connects) sweep(now time.Time) {
	for _, r := range c.byCode {
		if r.state != stateApproving && r.state != stateJoining && !now.Before(r.info.ExpiresAt) {
			c.remove(r)
		}
	}
}

// remove drops r. Callers hold mu.
func (c *connects) remove(r *connectReq) {
	delete(c.byCode, r.info.UserCode)
	delete(c.byPoll, r.pollHash)
}

// shortName trims a display name to maxConnectName bytes of valid UTF-8.
func shortName(s string) string {
	s = strings.ToValidUTF8(strings.TrimSpace(s), "")
	for len(s) > maxConnectName {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}
