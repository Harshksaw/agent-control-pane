package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
)

// Accounts and worker joining (D-009). Tables are in migrations/00003.

const accountCols = `id, email, coalesce(password_hash, ''), created_at, last_login_at`

// GetAccount implements store.Store.
func (s *Store) GetAccount(ctx context.Context, id string) (store.Account, error) {
	return one(scanAccount, "get account")(s.pool.Query(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = $1`, id))
}

// GetAccountByEmail implements store.Store.
func (s *Store) GetAccountByEmail(ctx context.Context, email string) (store.Account, error) {
	return one(scanAccount, "get account by email")(s.pool.Query(ctx, `SELECT `+accountCols+` FROM accounts WHERE lower(email) = lower($1)`, email))
}

// CountAccounts implements store.Store.
func (s *Store) CountAccounts(ctx context.Context) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM accounts`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count accounts: %w", err)
	}
	return n, nil
}

const loginSessionCols = `id, account_id, token_hash, created_at, last_seen_at, expires_at, revoked_at`

// GetLiveLoginSessionByHash implements store.Store.
func (s *Store) GetLiveLoginSessionByHash(ctx context.Context, hash []byte, now time.Time) (store.LoginSession, error) {
	return one(scanLoginSession, "get login session")(s.pool.Query(ctx, `
		SELECT `+loginSessionCols+` FROM login_sessions
		WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > $2`, hash, now))
}

const credentialCols = `id, worker_id, secret_hash, created_at, last_used_at, revoked_at`

// GetLiveWorkerCredentialByHash implements store.Store.
func (s *Store) GetLiveWorkerCredentialByHash(ctx context.Context, hash []byte) (store.WorkerCredential, error) {
	return one(scanCredential, "get worker credential")(s.pool.Query(ctx, `
		SELECT `+credentialCols+` FROM worker_credentials
		WHERE secret_hash = $1 AND revoked_at IS NULL`, hash))
}

func (t *tx) LockAccounts(ctx context.Context) (int, error) {
	// A transaction-level advisory lock: the admin command runs in its own
	// process, so an in-memory mutex cannot serialise it with setup.
	if _, err := t.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('accounts/create', 0))`); err != nil {
		return 0, fmt.Errorf("lock accounts: %w", err)
	}
	var n int
	if err := t.QueryRow(ctx, `SELECT count(*) FROM accounts`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count accounts: %w", err)
	}
	return n, nil
}

func (t *tx) GetAccountForUpdate(ctx context.Context, id string) (store.Account, error) {
	return one(scanAccount, "get account for update")(t.Query(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = $1 FOR UPDATE`, id))
}

func (t *tx) CreateAccount(ctx context.Context, a store.Account) error {
	_, err := t.Exec(ctx, `
		INSERT INTO accounts (id, email, password_hash, created_at, last_login_at)
		VALUES ($1, $2, NULLIF($3, ''), $4, $5)`,
		a.ID, a.Email, a.PasswordHash, a.CreatedAt, a.LastLoginAt)
	return insertErr("create account", err)
}

func (t *tx) SetPasswordHash(ctx context.Context, accountID, hash string) error {
	return updateOne("set password hash", accountID)(t.Exec(ctx,
		`UPDATE accounts SET password_hash = NULLIF($2, '') WHERE id = $1`, accountID, hash))
}

func (t *tx) TouchLogin(ctx context.Context, accountID string, at time.Time) error {
	return updateOne("touch login", accountID)(t.Exec(ctx,
		`UPDATE accounts SET last_login_at = $2 WHERE id = $1`, accountID, at))
}

func (t *tx) InsertLoginSession(ctx context.Context, ls store.LoginSession) error {
	_, err := t.Exec(ctx, `
		INSERT INTO login_sessions (id, account_id, token_hash, created_at, last_seen_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		ls.ID, ls.AccountID, ls.TokenHash, ls.CreatedAt, ls.LastSeenAt, ls.ExpiresAt)
	return insertErr("insert login session", err)
}

func (t *tx) TouchLoginSession(ctx context.Context, id string, at time.Time) error {
	return updateOne("touch login session", id)(t.Exec(ctx,
		`UPDATE login_sessions SET last_seen_at = $2 WHERE id = $1 AND revoked_at IS NULL`, id, at))
}

func (t *tx) RevokeLoginSession(ctx context.Context, id string, at time.Time) error {
	return updateOne("revoke login session", id)(t.Exec(ctx,
		`UPDATE login_sessions SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL`, id, at))
}

func (t *tx) RevokeLoginSessions(ctx context.Context, accountID string, at time.Time) (int, error) {
	tag, err := t.Exec(ctx,
		`UPDATE login_sessions SET revoked_at = $2 WHERE account_id = $1 AND revoked_at IS NULL`, accountID, at)
	if err != nil {
		return 0, fmt.Errorf("revoke login sessions: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

const joinCodeCols = `id, account_id, code_hash, created_at, expires_at, used_at, used_by_worker_id`

func (t *tx) InsertJoinCode(ctx context.Context, jc store.JoinCode) error {
	_, err := t.Exec(ctx, `
		INSERT INTO join_codes (id, account_id, code_hash, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5)`,
		jc.ID, jc.AccountID, jc.CodeHash, jc.CreatedAt, jc.ExpiresAt)
	return insertErr("insert join code", err)
}

func (t *tx) UseJoinCode(ctx context.Context, hash []byte, now time.Time, workerID string) (store.JoinCode, error) {
	// The UPDATE row-locks the code. A concurrent use waits, then re-checks
	// used_at against the committed row and matches nothing.
	return one(scanJoinCode, "use join code")(t.Query(ctx, `
		UPDATE join_codes SET used_at = $2, used_by_worker_id = $3
		WHERE code_hash = $1 AND used_at IS NULL AND expires_at > $2
		RETURNING `+joinCodeCols, hash, now, workerID))
}

func (t *tx) ClaimWorker(ctx context.Context, workerID, accountID string) error {
	tag, err := t.Exec(ctx, `
		UPDATE workers SET account_id = $2
		WHERE id = $1 AND (account_id IS NULL OR account_id = $2)`, workerID, accountID)
	if err != nil {
		return fmt.Errorf("claim worker: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := t.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workers WHERE id = $1)`, workerID).Scan(&exists); err != nil {
		return fmt.Errorf("claim worker: %w", err)
	}
	if !exists {
		return fmt.Errorf("claim worker %s: %w", workerID, store.ErrNotFound)
	}
	return fmt.Errorf("claim worker %s: %w", workerID, store.ErrForbidden)
}

