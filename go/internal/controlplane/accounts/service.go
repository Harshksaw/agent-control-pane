// Package accounts is the control-plane module that owns sign-in: first-run
// setup, login and logout, resolving a session token to an account, and the
// admin commands (D-009, D-015). It is transport-agnostic; the HTTP layer
// (Task 5) and tests drive it through Service. Design:
// docs/superpowers/specs/2026-10-12-accounts-and-worker-joining-design.md.
package accounts

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/auth"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ratelimit"
)

var (
	// ErrInvalidCredentials is the one answer to a failed login, whether the
	// email is unknown or the password wrong.
	ErrInvalidCredentials = errors.New("email or password is incorrect")
	ErrRateLimited        = errors.New("too many failed sign-in attempts; try again later")
	ErrUnauthenticated    = errors.New("not signed in")
	ErrSetupDone          = errors.New("setup is already done")
	ErrBadSetupToken      = errors.New("setup token is incorrect")
	ErrInvalidEmail       = errors.New("email address is not valid")
	ErrEmailInUse         = errors.New("an account with this email already exists")
	ErrNoSuchAccount      = errors.New("no account with this email")
)

const (
	// DefaultSessionTTL is how long a login lasts, with no sliding extension.
	DefaultSessionTTL = 30 * 24 * time.Hour
	// touchEvery bounds writes from Resolve: last_seen_at moves at most this often.
	touchEvery = time.Minute
	// Login limits, per IP and per email (design §5.2).
	maxFailedLogins = 10
	failWindow      = 15 * time.Minute
	// minSetupToken keeps a configured RO_SETUP_TOKEN from being guessable.
	minSetupToken = 32
)

// Config tunes the service.
type Config struct {
	SessionTTL time.Duration // DefaultSessionTTL if zero
	SetupToken string        // RO_SETUP_TOKEN; random if empty
}

// Account is an account as callers see it: never its password hash.
type Account struct {
	ID    string
	Email string
}

// Session is a new login: the token goes to the client once and is never
// stored.
type Session struct {
	Token     string
	ExpiresAt time.Time
}

// Service implements the sign-in rules.
type Service struct {
	store store.Store
	clock clock.Clock
	ttl   time.Duration
	log   *slog.Logger
	fails *ratelimit.Limiter

	// setupMu serialises Setup, so two browsers racing to set up cannot both
	// create a first account. setupToken is empty once an account exists.
	setupMu    sync.Mutex
	setupToken string

	// The password hasher, replaceable in tests to count calls.
	verify      func(pw, phc string) (ok, needsRehash bool, err error)
	dummyVerify func()
}

// New returns a Service. While no account exists it holds a setup token,
// cfg.SetupToken or a random one, for the first account.
func New(ctx context.Context, st store.Store, clk clock.Clock, cfg Config, log *slog.Logger) (*Service, error) {
	if cfg.SessionTTL == 0 {
		cfg.SessionTTL = DefaultSessionTTL
	}
	if cfg.SetupToken != "" && len(cfg.SetupToken) < minSetupToken {
		return nil, fmt.Errorf("RO_SETUP_TOKEN must be at least %d characters", minSetupToken)
	}
	s := &Service{
		store: st, clock: clk, ttl: cfg.SessionTTL, log: log,
		fails:  ratelimit.New(maxFailedLogins, failWindow),
		verify: auth.VerifyPassword, dummyVerify: auth.DummyVerify,
	}
	n, err := st.CountAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("count accounts: %w", err)
	}
	if n == 0 {
		s.setupToken = cfg.SetupToken
		if s.setupToken == "" {
			s.setupToken = newSetupToken()
		}
	}
	return s, nil
}

func newSetupToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SetupToken returns the first-run setup token, or "" once an account exists.
func (s *Service) SetupToken() string {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.setupToken
}

// SetupNeeded reports whether first-run setup is still open.
func (s *Service) SetupNeeded(ctx context.Context) (bool, error) {
	if s.SetupToken() == "" {
		return false, nil
	}
	n, err := s.store.CountAccounts(ctx)
	return n == 0, err
}

// Setup creates the first account with the setup token, and signs it in.
func (s *Service) Setup(ctx context.Context, token, email, pw string) (Account, Session, error) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.setupToken == "" {
		return Account{}, Session{}, ErrSetupDone
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(s.setupToken)) != 1 {
		return Account{}, Session{}, ErrBadSetupToken
	}
	// An account may have been made by the admin command since start-up.
	if n, err := s.store.CountAccounts(ctx); err != nil {
		return Account{}, Session{}, err
	} else if n > 0 {
		s.setupToken = ""
		return Account{}, Session{}, ErrSetupDone
	}
	a, sess, err := s.create(ctx, email, pw, "setup", true)
	if err != nil {
		return Account{}, Session{}, err
	}
	s.setupToken = ""
	s.log.Info("first account created; setup is closed", slog.String("account_id", a.ID))
	return a, sess, nil
}

