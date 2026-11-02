package storetest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// Contract cases for accounts and worker joining (D-009). Run registers them.
var authTests = map[string]func(*testing.T, store.Store){
	"AccountEmailUniqueIgnoringCase":     testAccountEmail,
	"AccountPasswordAndLogin":            testAccountPasswordAndLogin,
	"LockAccountsSerialisesFirstAccount": testLockAccounts,
	"GetAccountForUpdate":                testGetAccountForUpdate,
	"LoginSessionLiveUntilRevokedOrDue":  testLoginSessions,
	"RevokeLoginSessionsOfOneAccount":    testRevokeAccountSessions,
	"JoinCodeWorksOnce":                  testJoinCodeOnce,
	"JoinCodeExpires":                    testJoinCodeExpiry,
	"JoinCodeConcurrentUseOneWins":       testJoinCodeConcurrent,
	"ClaimWorkerRefusesAnotherAccount":   testClaimWorker,
	"ListWorkersFiltersByAccount":        testWorkersByAccount,
	"RemovedWorkerHiddenFromItsOwner":    testRemovedWorker,
	"WorkerCredentialOneLivePerWorker":   testWorkerCredentials,
	"WorkerCredentialNeedsAKnownWorker":  testWorkerCredentialUnknownWorker,
	"LoginSessionAndJoinCodeNeedAccount": testNeedAccount,
}

// secretHash stands in for the SHA-256 of a token, code or secret.
func secretHash() []byte {
	h := sha256.Sum256([]byte(ids.New(ids.Event)))
	return h[:]
}

func newAccount(email string) store.Account {
	return store.Account{ID: ids.New(ids.Account), Email: email, PasswordHash: "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$aGFzaA", CreatedAt: t0}
}

func createAccount(t *testing.T, s store.Store, email string) store.Account {
	t.Helper()
	a := newAccount(email)
	tx(t, s, func(tx store.Tx) error { return tx.CreateAccount(context.Background(), a) })
	return a
}

func createWorker(t *testing.T, s store.Store) string {
	t.Helper()
	w := newWorker(t0)
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(context.Background(), w); return err })
	return w.ID
}

func testAccountEmail(t *testing.T, s store.Store) {
	ctx := context.Background()
	if n, err := s.CountAccounts(ctx); err != nil || n != 0 {
		t.Fatalf("count on empty store = %d, %v; want 0", n, err)
	}
	a := createAccount(t, s, "Owner@Example.com")

	err := s.InTx(ctx, func(tx store.Tx) error { return tx.CreateAccount(ctx, newAccount("owner@example.COM")) })
	if !errors.Is(err, store.ErrConflict) {
		t.Errorf("second account with the same email in another case: err = %v, want ErrConflict", err)
	}
	if n, err := s.CountAccounts(ctx); err != nil || n != 1 {
		t.Errorf("count = %d, %v; want 1", n, err)
	}

	got, err := s.GetAccountByEmail(ctx, "OWNER@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != a.ID || got.Email != a.Email || got.PasswordHash != a.PasswordHash || !got.CreatedAt.Equal(t0) || got.LastLoginAt != nil {
		t.Errorf("by email = %+v, want %+v", got, a)
	}
	if got, err := s.GetAccount(ctx, a.ID); err != nil || got.Email != a.Email {
		t.Errorf("by id = %+v, %v; want %s", got, err, a.Email)
	}
	if _, err := s.GetAccountByEmail(ctx, "nobody@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown email: err = %v, want ErrNotFound", err)
	}
	if _, err := s.GetAccount(ctx, ids.New(ids.Account)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
}

func testAccountPasswordAndLogin(t *testing.T, s store.Store) {
	ctx := context.Background()
	// An account may have no password, for later provider sign-in (design §9).
	a := newAccount("nopass@example.com")
	a.PasswordHash = ""
	tx(t, s, func(tx store.Tx) error { return tx.CreateAccount(ctx, a) })
	if got, err := s.GetAccount(ctx, a.ID); err != nil || got.PasswordHash != "" {
		t.Fatalf("account without password = %+v, %v", got, err)
	}

	login := t0.Add(time.Hour)
	tx(t, s, func(tx store.Tx) error {
		if err := tx.SetPasswordHash(ctx, a.ID, "$argon2id$new"); err != nil {
			return err
		}
		return tx.TouchLogin(ctx, a.ID, login)
	})
	got, err := s.GetAccount(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PasswordHash != "$argon2id$new" || got.LastLoginAt == nil || !got.LastLoginAt.Equal(login) {
		t.Errorf("after set and touch = %+v", got)
	}
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.SetPasswordHash(ctx, ids.New(ids.Account), "x") }); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("set password on unknown account: err = %v, want ErrNotFound", err)
	}
}