func (t *tx) RevokeWorkerCredentials(ctx context.Context, workerID string, at time.Time) error {
	_, err := t.Exec(ctx,
		`UPDATE worker_credentials SET revoked_at = $2 WHERE worker_id = $1 AND revoked_at IS NULL`, workerID, at)
	if err != nil {
		return fmt.Errorf("revoke worker credentials: %w", err)
	}
	return nil
}

func (t *tx) InsertWorkerCredential(ctx context.Context, c store.WorkerCredential) error {
	_, err := t.Exec(ctx, `
		INSERT INTO worker_credentials (id, worker_id, secret_hash, created_at)
		VALUES ($1, $2, $3, $4)`,
		c.ID, c.WorkerID, c.SecretHash, c.CreatedAt)
	return insertErr("insert worker credential", err)
}

func (t *tx) TouchWorkerCredential(ctx context.Context, id string, at time.Time) error {
	return updateOne("touch worker credential", id)(t.Exec(ctx,
		`UPDATE worker_credentials SET last_used_at = $2 WHERE id = $1 AND revoked_at IS NULL`, id, at))
}

// one collects exactly one row with scan, mapping no rows to
// store.ErrNotFound. It is curried so a query's two results pass straight in.
func one[T any](scan pgx.RowToFunc[T], what string) func(pgx.Rows, error) (T, error) {
	return func(rows pgx.Rows, err error) (T, error) {
		var zero T
		if err != nil {
			return zero, fmt.Errorf("%s: %w", what, err)
		}
		v, err := pgx.CollectExactlyOneRow(rows, scan)
		if errors.Is(err, pgx.ErrNoRows) {
			return zero, store.ErrNotFound
		}
		if err != nil {
			return zero, fmt.Errorf("%s: %w", what, err)
		}
		return v, nil
	}
}

// updateOne returns a check that the update changed a row; none is
// store.ErrNotFound. Curried like one.
func updateOne(what, id string) func(pgconn.CommandTag, error) error {
	return func(tag pgconn.CommandTag, err error) error {
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%s %s: %w", what, id, store.ErrNotFound)
		}
		return nil
	}
}

// insertErr maps a unique violation to store.ErrConflict.
func insertErr(what string, err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return fmt.Errorf("%s: %w (%s)", what, store.ErrConflict, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func scanAccount(row pgx.CollectableRow) (store.Account, error) {
	var a store.Account
	if err := row.Scan(&a.ID, &a.Email, &a.PasswordHash, &a.CreatedAt, &a.LastLoginAt); err != nil {
		return a, err
	}
	a.CreatedAt, a.LastLoginAt = a.CreatedAt.UTC(), utcPtr(a.LastLoginAt)
	return a, nil
}

func scanLoginSession(row pgx.CollectableRow) (store.LoginSession, error) {
	var l store.LoginSession
	if err := row.Scan(&l.ID, &l.AccountID, &l.TokenHash, &l.CreatedAt, &l.LastSeenAt, &l.ExpiresAt, &l.RevokedAt); err != nil {
		return l, err
	}
	l.CreatedAt, l.LastSeenAt, l.ExpiresAt = l.CreatedAt.UTC(), l.LastSeenAt.UTC(), l.ExpiresAt.UTC()
	l.RevokedAt = utcPtr(l.RevokedAt)
	return l, nil
}

func scanJoinCode(row pgx.CollectableRow) (store.JoinCode, error) {
	var (
		j      store.JoinCode
		usedBy *string
	)
	if err := row.Scan(&j.ID, &j.AccountID, &j.CodeHash, &j.CreatedAt, &j.ExpiresAt, &j.UsedAt, &usedBy); err != nil {
		return j, err
	}
	j.CreatedAt, j.ExpiresAt, j.UsedAt = j.CreatedAt.UTC(), j.ExpiresAt.UTC(), utcPtr(j.UsedAt)
	if usedBy != nil {
		j.UsedByWorkerID = *usedBy
	}
	return j, nil
}

func scanCredential(row pgx.CollectableRow) (store.WorkerCredential, error) {
	var c store.WorkerCredential
	if err := row.Scan(&c.ID, &c.WorkerID, &c.SecretHash, &c.CreatedAt, &c.LastUsedAt, &c.RevokedAt); err != nil {
		return c, err
	}
	c.CreatedAt, c.LastUsedAt, c.RevokedAt = c.CreatedAt.UTC(), utcPtr(c.LastUsedAt), utcPtr(c.RevokedAt)
	return c, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
