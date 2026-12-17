package updates_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/updates"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
)

// answerInstall makes the fake worker answer each install: taken (then, if
// end is set, ended with it) or refused with reason.
func (r *rig) answerInstall(accepted bool, reason string, end workerv1.UsageReaderStatus_State) {
	r.conns.onInstall = func(in *workerv1.UsageReaderInstall) {
		go func() {
			st := &workerv1.UsageReaderStatus{
				RequestId: in.GetRequestId(), State: workerv1.UsageReaderStatus_STATE_IDLE, OfferedVersion: "0.9.27",
				NpmAvailable: accepted, Refused: !accepted, Reason: reason,
			}
			if accepted {
				st.State = workerv1.UsageReaderStatus_STATE_INSTALLING
			}
			r.svc.UsageReaderStatus(context.Background(), 7, "worker_1", st)
			if accepted && end != workerv1.UsageReaderStatus_STATE_UNSPECIFIED {
				// The end follows the answer, as on a worker.
				time.Sleep(10 * time.Millisecond)
				fin := &workerv1.UsageReaderStatus{RequestId: in.GetRequestId(), State: end, OfferedVersion: "0.9.27", NpmAvailable: true}
				if end == workerv1.UsageReaderStatus_STATE_INSTALLED {
					fin.InstalledVersion = "0.9.27"
				} else {
					fin.Reason = "npm failed (exit code 1); the worker's log has its output"
				}
				r.svc.UsageReaderStatus(context.Background(), 7, "worker_1", fin)
			}
		}()
	}
}