func testLoginSessions(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := createAccount(t, s, "a@example.com")
	ls := store.LoginSession{
		ID: ids.New(ids.LoginSession), AccountID: a.ID, TokenHash: secretHash(),
		CreatedAt: t0, LastSeenAt: t0, ExpiresAt: t0.Add(30 * 24 * time.Hour),
	}
	tx(t, s, func(tx store.Tx) error { return tx.InsertLoginSession(ctx, ls) })

	got, err := s.GetLiveLoginSessionByHash(ctx, ls.TokenHash, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != ls.ID || got.AccountID != a.ID || !got.ExpiresAt.Equal(ls.ExpiresAt) || got.RevokedAt != nil {
		t.Errorf("live session = %+v, want %+v", got, ls)
	}
	if _, err := s.GetLiveLoginSessionByHash(ctx, ls.TokenHash, ls.ExpiresAt); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("at expiry: err = %v, want ErrNotFound", err)
	}
	if _, err := s.GetLiveLoginSessionByHash(ctx, secretHash(), t0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown token: err = %v, want ErrNotFound", err)
	}

	seen := t0.Add(2 * time.Hour)
	tx(t, s, func(tx store.Tx) error { return tx.TouchLoginSession(ctx, ls.ID, seen) })
	if got, err := s.GetLiveLoginSessionByHash(ctx, ls.TokenHash, seen); err != nil || !got.LastSeenAt.Equal(seen) {
		t.Errorf("after touch = %+v, %v; want LastSeenAt %v", got, err, seen)
	}

	tx(t, s, func(tx store.Tx) error { return tx.RevokeLoginSession(ctx, ls.ID, seen) })
	if _, err := s.GetLiveLoginSessionByHash(ctx, ls.TokenHash, seen); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("revoked: err = %v, want ErrNotFound", err)
	}
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.RevokeLoginSession(ctx, ls.ID, seen) }); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("revoking twice: err = %v, want ErrNotFound", err)
	}
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.TouchLoginSession(ctx, ls.ID, seen) }); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("touching a revoked session: err = %v, want ErrNotFound", err)
	}
}

func testRevokeAccountSessions(t *testing.T, s store.Store) {
	ctx := context.Background()
	a, b := createAccount(t, s, "a@example.com"), createAccount(t, s, "b@example.com")
	newLogin := func(accountID string) store.LoginSession {
		return store.LoginSession{
			ID: ids.New(ids.LoginSession), AccountID: accountID, TokenHash: secretHash(),
			CreatedAt: t0, LastSeenAt: t0, ExpiresAt: t0.Add(time.Hour),
		}
	}
	a1, a2, b1 := newLogin(a.ID), newLogin(a.ID), newLogin(b.ID)
	tx(t, s, func(tx store.Tx) error {
		for _, ls := range []store.LoginSession{a1, a2, b1} {
			if err := tx.InsertLoginSession(ctx, ls); err != nil {
				return err
			}
		}
		return tx.RevokeLoginSession(ctx, a2.ID, t0)
	})
	tx(t, s, func(tx store.Tx) error {
		n, err := tx.RevokeLoginSessions(ctx, a.ID, t0.Add(time.Minute))
		if err == nil && n != 1 {
			t.Errorf("revoked %d sessions, want 1 (the other was already revoked)", n)
		}
		return err
	})
	if _, err := s.GetLiveLoginSessionByHash(ctx, a1.TokenHash, t0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a's session after revoking all: err = %v, want ErrNotFound", err)
	}
	if _, err := s.GetLiveLoginSessionByHash(ctx, b1.TokenHash, t0); err != nil {
		t.Errorf("b's session after revoking a's: %v", err)
	}
}

func newJoinCode(accountID string) store.JoinCode {
	return store.JoinCode{
		ID: ids.New(ids.JoinCode), AccountID: accountID, CodeHash: secretHash(),
		CreatedAt: t0, ExpiresAt: t0.Add(15 * time.Minute),
	}
}

func useJoinCode(s store.Store, hash []byte, now time.Time, workerID string) (store.JoinCode, error) {
	var jc store.JoinCode
	err := s.InTx(context.Background(), func(tx store.Tx) error {
		var err error
		jc, err = tx.UseJoinCode(context.Background(), hash, now, workerID)
		return err
	})
	return jc, err
}

