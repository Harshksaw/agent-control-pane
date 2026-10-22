package workers_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/auth"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

func connectReq(workerID string) workers.ConnectRequest {
	return workers.ConnectRequest{WorkerID: workerID, DisplayName: "laptop", OS: "darwin", Architecture: "arm64"}
}

func (f fixture) startConnect(t *testing.T, workerID string) workers.ConnectStarted {
	t.Helper()
	s, err := f.svc.StartConnect(context.Background(), connectReq(workerID), testIP)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f fixture) poll(t *testing.T, token string) workers.ConnectPoll {
	t.Helper()
	p, err := f.svc.PollConnect(context.Background(), token, testIP)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The whole flow: start, pending, look at it, approve, collect the join code
// once, join with it.
func TestConnectApprovedEndsInAJoin(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := ids.New(ids.Worker)
	s := f.startConnect(t, id)
	if len(s.UserCode) != 9 || s.UserCode[4] != '-' || !strings.HasPrefix(s.PollToken, auth.ConnectPollPrefix) ||
		s.Interval != workers.ConnectPollInterval || !s.ExpiresAt.Equal(f.clock.Now().Add(workers.ConnectTTL)) {
		t.Fatalf("started = %+v", s)
	}
	if p := f.poll(t, s.PollToken); p.Status != workers.ConnectPending || p.Joined.Secret != "" {
		t.Errorf("first poll = %+v, want pending with no code", p)
	}

	// A person types the code the way people do.
	typed := strings.ToLower(strings.ReplaceAll(s.UserCode, "-", " "))
	info, err := f.svc.ConnectInfo(ctx, testAccount, typed, "198.51.100.4")
	if err != nil {
		t.Fatal(err)
	}
	if info.DisplayName != "laptop" || info.OS != "darwin" || info.Architecture != "arm64" || info.IP != testIP || info.UserCode != s.UserCode {
		t.Errorf("info = %+v", info)
	}
	if err := f.svc.ApproveConnect(ctx, testAccount, s.UserCode, "198.51.100.4"); err != nil {
		t.Fatal(err)
	}
	// Decided once.
	if err := f.svc.ApproveConnect(ctx, testAccount, s.UserCode, "198.51.100.4"); !errors.Is(err, workers.ErrConnectNotFound) {
		t.Errorf("second approve: err = %v, want ErrConnectNotFound", err)
	}
	if err := f.svc.DenyConnect(ctx, testAccount, s.UserCode, "198.51.100.4"); !errors.Is(err, workers.ErrConnectNotFound) {
		t.Errorf("deny after approve: err = %v, want ErrConnectNotFound", err)
	}

	// The poll joins the machine that asked, and hands it its secret once.
	p := f.poll(t, s.PollToken)
	if p.Status != workers.ConnectApproved || p.Joined.WorkerID != id || p.Joined.AccountID != testAccount ||
		!f.liveCredential(t, p.Joined.Secret) {
		t.Fatalf("poll after approve = %+v, want approved and joined as %s", p, id)
	}
	if _, err := f.svc.PollConnect(context.Background(), s.PollToken, testIP); !errors.Is(err, workers.ErrConnectNotFound) {
		t.Errorf("poll after collecting: err = %v, want ErrConnectNotFound", err)
	}
	if got := f.eventTypes(t, id); !slices.Contains(got, events.WorkerJoined) {
		t.Errorf("worker events = %v, want worker.joined", got)
	}
	evts, _ := f.store.ListEventsUnscoped(ctx, events.SubjectAccount, testAccount)
	if len(evts) != 1 || evts[0].Type != events.WorkerConnectApproved || evts[0].Payload["display_name"] != "laptop" ||
		evts[0].Payload["ip"] != testIP || evts[0].Payload["join_code_id"] == "" || evts[0].Payload["worker_id"] != id {
		t.Errorf("account events = %+v, want one worker.connect_approved", evts)
	}
}

func TestConnectDenied(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := f.startConnect(t, ids.New(ids.Worker))
	if err := f.svc.DenyConnect(ctx, testAccount, s.UserCode, testIP); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ApproveConnect(ctx, testAccount, s.UserCode, testIP); !errors.Is(err, workers.ErrConnectNotFound) {
		t.Errorf("approve after deny: err = %v, want ErrConnectNotFound", err)
	}
	if p := f.poll(t, s.PollToken); p.Status != workers.ConnectDenied || p.Joined.Secret != "" {
		t.Errorf("poll after deny = %+v, want denied", p)
	}
	if _, err := f.svc.PollConnect(context.Background(), s.PollToken, testIP); !errors.Is(err, workers.ErrConnectNotFound) {
		t.Errorf("poll after denied was reported: err = %v, want ErrConnectNotFound", err)
	}
}

func TestConnectExpires(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := f.startConnect(t, ids.New(ids.Worker))
	f.clock.Advance(workers.ConnectTTL)
	if _, err := f.svc.PollConnect(context.Background(), s.PollToken, testIP); !errors.Is(err, workers.ErrConnectNotFound) {
		t.Errorf("poll after expiry: err = %v, want ErrConnectNotFound", err)
	}
	if err := f.svc.ApproveConnect(ctx, testAccount, s.UserCode, testIP); !errors.Is(err, workers.ErrConnectNotFound) {
		t.Errorf("approve after expiry: err = %v, want ErrConnectNotFound", err)
	}
}

// Approved near the end of the request's life, the worker still has the
// join code's lifetime to collect it.
func TestConnectApprovedLateCanStillBeCollected(t *testing.T) {
	f := setup(t)
	s := f.startConnect(t, ids.New(ids.Worker))
	f.clock.Advance(workers.ConnectTTL - 1)
	if err := f.svc.ApproveConnect(context.Background(), testAccount, s.UserCode, testIP); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(workers.ConnectPollInterval)
	if p := f.poll(t, s.PollToken); p.Status != workers.ConnectApproved || p.Joined.Secret == "" {
		t.Errorf("poll = %+v, want approved and joined", p)
	}
}

func TestConnectStartChecksAndLimits(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.svc.StartConnect(ctx, connectReq("wrk_nope"), testIP); !errors.Is(err, worker.ErrInvalidWorkerID) {
		t.Errorf("bad worker id: err = %v", err)
	}
	r := connectReq(ids.New(ids.Worker))
	r.OS = ""
	if _, err := f.svc.StartConnect(ctx, r, testIP); !errors.Is(err, worker.ErrMissingPlatform) {
		t.Errorf("no OS: err = %v", err)
	}
	r = connectReq(ids.New(ids.Worker))
	r.DisplayName = strings.Repeat("é", 200)
	s, err := f.svc.StartConnect(ctx, r, testIP)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := f.svc.ConnectInfo(ctx, testAccount, s.UserCode, testIP)
	if len(info.DisplayName) > 128 || !strings.HasPrefix(r.DisplayName, info.DisplayName) {
		t.Errorf("display name kept as %d bytes, want at most 128 of the original", len(info.DisplayName))
	}

	for i := 1; i < 10; i++ {
		if _, err := f.svc.StartConnect(ctx, connectReq(ids.New(ids.Worker)), testIP); err != nil {
			t.Fatalf("start %d: %v", i+1, err)
		}
	}
	if _, err := f.svc.StartConnect(ctx, connectReq(ids.New(ids.Worker)), testIP); !errors.Is(err, workers.ErrConnectRateLimited) {
		t.Errorf("11th start from one IP: err = %v, want ErrConnectRateLimited", err)
	}
	if _, err := f.svc.StartConnect(ctx, connectReq(ids.New(ids.Worker)), "198.51.100.9"); err != nil {
		t.Errorf("another IP: %v", err)
	}
}

func TestConnectBusy(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for i := range 1000 {
		ip := fmt.Sprintf("10.%d.%d.1", i/250, i%250)
		if _, err := f.svc.StartConnect(ctx, connectReq(ids.New(ids.Worker)), ip); err != nil {
			t.Fatalf("start %d: %v", i+1, err)
		}
	}
	if _, err := f.svc.StartConnect(ctx, connectReq(ids.New(ids.Worker)), "198.51.100.9"); !errors.Is(err, workers.ErrConnectBusy) {
		t.Errorf("start beyond the cap: err = %v, want ErrConnectBusy", err)
	}
	f.clock.Advance(workers.ConnectTTL)
	if _, err := f.svc.StartConnect(ctx, connectReq(ids.New(ids.Worker)), "198.51.100.9"); err != nil {
		t.Errorf("start once the old ones expired: %v", err)
	}
}

// Guessing user codes is limited per account and per IP; a hit is not
// counted.
func TestConnectGuessingIsLimited(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.addAccount(t, "acct_other")
	s := f.startConnect(t, ids.New(ids.Worker))
	for range 5 {
		if _, err := f.svc.ConnectInfo(ctx, testAccount, s.UserCode, "203.0.113.1"); err != nil {
			t.Fatalf("a real code: %v", err)
		}
	}
	for i := range 10 {
		if _, err := f.svc.ConnectInfo(ctx, testAccount, "ZZZZ-ZZZZ", fmt.Sprintf("203.0.113.%d", i+1)); !errors.Is(err, workers.ErrConnectNotFound) {
			t.Fatalf("guess %d: err = %v, want ErrConnectNotFound", i+1, err)
		}
	}
	// The account is spent, from any IP, even for a real code...
	if _, err := f.svc.ConnectInfo(ctx, testAccount, s.UserCode, "198.51.100.200"); !errors.Is(err, workers.ErrConnectLookupLimited) {
		t.Errorf("account after 10 misses: err = %v, want ErrConnectLookupLimited", err)
	}
	if err := f.svc.ApproveConnect(ctx, testAccount, s.UserCode, "198.51.100.200"); !errors.Is(err, workers.ErrConnectLookupLimited) {
		t.Errorf("approve after 10 misses: err = %v, want ErrConnectLookupLimited", err)
	}
	// ...and so is an IP, for any account.
	for i := range 10 {
		_, _ = f.svc.ConnectInfo(ctx, fmt.Sprintf("acct_guess%d", i), "not a code", "198.51.100.77")
	}
	if _, err := f.svc.ConnectInfo(ctx, "acct_other", s.UserCode, "198.51.100.77"); !errors.Is(err, workers.ErrConnectLookupLimited) {
		t.Errorf("IP after 10 misses: err = %v, want ErrConnectLookupLimited", err)
	}
	if _, err := f.svc.ConnectInfo(ctx, "acct_other", s.UserCode, "198.51.100.78"); err != nil {
		t.Errorf("the other account from a fresh IP: %v", err)
	}
}

// Parallel approvals of one request: exactly one wins, and one join code is
// made.
func TestConnectApprovedOnce(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := f.startConnect(t, ids.New(ids.Worker))
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 8 {
		wg.Go(func() {
			if err := f.svc.ApproveConnect(ctx, testAccount, s.UserCode, testIP); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	evts, _ := f.store.ListEventsUnscoped(ctx, events.SubjectAccount, testAccount)
	if wins != 1 || len(evts) != 1 {
		t.Errorf("%d approvals won, %d events; want 1 and 1", wins, len(evts))
	}
}

func TestConnectNeedsAnAccount(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := f.startConnect(t, ids.New(ids.Worker))
	if err := f.svc.ApproveConnect(ctx, "", s.UserCode, testIP); err == nil {
		t.Error("approved without an account")
	}
	if p := f.poll(t, s.PollToken); p.Status != workers.ConnectPending {
		t.Errorf("poll = %+v, want still pending", p)
	}
}

// CodeRabbit on #54: an approval must not be spendable on another worker id,
// such as one the approver already owns, which would rotate that worker's
// key to whoever asked. The join code never leaves the control plane, and
// the poll joins only the machine that started the request.
func TestConnectApprovalIsBoundToTheRequestingWorker(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	owned := ids.New(ids.Worker)
	j, err := f.svc.Join(ctx, joinReq(f.code(t, testAccount).Code, owned), testIP)
	if err != nil {
		t.Fatal(err)
	}

	// A request naming the owned worker says, on the approval page, that it
	// would re-key it; the display name is the asker's to choose.
	pose, err := f.svc.StartConnect(ctx, workers.ConnectRequest{WorkerID: owned, DisplayName: "new laptop", OS: "linux", Architecture: "amd64"}, testIP)
	if err != nil {
		t.Fatal(err)
	}
	info, err := f.svc.ConnectInfo(ctx, testAccount, pose.UserCode, testIP)
	if err != nil || info.Replaces == nil || info.Replaces.WorkerID != owned || info.Replaces.DisplayName != "build box" {
		t.Errorf("info for a request naming an owned worker = %+v, %v; want Replaces set to it", info.Replaces, err)
	}

	stranger := ids.New(ids.Worker)
	s := f.startConnect(t, stranger)
	if info, err := f.svc.ConnectInfo(ctx, testAccount, s.UserCode, testIP); err != nil || info.Replaces != nil {
		t.Errorf("info for a new machine: Replaces = %+v, %v; want nil", info.Replaces, err)
	}
	if err := f.svc.ApproveConnect(ctx, testAccount, s.UserCode, testIP); err != nil {
		t.Fatal(err)
	}
	p := f.poll(t, s.PollToken)
	if p.Joined.WorkerID != stranger {
		t.Fatalf("the approval joined %s, want the requesting worker %s", p.Joined.WorkerID, stranger)
	}
	if !f.liveCredential(t, j.Secret) {
		t.Error("the owned worker's key was rotated by someone else's approval")
	}
}

// A machine already owned by another account is refused, and the request
// ends.
func TestConnectRefusesAWorkerOwnedElsewhere(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.addAccount(t, "acct_other")
	id := ids.New(ids.Worker)
	if _, err := f.svc.Join(ctx, joinReq(f.code(t, "acct_other").Code, id), testIP); err != nil {
		t.Fatal(err)
	}
	s := f.startConnect(t, id)
	if err := f.svc.ApproveConnect(ctx, testAccount, s.UserCode, testIP); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PollConnect(ctx, s.PollToken, testIP); !errors.Is(err, workers.ErrWorkerOwnedElsewhere) {
		t.Errorf("poll: err = %v, want ErrWorkerOwnedElsewhere", err)
	}
	if _, err := f.svc.PollConnect(ctx, s.PollToken, testIP); !errors.Is(err, workers.ErrConnectNotFound) {
		t.Errorf("poll again: err = %v, want ErrConnectNotFound", err)
	}
}

// Parallel polls after approval join once.
func TestConnectJoinsOnce(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	s := f.startConnect(t, ids.New(ids.Worker))
	if err := f.svc.ApproveConnect(ctx, testAccount, s.UserCode, testIP); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	secrets := 0
	for range 8 {
		wg.Go(func() {
			if p, err := f.svc.PollConnect(ctx, s.PollToken, testIP); err == nil && p.Joined.Secret != "" {
				mu.Lock()
				secrets++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if secrets != 1 {
		t.Errorf("%d polls got a secret, want 1", secrets)
	}
}