// waitEvents waits until n events are recorded.
func (r *rig) waitEvents(t *testing.T, n int) []recorded {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := r.events()
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestInstallUsageReaderIsTakenAndItsEndRecorded(t *testing.T) {
	r := newRig(t, time.Second)
	if info := r.svc.Reader("worker_1"); info == nil || info.State != updates.ReaderUnknown {
		t.Fatalf("before any status: %+v", info)
	}
	r.answerInstall(true, "", workerv1.UsageReaderStatus_STATE_INSTALLED)
	id, err := r.svc.InstallUsageReader(context.Background(), "acct_1", "worker_1")
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || len(r.conns.installs) != 1 || r.conns.installs[0].GetRequestId() != id {
		t.Fatalf("id %q, sent %v", id, r.conns.installs)
	}
	got := r.waitEvents(t, 2)
	if len(got) != 2 || got[0].typ != events.WorkerUsageReaderInstallRequested || got[0].requestID != id || got[0].accountID != "acct_1" ||
		got[1].typ != events.WorkerUsageReaderInstallEnded || got[1].requestID != id || got[1].accountID != "acct_1" ||
		got[1].extra["outcome"] != "installed" {
		t.Fatalf("recorded %+v", got)
	}
	info := r.svc.Reader("worker_1")
	if info == nil || info.State != updates.ReaderInstalled || info.InstalledVersion != "0.9.27" || info.Reason != "" {
		t.Fatalf("after the end: %+v", info)
	}

	// The worker reports the same end again on its next connection: one
	// ended event per install.
	r.svc.UsageReaderStatus(context.Background(), 8, "worker_1", &workerv1.UsageReaderStatus{
		RequestId: id, State: workerv1.UsageReaderStatus_STATE_INSTALLED, InstalledVersion: "0.9.27",
	})
	time.Sleep(50 * time.Millisecond)
	if n := len(r.events()); n != 2 {
		t.Fatalf("recorded %d events, want 2", n)
	}
}

func TestInstallUsageReaderFailureIsShown(t *testing.T) {
	r := newRig(t, time.Second)
	r.answerInstall(true, "", workerv1.UsageReaderStatus_STATE_FAILED)
	if _, err := r.svc.InstallUsageReader(context.Background(), "acct_1", "worker_1"); err != nil {
		t.Fatal(err)
	}
	got := r.waitEvents(t, 2)
	if len(got) != 2 || got[1].extra["outcome"] != "failed" {
		t.Fatalf("recorded %+v", got)
	}
	if info := r.svc.Reader("worker_1"); info.State != updates.ReaderFailed || info.Reason == "" {
		t.Fatalf("status %+v, want failed with its reason", info)
	}
}

func TestInstallUsageReaderRefusalKeepsTheStatus(t *testing.T) {
	r := newRig(t, time.Second)
	r.svc.UsageReaderStatus(context.Background(), 7, "worker_1", &workerv1.UsageReaderStatus{
		State: workerv1.UsageReaderStatus_STATE_IDLE, OfferedVersion: "0.9.27",
	})
	r.answerInstall(false, "npm is not on this machine's PATH; install Node.js there first", 0)
	_, err := r.svc.InstallUsageReader(context.Background(), "acct_1", "worker_1")
	var refused *updates.ReaderInstallRefusedError
	if !errors.As(err, &refused) || refused.Reason != "npm is not on this machine's PATH; install Node.js there first" {
		t.Fatalf("err = %v, want the worker's refusal", err)
	}
	if info := r.svc.Reader("worker_1"); info.State != updates.ReaderIdle || info.Reason != "" {
		t.Fatalf("status %+v: a refusal must not change it", info)
	}
	if got := r.events(); len(got) != 1 || got[0].typ != events.WorkerUsageReaderInstallRequested || got[0].extra["version"] != "0.9.27" {
		t.Fatalf("recorded %+v, want only the request, with the offered version", got)
	}
}

func TestInstallUsageReaderEndAsTheFirstAnswerIsTakenAndRecorded(t *testing.T) {
	// The INSTALLING answer was lost (a full queue) and a quick npm ended
	// first: the end answers the request, as taken, and is recorded.
	r := newRig(t, time.Second)
	r.conns.onInstall = func(in *workerv1.UsageReaderInstall) {
		go r.svc.UsageReaderStatus(context.Background(), 7, "worker_1", &workerv1.UsageReaderStatus{
			RequestId: in.GetRequestId(), State: workerv1.UsageReaderStatus_STATE_INSTALLED, InstalledVersion: "0.9.27",
		})
	}
	id, err := r.svc.InstallUsageReader(context.Background(), "acct_1", "worker_1")
	if err != nil {
		t.Fatalf("err = %v, want taken", err)
	}
	got := r.waitEvents(t, 2)
	if len(got) != 2 || got[1].typ != events.WorkerUsageReaderInstallEnded || got[1].requestID != id {
		t.Fatalf("recorded %+v", got)
	}
	if info := r.svc.Reader("worker_1"); info.State != updates.ReaderInstalled {
		t.Fatalf("status %+v", info)
	}
}

func TestLateRefusalIsNotKept(t *testing.T) {
	// A refusal that arrives after its request timed out changes nothing.
	r := newRig(t, time.Second)
	r.svc.UsageReaderStatus(context.Background(), 7, "worker_1", &workerv1.UsageReaderStatus{
		State: workerv1.UsageReaderStatus_STATE_FAILED, Reason: "npm took longer than 3m0s",
	})
	r.svc.UsageReaderStatus(context.Background(), 7, "worker_1", &workerv1.UsageReaderStatus{
		RequestId: "ureq_late", State: workerv1.UsageReaderStatus_STATE_FAILED, Refused: true, Reason: "an install is already running",
	})
	if info := r.svc.Reader("worker_1"); info.Reason != "npm took longer than 3m0s" {
		t.Fatalf("status %+v: the refusal replaced it", info)
	}
}

func TestInstallUsageReaderRefusedBeforeSending(t *testing.T) {
	for name, tc := range map[string]struct {
		account string
		setup   func(*rig)
		want    error
	}{
		"another account's worker": {account: "acct_2", want: store.ErrNotFound},
		"offline":                  {account: "acct_1", setup: func(r *rig) { r.conns.connected = false }, want: updates.ErrWorkerOffline},
		"not supported":            {account: "acct_1", setup: func(r *rig) { r.conns.noReader = true }, want: updates.ErrReaderNotSupported},
		"not negotiated at send":   {account: "acct_1", setup: func(r *rig) { r.conns.sendErr = gateway.ErrFeatureNotNegotiated }, want: updates.ErrReaderNotSupported},
		"queue full":               {account: "acct_1", setup: func(r *rig) { r.conns.sendErr = gateway.ErrQueueFull }, want: updates.ErrQueueFull},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, 50*time.Millisecond)
			if tc.setup != nil {
				tc.setup(r)
			}
			if _, err := r.svc.InstallUsageReader(context.Background(), tc.account, "worker_1"); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestInstallUsageReaderEndsWhenTheConnectionGoes(t *testing.T) {
	r := newRig(t, time.Second)
	r.conns.onInstall = func(*workerv1.UsageReaderInstall) {
		go func() {
			time.Sleep(10 * time.Millisecond)
			r.svc.ConnGone(context.Background(), 7)
		}()
	}
	if _, err := r.svc.InstallUsageReader(context.Background(), "acct_1", "worker_1"); !errors.Is(err, updates.ErrWorkerOffline) {
		t.Fatalf("err = %v, want offline", err)
	}
}

func TestReaderIsNilWithoutTheFeature(t *testing.T) {
	r := newRig(t, time.Second)
	r.conns.noReader = true
	if info := r.svc.Reader("worker_1"); info != nil {
		t.Fatalf("Reader = %+v, want nil", info)
	}
	r.conns.noReader, r.conns.connected = false, false
	if info := r.svc.Reader("worker_1"); info != nil {
		t.Fatalf("offline: Reader = %+v, want nil", info)
	}
}

func TestInstallUsageReaderRoute(t *testing.T) {
	r := newRig(t, time.Second)
	r.answerInstall(true, "", 0)
	if rec, body := call(t, r, http.MethodPost, "/api/v1/workers/worker_1/usage/reader/install", ""); rec.Code != http.StatusAccepted || body["request_id"] == "" {
		t.Fatalf("taken: %d %v", rec.Code, body)
	}
	r.answerInstall(false, "an install is already running", 0)
	if rec, body := call(t, r, http.MethodPost, "/api/v1/workers/worker_1/usage/reader/install", ""); rec.Code != http.StatusConflict ||
		body["code"] != "refused" || body["detail"] != "an install is already running" {
		t.Fatalf("refused: %d %v", rec.Code, body)
	}
	r.conns.noReader = true
	if rec, body := call(t, r, http.MethodPost, "/api/v1/workers/worker_1/usage/reader/install", ""); rec.Code != http.StatusConflict || body["code"] != "not_supported" {
		t.Fatalf("not supported: %d %v", rec.Code, body)
	}
}
