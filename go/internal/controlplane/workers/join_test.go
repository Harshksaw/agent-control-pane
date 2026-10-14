package workers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/auth"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

const testIP = "192.0.2.7"

func (f fixture) addAccount(t *testing.T, id string) {
	t.Helper()
	ctx := context.Background()
	if err := f.store.InTx(ctx, func(tx store.Tx) error {
		return tx.CreateAccount(ctx, store.Account{ID: id, Email: id + "@example.com", CreatedAt: f.clock.Now()})
	}); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) code(t *testing.T, accountID string) workers.JoinCode {
	t.Helper()
	c, err := f.svc.CreateJoinCode(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func joinReq(code, workerID string) workers.JoinRequest {
	return workers.JoinRequest{Code: code, WorkerID: workerID, DisplayName: "build box", OS: "linux", Architecture: "arm64"}
}

// liveCredential reports whether secret is a worker's live credential.
func (f fixture) liveCredential(t *testing.T, secret string) bool {
	t.Helper()
	_, err := f.store.GetLiveWorkerCredentialByHash(context.Background(), auth.HashToken(secret))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

func TestJoinCodeWorksOnceAndClaimsTheWorker(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c := f.code(t, testAccount)
	if len(c.Code) != 9 || c.Code[4] != '-' {
		t.Errorf("code %q, want XXXX-XXXX", c.Code)
	}
	if want := f.clock.Now().Add(workers.JoinCodeTTL); !c.ExpiresAt.Equal(want) || workers.JoinCodeTTL != 15*time.Minute {
		t.Errorf("expires %v, want %v (15 minutes)", c.ExpiresAt, want)
	}

	id := ids.New(ids.Worker)
	// Codes are typed by people: case and the dash do not matter.
	j, err := f.svc.Join(ctx, joinReq(strings.ToLower(strings.ReplaceAll(c.Code, "-", "")), id), testIP)
	if err != nil {
		t.Fatal(err)
	}
	if j.WorkerID != id || j.AccountID != testAccount || !strings.HasPrefix(j.Secret, auth.WorkerSecretPrefix) {
		t.Errorf("joined = %+v", j)
	}
	if !f.liveCredential(t, j.Secret) {
		t.Error("the new secret is not a live credential")
	}
	v, err := f.svc.Get(ctx, id, testAccount)
	if err != nil || v.Worker.DisplayName != "build box" || v.Worker.OS != "linux" {
		t.Errorf("joined worker = %+v, %v", v.Worker, err)
	}
	if got := f.eventTypes(t, id); !equalTypes(got, events.WorkerRegistered, events.WorkerJoined) {
		t.Errorf("events = %v, want registered then joined", got)
	}

	if _, err := f.svc.Join(ctx, joinReq(c.Code, ids.New(ids.Worker)), testIP); !errors.Is(err, workers.ErrInvalidJoinCode) {
		t.Errorf("second use: %v, want ErrInvalidJoinCode", err)
	}
}

func TestJoinCodeExpiresAfter15Minutes(t *testing.T) {
	f := setup(t)
	c := f.code(t, testAccount)
	f.clock.Advance(workers.JoinCodeTTL)
	if _, err := f.svc.Join(context.Background(), joinReq(c.Code, ids.New(ids.Worker)), testIP); !errors.Is(err, workers.ErrInvalidJoinCode) {
		t.Errorf("expired code: %v, want ErrInvalidJoinCode", err)
	}
}

func TestJoiningAnotherAccountsWorkerIsRefusedAndLeavesTheCodeUnused(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.addAccount(t, "acct_other")
	id := ids.New(ids.Worker)
	if _, err := f.svc.Join(ctx, joinReq(f.code(t, "acct_other").Code, id), testIP); err != nil {
		t.Fatal(err)
	}

	c := f.code(t, testAccount)
	if _, err := f.svc.Join(ctx, joinReq(c.Code, id), testIP); !errors.Is(err, workers.ErrWorkerOwnedElsewhere) {
		t.Fatalf("foreign worker: %v, want ErrWorkerOwnedElsewhere", err)
	}
	if _, err := f.svc.Get(ctx, id, testAccount); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the refused join changed the owner: %v", err)
	}
	if _, err := f.svc.Join(ctx, joinReq(c.Code, ids.New(ids.Worker)), testIP); err != nil {
		t.Errorf("the code was used up by the refused join: %v", err)
	}
}

func TestRejoiningYourOwnWorkerRotatesItsSecret(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := ids.New(ids.Worker)
	first, err := f.svc.Join(ctx, joinReq(f.code(t, testAccount).Code, id), testIP)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.svc.Join(ctx, joinReq(f.code(t, testAccount).Code, id), testIP)
	if err != nil {
		t.Fatal(err)
	}
	if first.Secret == second.Secret || f.liveCredential(t, first.Secret) || !f.liveCredential(t, second.Secret) {
		t.Error("rejoining must revoke the old secret and issue a new one")
	}
}

func TestJoinRefusesABadRequest(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c := f.code(t, testAccount)
	bad := joinReq(c.Code, "worker_nope")
	if _, err := f.svc.Join(ctx, bad, testIP); !errors.Is(err, worker.ErrInvalidWorkerID) {
		t.Errorf("bad worker id: %v", err)
	}
	bad = joinReq(c.Code, ids.New(ids.Worker))
	bad.OS = ""
	if _, err := f.svc.Join(ctx, bad, testIP); !errors.Is(err, worker.ErrMissingPlatform) {
		t.Errorf("no os: %v", err)
	}
	if _, err := f.svc.Join(ctx, joinReq(c.Code, ids.New(ids.Worker)), testIP); err != nil {
		t.Errorf("a refused request used the code: %v", err)
	}
}

func TestJoinIsRateLimitedPerIP(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		if _, err := f.svc.Join(ctx, joinReq("AAAA-AAAA", ids.New(ids.Worker)), testIP); !errors.Is(err, workers.ErrInvalidJoinCode) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	good := f.code(t, testAccount)
	if _, err := f.svc.Join(ctx, joinReq(good.Code, ids.New(ids.Worker)), testIP); !errors.Is(err, workers.ErrJoinRateLimited) {
		t.Fatalf("after 10 failures: %v, want ErrJoinRateLimited", err)
	}
	if _, err := f.svc.Join(ctx, joinReq(good.Code, ids.New(ids.Worker)), "198.51.100.1"); err != nil {
		t.Errorf("another IP: %v", err)
	}
}

func TestRevokeKillsTheCredentialForTheOwnerOnly(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.addAccount(t, "acct_other")
	id := ids.New(ids.Worker)
	j, err := f.svc.Join(ctx, joinReq(f.code(t, testAccount).Code, id), testIP)
	if err != nil {
		t.Fatal(err)
	}
	for _, acct := range []string{"acct_other", ""} {
		if err := f.svc.Revoke(ctx, id, acct); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("revoke as %q: %v, want ErrNotFound", acct, err)
		}
	}
	if !f.liveCredential(t, j.Secret) {
		t.Fatal("a refused revoke killed the credential")
	}
	if err := f.svc.Revoke(ctx, id, testAccount); err != nil {
		t.Fatal(err)
	}
	if f.liveCredential(t, j.Secret) {
		t.Error("the credential is still live after revoke")
	}
	if got := f.eventTypes(t, id); got[len(got)-1] != events.WorkerCredentialRevoked {
		t.Errorf("events = %v, want worker.credential_revoked last", got)
	}
}

func equalTypes(got []events.Type, want ...events.Type) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestAuthenticateWorkerAcceptsOnlyALiveSecret(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := ids.New(ids.Worker)
	j, err := f.svc.Join(ctx, joinReq(f.code(t, testAccount).Code, id), testIP)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.AuthenticateWorker(ctx, j.Secret)
	if err != nil || got != id {
		t.Fatalf("AuthenticateWorker = %q, %v; want %s", got, err, id)
	}
	c, err := f.store.GetLiveWorkerCredentialByHash(ctx, auth.HashToken(j.Secret))
	if err != nil || c.LastUsedAt == nil || !c.LastUsedAt.Equal(f.clock.Now()) {
		t.Errorf("last_used_at = %v, %v; want now", c.LastUsedAt, err)
	}
	for name, secret := range map[string]string{
		"empty": "", "a login token": "rols_" + strings.Repeat("A", 43), "unknown": "rowk_" + strings.Repeat("A", 43),
	} {
		if _, err := f.svc.AuthenticateWorker(ctx, secret); !errors.Is(err, workers.ErrWorkerUnauthenticated) {
			t.Errorf("%s: %v, want ErrWorkerUnauthenticated", name, err)
		}
	}
	if err := f.svc.Revoke(ctx, id, testAccount); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AuthenticateWorker(ctx, j.Secret); !errors.Is(err, workers.ErrWorkerUnauthenticated) {
		t.Errorf("revoked: %v, want ErrWorkerUnauthenticated", err)
	}
}