// CreateAccount adds an account for the admin command. It does not sign in.
func (s *Service) CreateAccount(ctx context.Context, email, pw string) (Account, error) {
	a, _, err := s.create(ctx, email, pw, "admin", false)
	return a, err
}

func (s *Service) create(ctx context.Context, email, pw, via string, signIn bool) (Account, Session, error) {
	email, err := checkEmail(email)
	if err != nil {
		return Account{}, Session{}, err
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return Account{}, Session{}, err
	}
	now := s.clock.Now()
	a := store.Account{ID: ids.NewAt(ids.Account, now), Email: email, PasswordHash: hash, CreatedAt: now}
	var sess Session
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if err := tx.CreateAccount(ctx, a); err != nil {
			return err
		}
		evts := []events.Event{events.New(events.AccountCreated, events.SubjectAccount, a.ID, now, map[string]any{"via": via})}
		if signIn {
			var e events.Event
			if sess, e, err = s.startSession(ctx, tx, a.ID, now); err != nil {
				return err
			}
			evts = append(evts, e)
		}
		return tx.AppendEvents(ctx, evts...)
	})
	if errors.Is(err, store.ErrConflict) {
		return Account{}, Session{}, ErrEmailInUse
	}
	if err != nil {
		return Account{}, Session{}, fmt.Errorf("create account: %w", err)
	}
	return Account{ID: a.ID, Email: a.Email}, sess, nil
}

// startSession issues a login session and returns its token once, with the
// event to record. The caller appends the event in the same transaction.
func (s *Service) startSession(ctx context.Context, tx store.Tx, accountID string, now time.Time) (Session, events.Event, error) {
	token, hash := auth.NewToken(auth.LoginTokenPrefix)
	ls := store.LoginSession{
		ID: ids.NewAt(ids.LoginSession, now), AccountID: accountID, TokenHash: hash,
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(s.ttl),
	}
	if err := tx.InsertLoginSession(ctx, ls); err != nil {
		return Session{}, events.Event{}, err
	}
	if err := tx.TouchLogin(ctx, accountID, now); err != nil {
		return Session{}, events.Event{}, err
	}
	e := events.New(events.AccountLoginSucceeded, events.SubjectAccount, accountID, now, map[string]any{"login_session_id": ls.ID})
	return Session{Token: token, ExpiresAt: ls.ExpiresAt}, e, nil
}

// Login checks an email and password and starts a session. Every failure is
// ErrInvalidCredentials, and costs one password hash either way, so neither
// the answer nor its timing reveals which emails exist. Ten failures in 15
// minutes from one IP, or for one email, make further attempts
// ErrRateLimited until the window passes.
func (s *Service) Login(ctx context.Context, email, pw, ip string) (Account, Session, error) {
	now := s.clock.Now()
	keys := []string{"ip:" + ip, "email:" + strings.ToLower(strings.TrimSpace(email))}
	if !s.fails.Allowed(now, keys...) {
		s.log.Warn("login rate limited", slog.String("ip", ip))
		return Account{}, Session{}, ErrRateLimited
	}
	a, reason, err := s.check(ctx, email, pw)
	if err != nil {
		return Account{}, Session{}, err
	}
	if reason != "" {
		s.fails.Fail(now, keys...)
		s.log.Info("login failed", slog.String("reason", reason), slog.String("ip", ip))
		if a.ID != "" {
			// Recorded only for a real account; an unknown email has no subject.
			e := events.New(events.AccountLoginFailed, events.SubjectAccount, a.ID, now, map[string]any{"reason": reason})
			if err := s.store.InTx(ctx, func(tx store.Tx) error { return tx.AppendEvents(ctx, e) }); err != nil {
				return Account{}, Session{}, fmt.Errorf("record failed login: %w", err)
			}
		}
		return Account{}, Session{}, ErrInvalidCredentials
	}

	var sess Session
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if a.PasswordHash != "" {
			// Upgrade a hash made with weaker settings, now that we have the password.
			if err := tx.SetPasswordHash(ctx, a.ID, a.PasswordHash); err != nil {
				return err
			}
		}
		var e events.Event
		var err error
		if sess, e, err = s.startSession(ctx, tx, a.ID, now); err != nil {
			return err
		}
		return tx.AppendEvents(ctx, e)
	})
	if err != nil {
		return Account{}, Session{}, fmt.Errorf("start login session: %w", err)
	}
	return Account{ID: a.ID, Email: a.Email}, sess, nil
}