func testJoinCodeOnce(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := createAccount(t, s, "a@example.com")
	w := createWorker(t, s)
	jc := newJoinCode(a.ID)
	tx(t, s, func(tx store.Tx) error { return tx.InsertJoinCode(ctx, jc) })

	used := t0.Add(time.Minute)
	got, err := useJoinCode(s, jc.CodeHash, used, w)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != jc.ID || got.AccountID != a.ID || got.UsedAt == nil || !got.UsedAt.Equal(used) || got.UsedByWorkerID != w {
		t.Errorf("used code = %+v; want %s used by %s at %v", got, jc.ID, w, used)
	}
	if _, err := useJoinCode(s, jc.CodeHash, used, w); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second use: err = %v, want ErrNotFound", err)
	}
	if _, err := useJoinCode(s, secretHash(), used, w); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown code: err = %v, want ErrNotFound", err)
	}
}

func testJoinCodeExpiry(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := createAccount(t, s, "a@example.com")
	w := createWorker(t, s)
	jc := newJoinCode(a.ID)
	tx(t, s, func(tx store.Tx) error { return tx.InsertJoinCode(ctx, jc) })
	if _, err := useJoinCode(s, jc.CodeHash, jc.ExpiresAt, w); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("at expiry: err = %v, want ErrNotFound", err)
	}
	// A failed use leaves the code as it was.
	if _, err := useJoinCode(s, jc.CodeHash, jc.ExpiresAt.Add(-time.Second), w); err != nil {
		t.Errorf("just before expiry: err = %v", err)
	}
}

// Two machines racing with one code: exactly one joins.
func testJoinCodeConcurrent(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := createAccount(t, s, "a@example.com")
	jc := newJoinCode(a.ID)
	tx(t, s, func(tx store.Tx) error { return tx.InsertJoinCode(ctx, jc) })

	const n = 8
	workers := make([]string, n)
	for i := range workers {
		workers[i] = createWorker(t, s)
	}
	var (
		wg             sync.WaitGroup
		mu             sync.Mutex
		wins, notFound int
	)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := useJoinCode(s, jc.CodeHash, t0.Add(time.Minute), workers[i])
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				wins++
			case errors.Is(err, store.ErrNotFound):
				notFound++
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if wins != 1 || notFound != n-1 {
		t.Fatalf("%d concurrent uses: %d won, %d not found; want 1 and %d", n, wins, notFound, n-1)
	}
}

func claim(s store.Store, workerID, accountID string) error {
	return s.InTx(context.Background(), func(tx store.Tx) error {
		return tx.ClaimWorker(context.Background(), workerID, accountID)
	})
}

func testClaimWorker(t *testing.T, s store.Store) {
	ctx := context.Background()
	a, b := createAccount(t, s, "a@example.com"), createAccount(t, s, "b@example.com")
	w := createWorker(t, s)

	if got, err := s.GetWorker(ctx, w, ""); err != nil || got.AccountID != "" {
		t.Fatalf("new worker = %+v, %v; want no owner", got, err)
	}
	if err := claim(s, w, a.ID); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if err := claim(s, w, a.ID); err != nil {
		t.Errorf("claim by the owner again: %v", err)
	}
	if err := claim(s, w, b.ID); !errors.Is(err, store.ErrForbidden) {
		t.Errorf("claim by another account: err = %v, want ErrForbidden", err)
	}
	if got, err := s.GetWorker(ctx, w, ""); err != nil || got.AccountID != a.ID {
		t.Errorf("owner = %q, %v; want %s", got.AccountID, err, a.ID)
	}
	if err := claim(s, ids.New(ids.Worker), a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("claim unknown worker: err = %v, want ErrNotFound", err)
	}

	// Re-registering a worker keeps its owner.
	r, err := s.GetWorker(ctx, w, "")
	if err != nil {
		t.Fatal(err)
	}
	tx(t, s, func(tx store.Tx) error { _, err := tx.UpsertWorker(ctx, r.Worker); return err })
	if got, err := s.GetWorker(ctx, w, a.ID); err != nil || got.AccountID != a.ID {
		t.Errorf("after upsert: owner = %q, %v; want %s", got.AccountID, err, a.ID)
	}
}

