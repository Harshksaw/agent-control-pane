package memory

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
)

// Accounts and worker joining (D-009), mirroring store/postgres/auth.go and
// the constraints in its migration 00003.

// GetAccount implements store.Store.
func (m *Store) GetAccount(_ context.Context, id string) (store.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.state.accounts[id]
	if !ok {
		return store.Account{}, store.ErrNotFound
	}
	return a, nil
}

// GetAccountByEmail implements store.Store.
func (m *Store) GetAccountByEmail(_ context.Context, email string) (store.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.state.accountByEmail(email); ok {
		return a, nil
	}
	return store.Account{}, store.ErrNotFound
}

func (s state) accountByEmail(email string) (store.Account, bool) {
	for _, a := range s.accounts {
		if strings.EqualFold(a.Email, email) {
			return a, true
		}
	}
	return store.Account{}, false
}

// CountAccounts implements store.Store.
func (m *Store) CountAccounts(context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.state.accounts), nil
}

// GetLiveLoginSessionByHash implements store.Store.
func (m *Store) GetLiveLoginSessionByHash(_ context.Context, hash []byte, now time.Time) (store.LoginSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.state.logins {
		if bytes.Equal(l.TokenHash, hash) && l.RevokedAt == nil && l.ExpiresAt.After(now) {
			return l, nil
		}
	}
	return store.LoginSession{}, store.ErrNotFound
}

// GetLiveWorkerCredentialByHash implements store.Store.
func (m *Store) GetLiveWorkerCredentialByHash(_ context.Context, hash []byte) (store.WorkerCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.state.creds {
		if bytes.Equal(c.SecretHash, hash) && c.RevokedAt == nil {
			return c, nil
		}
	}
	return store.WorkerCredential{}, store.ErrNotFound
}

// LockAccounts needs no lock here: InTx already runs one transaction at a time.
func (t *tx) LockAccounts(context.Context) (int, error) { return len(t.state.accounts), nil }

func (t *tx) GetAccountForUpdate(_ context.Context, id string) (store.Account, error) {
	a, ok := t.state.accounts[id]
	if !ok {
		return store.Account{}, store.ErrNotFound
	}
	return a, nil
}

func (t *tx) CreateAccount(_ context.Context, a store.Account) error {
	if _, ok := t.state.accounts[a.ID]; ok {
		return fmt.Errorf("create account %s: %w (duplicate id)", a.ID, store.ErrConflict)
	}
	if _, ok := t.state.accountByEmail(a.Email); ok {
		return fmt.Errorf("create account %s: %w (email in use)", a.ID, store.ErrConflict)
	}
	a.CreatedAt, a.LastLoginAt = pgTime(a.CreatedAt), pgTimePtr(a.LastLoginAt)
	t.state.accounts[a.ID] = a
	return nil
}

func (t *tx) SetPasswordHash(_ context.Context, accountID, hash string) error {
	a, ok := t.state.accounts[accountID]
	if !ok {
		return fmt.Errorf("set password hash %s: %w", accountID, store.ErrNotFound)
	}
	a.PasswordHash = hash
	t.state.accounts[accountID] = a
	return nil
}

func (t *tx) TouchLogin(_ context.Context, accountID string, at time.Time) error {
	a, ok := t.state.accounts[accountID]
	if !ok {
		return fmt.Errorf("touch login %s: %w", accountID, store.ErrNotFound)
	}
	a.LastLoginAt = pgTimePtr(&at)
	t.state.accounts[accountID] = a
	return nil
}

func (t *tx) InsertLoginSession(_ context.Context, ls store.LoginSession) error {
	if _, ok := t.state.accounts[ls.AccountID]; !ok {
		return fmt.Errorf("insert login session %s: unknown account %s", ls.ID, ls.AccountID)
	}
	for _, other := range t.state.logins {
		if other.ID == ls.ID || bytes.Equal(other.TokenHash, ls.TokenHash) {
			return fmt.Errorf("insert login session %s: %w", ls.ID, store.ErrConflict)
		}
	}
	ls.CreatedAt, ls.LastSeenAt, ls.ExpiresAt = pgTime(ls.CreatedAt), pgTime(ls.LastSeenAt), pgTime(ls.ExpiresAt)
	ls.RevokedAt = nil
	t.state.logins[ls.ID] = ls
	return nil
}

func (t *tx) TouchLoginSession(_ context.Context, id string, at time.Time) error {
	l, ok := t.state.logins[id]
	if !ok || l.RevokedAt != nil {
		return fmt.Errorf("touch login session %s: %w", id, store.ErrNotFound)
	}
	l.LastSeenAt = pgTime(at)
	t.state.logins[id] = l
	return nil
}