// check verifies the password. A non-empty reason means the login failed;
// a is set when the account exists. On success a.PasswordHash holds a
// fresh hash to store if the old one needs upgrading, and is empty otherwise.
func (s *Service) check(ctx context.Context, email, pw string) (a store.Account, reason string, err error) {
	a, err = s.store.GetAccountByEmail(ctx, strings.TrimSpace(email))
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.dummyVerify()
		return store.Account{}, "unknown_email", nil
	case err != nil:
		return store.Account{}, "", fmt.Errorf("find account: %w", err)
	case a.PasswordHash == "":
		s.dummyVerify()
		return a, "no_password", nil
	}
	ok, rehash, err := s.verify(pw, a.PasswordHash)
	if err != nil {
		s.log.Error("stored password hash is unreadable", slog.String("account_id", a.ID), slog.Any("error", err))
		return a, "bad_hash", nil
	}
	if !ok {
		return a, "wrong_password", nil
	}
	a.PasswordHash = ""
	if rehash {
		if a.PasswordHash, err = auth.HashPassword(pw); err != nil {
			return store.Account{}, "", fmt.Errorf("rehash password: %w", err)
		}
	}
	return a, "", nil
}

// Resolve returns the account a session token belongs to, or
// ErrUnauthenticated if the token is unknown, revoked or expired. It moves
// the session's last_seen_at at most once a minute.
func (s *Service) Resolve(ctx context.Context, token string) (Account, error) {
	ls, err := s.live(ctx, token)
	if err != nil {
		return Account{}, err
	}
	now := s.clock.Now()
	if now.Sub(ls.LastSeenAt) >= touchEvery {
		err := s.store.InTx(ctx, func(tx store.Tx) error { return tx.TouchLoginSession(ctx, ls.ID, now) })
		if errors.Is(err, store.ErrNotFound) {
			return Account{}, ErrUnauthenticated // revoked since the lookup
		}
		if err != nil {
			return Account{}, fmt.Errorf("touch login session: %w", err)
		}
	}
	a, err := s.store.GetAccount(ctx, ls.AccountID)
	if err != nil {
		return Account{}, fmt.Errorf("get account: %w", err)
	}
	return Account{ID: a.ID, Email: a.Email}, nil
}

func (s *Service) live(ctx context.Context, token string) (store.LoginSession, error) {
	if !strings.HasPrefix(token, auth.LoginTokenPrefix) || len(token) == len(auth.LoginTokenPrefix) {
		return store.LoginSession{}, ErrUnauthenticated
	}
	ls, err := s.store.GetLiveLoginSessionByHash(ctx, auth.HashToken(token), s.clock.Now())
	if errors.Is(err, store.ErrNotFound) {
		return store.LoginSession{}, ErrUnauthenticated
	}
	if err != nil {
		return store.LoginSession{}, fmt.Errorf("find login session: %w", err)
	}
	return ls, nil
}

// Logout revokes the session the token belongs to, at once. A token that is
// already unknown, revoked or expired is ErrUnauthenticated.
func (s *Service) Logout(ctx context.Context, token string) error {
	ls, err := s.live(ctx, token)
	if err != nil {
		return err
	}
	now := s.clock.Now()
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if err := tx.RevokeLoginSession(ctx, ls.ID, now); err != nil {
			return err
		}
		return tx.AppendEvents(ctx, events.New(events.LoginSessionRevoked, events.SubjectAccount, ls.AccountID, now,
			map[string]any{"login_session_id": ls.ID}))
	})
	if errors.Is(err, store.ErrNotFound) {
		return ErrUnauthenticated
	}
	return err
}

// ResetPassword sets a new password for the admin command and signs the
// account out everywhere, since a reset usually follows a lost or leaked one.
func (s *Service) ResetPassword(ctx context.Context, email, pw string) error {
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	a, err := s.store.GetAccountByEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, store.ErrNotFound) {
		return ErrNoSuchAccount
	}
	if err != nil {
		return fmt.Errorf("find account: %w", err)
	}
	now := s.clock.Now()
	return s.store.InTx(ctx, func(tx store.Tx) error {
		if err := tx.SetPasswordHash(ctx, a.ID, hash); err != nil {
			return err
		}
		n, err := tx.RevokeLoginSessions(ctx, a.ID, now)
		if err != nil {
			return err
		}
		return tx.AppendEvents(ctx, events.New(events.AccountPasswordReset, events.SubjectAccount, a.ID, now,
			map[string]any{"login_sessions_revoked": n}))
	})
}

// checkEmail trims an email and checks its shape loosely: one @ with text on
// both sides, no spaces or control characters, at most 254 bytes. Whether it
// receives mail is not checked; nothing is sent to it.
func checkEmail(email string) (string, error) {
	email = strings.TrimSpace(email)
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") || len(email) > 254 ||
		strings.ContainsFunc(email, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return "", ErrInvalidEmail
	}
	return email, nil
}