func testWorkersByAccount(t *testing.T, s store.Store) {
	ctx := context.Background()
	a, b := createAccount(t, s, "a@example.com"), createAccount(t, s, "b@example.com")
	wa, wb, unowned := createWorker(t, s), createWorker(t, s), createWorker(t, s)
	if err := claim(s, wa, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := claim(s, wb, b.ID); err != nil {
		t.Fatal(err)
	}

	list, err := s.ListWorkers(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Worker.ID != wa || list[0].AccountID != a.ID {
		t.Errorf("a's workers = %+v, want [%s]", list, wa)
	}
	all, err := s.ListWorkers(ctx, "")
	if err != nil || len(all) != 3 {
		t.Errorf("all workers = %d, %v; want 3", len(all), err)
	}
	if _, err := s.GetWorker(ctx, wb, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a gets b's worker: err = %v, want ErrNotFound", err)
	}
	if _, err := s.GetWorker(ctx, unowned, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a gets an unowned worker: err = %v, want ErrNotFound", err)
	}
	if got, err := s.GetWorker(ctx, wa, a.ID); err != nil || got.Worker.ID != wa {
		t.Errorf("a gets its own worker = %+v, %v", got, err)
	}
}

func newCredential(workerID string, at time.Time) store.WorkerCredential {
	return store.WorkerCredential{ID: ids.New(ids.WorkerCredential), WorkerID: workerID, SecretHash: secretHash(), CreatedAt: at}
}

func testWorkerCredentials(t *testing.T, s store.Store) {
	ctx := context.Background()
	w := createWorker(t, s)
	first := newCredential(w, t0)
	tx(t, s, func(tx store.Tx) error { return tx.InsertWorkerCredential(ctx, first) })

	err := s.InTx(ctx, func(tx store.Tx) error { return tx.InsertWorkerCredential(ctx, newCredential(w, t0)) })
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second live credential: err = %v, want ErrConflict", err)
	}

	got, err := s.GetLiveWorkerCredentialByHash(ctx, first.SecretHash)
	if err != nil || got.ID != first.ID || got.WorkerID != w || got.LastUsedAt != nil {
		t.Fatalf("live credential = %+v, %v; want %s", got, err, first.ID)
	}
	used := t0.Add(time.Minute)
	tx(t, s, func(tx store.Tx) error { return tx.TouchWorkerCredential(ctx, first.ID, used) })
	if got, err := s.GetLiveWorkerCredentialByHash(ctx, first.SecretHash); err != nil || got.LastUsedAt == nil || !got.LastUsedAt.Equal(used) {
		t.Errorf("after touch = %+v, %v; want LastUsedAt %v", got, err, used)
	}

	// Re-joining: revoke the old credential and issue a new one in one step.
	second := newCredential(w, t0.Add(time.Hour))
	tx(t, s, func(tx store.Tx) error {
		if err := tx.RevokeWorkerCredentials(ctx, w, second.CreatedAt); err != nil {
			return err
		}
		return tx.InsertWorkerCredential(ctx, second)
	})
	if _, err := s.GetLiveWorkerCredentialByHash(ctx, first.SecretHash); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("revoked credential: err = %v, want ErrNotFound", err)
	}
	if got, err := s.GetLiveWorkerCredentialByHash(ctx, second.SecretHash); err != nil || got.ID != second.ID {
		t.Errorf("new credential = %+v, %v; want %s", got, err, second.ID)
	}
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.TouchWorkerCredential(ctx, first.ID, used) }); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("touching a revoked credential: err = %v, want ErrNotFound", err)
	}
	// Revoking a worker with no live credential is not an error.
	other := createWorker(t, s)
	tx(t, s, func(tx store.Tx) error { return tx.RevokeWorkerCredentials(ctx, other, used) })
}

func testWorkerCredentialUnknownWorker(t *testing.T, s store.Store) {
	ctx := context.Background()
	err := s.InTx(ctx, func(tx store.Tx) error {
		return tx.InsertWorkerCredential(ctx, newCredential(ids.New(ids.Worker), t0))
	})
	if err == nil {
		t.Fatal("credential for an unknown worker: err = nil")
	}
}

func testNeedAccount(t *testing.T, s store.Store) {
	ctx := context.Background()
	unknown := ids.New(ids.Account)
	err := s.InTx(ctx, func(tx store.Tx) error {
		return tx.InsertLoginSession(ctx, store.LoginSession{
			ID: ids.New(ids.LoginSession), AccountID: unknown, TokenHash: secretHash(),
			CreatedAt: t0, LastSeenAt: t0, ExpiresAt: t0.Add(time.Hour),
		})
	})
	if err == nil {
		t.Error("login session for an unknown account: err = nil")
	}
	if err := s.InTx(ctx, func(tx store.Tx) error { return tx.InsertJoinCode(ctx, newJoinCode(unknown)) }); err == nil {
		t.Error("join code for an unknown account: err = nil")
	}
	if err := claim(s, createWorker(t, s), unknown); err == nil {
		t.Error("claim by an unknown account: err = nil")
	}
}