func (t *tx) RevokeLoginSession(_ context.Context, id string, at time.Time) error {
	l, ok := t.state.logins[id]
	if !ok || l.RevokedAt != nil {
		return fmt.Errorf("revoke login session %s: %w", id, store.ErrNotFound)
	}
	l.RevokedAt = pgTimePtr(&at)
	t.state.logins[id] = l
	return nil
}

func (t *tx) RevokeLoginSessions(_ context.Context, accountID string, at time.Time) (int, error) {
	n := 0
	for id, l := range t.state.logins {
		if l.AccountID == accountID && l.RevokedAt == nil {
			l.RevokedAt = pgTimePtr(&at)
			t.state.logins[id] = l
			n++
		}
	}
	return n, nil
}

func (t *tx) InsertJoinCode(_ context.Context, jc store.JoinCode) error {
	if _, ok := t.state.accounts[jc.AccountID]; !ok {
		return fmt.Errorf("insert join code %s: unknown account %s", jc.ID, jc.AccountID)
	}
	for _, other := range t.state.codes {
		if other.ID == jc.ID || bytes.Equal(other.CodeHash, jc.CodeHash) {
			return fmt.Errorf("insert join code %s: %w", jc.ID, store.ErrConflict)
		}
	}
	jc.CreatedAt, jc.ExpiresAt = pgTime(jc.CreatedAt), pgTime(jc.ExpiresAt)
	jc.UsedAt, jc.UsedByWorkerID = nil, ""
	t.state.codes[jc.ID] = jc
	return nil
}

func (t *tx) UseJoinCode(_ context.Context, hash []byte, now time.Time, workerID string) (store.JoinCode, error) {
	for id, jc := range t.state.codes {
		if !bytes.Equal(jc.CodeHash, hash) || jc.UsedAt != nil || !jc.ExpiresAt.After(now) {
			continue
		}
		if _, ok := t.state.workers[workerID]; !ok {
			return store.JoinCode{}, fmt.Errorf("use join code %s: unknown worker %s", id, workerID)
		}
		jc.UsedAt, jc.UsedByWorkerID = pgTimePtr(&now), workerID
		t.state.codes[id] = jc
		return jc, nil
	}
	return store.JoinCode{}, store.ErrNotFound
}

func (t *tx) ClaimWorker(_ context.Context, workerID, accountID string) error {
	if _, ok := t.state.workers[workerID]; !ok {
		return fmt.Errorf("claim worker %s: %w", workerID, store.ErrNotFound)
	}
	switch owner := t.state.owners[workerID]; owner {
	case accountID:
		return nil
	case "":
		if _, ok := t.state.accounts[accountID]; !ok {
			return fmt.Errorf("claim worker %s: unknown account %s", workerID, accountID)
		}
		t.state.owners[workerID] = accountID
		return nil
	default:
		return fmt.Errorf("claim worker %s: %w", workerID, store.ErrForbidden)
	}
}

func (t *tx) RevokeWorkerCredentials(_ context.Context, workerID string, at time.Time) error {
	for id, c := range t.state.creds {
		if c.WorkerID == workerID && c.RevokedAt == nil {
			c.RevokedAt = pgTimePtr(&at)
			t.state.creds[id] = c
		}
	}
	return nil
}

func (t *tx) InsertWorkerCredential(_ context.Context, c store.WorkerCredential) error {
	if _, ok := t.state.workers[c.WorkerID]; !ok {
		return fmt.Errorf("insert worker credential %s: unknown worker %s", c.ID, c.WorkerID)
	}
	for _, other := range t.state.creds {
		if other.ID == c.ID || bytes.Equal(other.SecretHash, c.SecretHash) ||
			(other.WorkerID == c.WorkerID && other.RevokedAt == nil) {
			return fmt.Errorf("insert worker credential %s: %w", c.ID, store.ErrConflict)
		}
	}
	c.CreatedAt, c.LastUsedAt, c.RevokedAt = pgTime(c.CreatedAt), nil, nil
	t.state.creds[c.ID] = c
	return nil
}

func (t *tx) TouchWorkerCredential(_ context.Context, id string, at time.Time) error {
	c, ok := t.state.creds[id]
	if !ok || c.RevokedAt != nil {
		return fmt.Errorf("touch worker credential %s: %w", id, store.ErrNotFound)
	}
	c.LastUsedAt = pgTimePtr(&at)
	t.state.creds[id] = c
	return nil
}

func pgTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := pgTime(*t)
	return &u
}