// testLockAccounts: concurrent "create only if none exist" transactions, as
// first-run setup runs them, create exactly one account.
func testLockAccounts(t *testing.T, s store.Store) {
	ctx := context.Background()
	const n = 8
	var (
		wg      sync.WaitGroup
		created atomic.Int32
	)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.InTx(ctx, func(tx store.Tx) error {
				count, err := tx.LockAccounts(ctx)
				if err != nil || count > 0 {
					return err
				}
				created.Add(1)
				return tx.CreateAccount(ctx, newAccount(fmt.Sprintf("first%d@example.com", i)))
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if c, err := s.CountAccounts(ctx); err != nil || c != 1 || created.Load() != 1 {
		t.Fatalf("%d racing first accounts: %d created, count %d, %v; want 1", n, created.Load(), c, err)
	}
}

func testGetAccountForUpdate(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := createAccount(t, s, "a@example.com")
	tx(t, s, func(tx store.Tx) error {
		got, err := tx.GetAccountForUpdate(ctx, a.ID)
		if err != nil || got.Email != a.Email || got.PasswordHash != a.PasswordHash {
			t.Errorf("for update = %+v, %v; want %+v", got, err, a)
		}
		if _, err := tx.GetAccountForUpdate(ctx, ids.New(ids.Account)); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unknown id: err = %v, want ErrNotFound", err)
		}
		return nil
	})
}

// A removed worker is hidden from its owner's reads but not from the
// control plane's own, and keeps its row (D-060).
func testRemovedWorker(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := createAccount(t, s, "a@example.com")
	w, kept := createWorker(t, s), createWorker(t, s)
	for _, id := range []string{w, kept} {
		if err := claim(s, id, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	at := t0.Add(time.Hour)
	tx(t, s, func(tx store.Tx) error {
		was, err := tx.SetWorkerRemoved(ctx, w, &at)
		if err == nil && was {
			t.Error("a worker never removed was reported removed")
		}
		return err
	})
	if _, err := s.GetWorker(ctx, w, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("owner's GetWorker of a removed worker: %v, want ErrNotFound", err)
	}
	if list, err := s.ListWorkers(ctx, a.ID); err != nil || len(list) != 1 || list[0].Worker.ID != kept || list[0].RemovedAt != nil {
		t.Fatalf("owner's ListWorkers = %+v, %v; want only %s", list, err, kept)
	}
	got, err := s.GetWorker(ctx, w, "")
	if err != nil || got.RemovedAt == nil || !got.RemovedAt.Equal(at) || got.AccountID != a.ID {
		t.Fatalf("unscoped GetWorker = %+v, %v; want removed at %s", got, err, at)
	}
	if list, err := s.ListWorkers(ctx, ""); err != nil || len(list) != 2 {
		t.Fatalf("unscoped ListWorkers = %d workers, %v; want 2", len(list), err)
	}
	tx(t, s, func(tx store.Tx) error {
		r, err := tx.GetWorkerForUpdate(ctx, w)
		if err != nil {
			return err
		}
		if r.RemovedAt == nil || !r.RemovedAt.Equal(at) || r.AccountID != a.ID {
			t.Errorf("GetWorkerForUpdate = %+v", r)
		}
		return nil
	})
	tx(t, s, func(tx store.Tx) error {
		was, err := tx.SetWorkerRemoved(ctx, w, nil)
		if err == nil && !was {
			t.Error("restoring a removed worker reported it was not removed")
		}
		return err
	})
	if got, err := s.GetWorker(ctx, w, a.ID); err != nil || got.RemovedAt != nil {
		t.Fatalf("restored worker = %+v, %v", got, err)
	}
	err = s.InTx(ctx, func(tx store.Tx) error {
		_, err := tx.SetWorkerRemoved(ctx, ids.New(ids.Worker), &at)
		return err
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("removing an unknown worker: %v, want ErrNotFound", err)
	}
	err = s.InTx(ctx, func(tx store.Tx) error {
		_, err := tx.GetWorkerForUpdate(ctx, ids.New(ids.Worker))
		return err
	})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetWorkerForUpdate of an unknown worker: %v, want ErrNotFound", err)
	}
}
