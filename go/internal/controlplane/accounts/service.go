// Package accounts is the control-plane module that owns sign-in: first-run
// setup, open sign-up (D-029), login and logout, resolving a session token to an account, and the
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
	ErrSignupClosed       = errors.New("sign-up is closed on this server")
	ErrSignupRateLimited  = errors.New("too many new accounts from this address; try again later")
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
	// maxConcurrentHashes caps password checks in flight. Each holds 19 MiB
	// (design §5.2), so a burst of logins cannot exhaust memory; the rest wait.
	maxConcurrentHashes = 4
	// recordTimeout bounds the background write of a failed-login event.
	recordTimeout = 5 * time.Second
	// Sign-up limits, per IP (D-029 design §3): accounts made, and attempts.
	// Attempts are capped too, since each one hashes a password in one of the
	// hash slots that logins share, even when its email turns out taken.
	maxSignups        = 5
	maxSignupAttempts = 30
	signupWindow      = time.Hour
)

// Config tunes the service.
type Config struct {
	SessionTTL time.Duration // DefaultSessionTTL if zero
	SetupToken string        // RO_SETUP_TOKEN; random if empty
	// OpenSignup lets anyone create an account (RO_SIGNUP=open, D-029).
	// There is then no first-run setup and no setup token.
	OpenSignup bool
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

	openSignup     bool
	signups        *ratelimit.Limiter // accounts made; a failure is refunded
	signupAttempts *ratelimit.Limiter // every attempt; never refunded

	// setupMu serialises Setup, so two browsers racing to set up cannot both
	// create a first account. setupToken is empty once an account exists.
	setupMu    sync.Mutex
	setupToken string

	// The password hasher, replaceable in tests to count calls. hashSlots
	// holds a token for each check in flight.
	verify      func(pw, phc string) (ok, needsRehash bool, err error)
	dummyVerify func()
	hashSlots   chan struct{}

	// background tracks failed-login events still being written.
	background sync.WaitGroup
}

// New returns a Service. While no account exists, and sign-up is closed, it
// holds a setup token, cfg.SetupToken or a random one, for the first account.
func New(ctx context.Context, st store.Store, clk clock.Clock, cfg Config, log *slog.Logger) (*Service, error) {
	if cfg.SessionTTL == 0 {
		cfg.SessionTTL = DefaultSessionTTL
	}
	if cfg.SetupToken != "" && len(cfg.SetupToken) < minSetupToken {
		return nil, fmt.Errorf("RO_SETUP_TOKEN must be at least %d characters", minSetupToken)
	}
	s := &Service{
		store: st, clock: clk, ttl: cfg.SessionTTL, log: log,
		fails:      ratelimit.New(maxFailedLogins, failWindow),
		openSignup: cfg.OpenSignup, signups: ratelimit.New(maxSignups, signupWindow),
		signupAttempts: ratelimit.New(maxSignupAttempts, signupWindow),
		verify:         auth.VerifyPassword, dummyVerify: auth.DummyVerify,
		hashSlots: make(chan struct{}, maxConcurrentHashes),
	}
	n, err := st.CountAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("count accounts: %w", err)
	}
	if n == 0 && !cfg.OpenSignup {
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
	a, sess, err := s.create(ctx, email, pw, viaSetup)
	if errors.Is(err, ErrSetupDone) {
		s.setupToken = "" // the admin command won the race
	}
	if err != nil {
		return Account{}, Session{}, err
	}
	s.setupToken = ""
	s.log.Info("first account created; setup is closed", slog.String("account_id", a.ID))
	return a, sess, nil
}

// SignupOpen reports whether anyone may create an account (RO_SIGNUP=open).
func (s *Service) SignupOpen() bool { return s.openSignup }

// Signup creates an account and signs it in, if sign-up is open. Five
// accounts per IP an hour are allowed; only accounts actually made count
// toward that, so a mistyped form costs little. Every attempt counts toward
// a looser limit of thirty, which keeps failing attempts from tying up the
// hash slots that logins need.
func (s *Service) Signup(ctx context.Context, email, pw, ip string) (Account, Session, error) {
	if !s.openSignup {
		return Account{}, Session{}, ErrSignupClosed
	}
	now := s.clock.Now()
	key := ratelimit.IPKey(ip)
	if !s.signupAttempts.Reserve(now, key) || !s.signups.Reserve(now, key) {
		s.log.Warn("sign-up rate limited", slog.String("ip", ip))
		return Account{}, Session{}, ErrSignupRateLimited
	}
	a, sess, err := s.create(ctx, email, pw, viaSignup)
	if err != nil {
		s.signups.Refund(now, key)
		return Account{}, Session{}, err
	}
	s.log.Info("account signed up", slog.String("account_id", a.ID))
	return a, sess, nil
}

// CreateAccount adds an account for the admin command. It does not sign in.
func (s *Service) CreateAccount(ctx context.Context, email, pw string) (Account, error) {
	a, _, err := s.create(ctx, email, pw, viaAdmin)
	return a, err
}

// How an account was made, recorded as account.created's "via".
const (
	viaSetup  = "setup"
	viaSignup = "signup"
	viaAdmin  = "admin"
)

// create adds an account. For setup it must be the first account, checked
// under the store's account lock, since the admin command runs in another
// process that setupMu cannot see. Setup and sign-up also sign the account
// in. Sign-up is open to anyone, so its hashing takes a hash slot like a
// login does.
func (s *Service) create(ctx context.Context, email, pw, via string) (Account, Session, error) {
	setup := via == viaSetup
	email, err := checkEmail(email)
	if err != nil {
		return Account{}, Session{}, err
	}
	if via == viaSignup {
		select {
		case s.hashSlots <- struct{}{}:
		case <-ctx.Done():
			return Account{}, Session{}, ctx.Err()
		}
	}
	hash, err := auth.HashPassword(pw)
	if via == viaSignup {
		<-s.hashSlots
	}
	if err != nil {
		return Account{}, Session{}, err
	}
	now := s.clock.Now()
	a := store.Account{ID: ids.NewAt(ids.Account, now), Email: email, PasswordHash: hash, CreatedAt: now}
	var sess Session
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		if n, err := tx.LockAccounts(ctx); err != nil {
			return err
		} else if setup && n > 0 {
			return ErrSetupDone
		}
		if err := tx.CreateAccount(ctx, a); err != nil {
			return err
		}
		evts := []events.Event{events.New(events.AccountCreated, events.SubjectAccount, a.ID, now, map[string]any{"via": via})}
		if via != viaAdmin {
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
	if errors.Is(err, ErrSetupDone) {
		return Account{}, Session{}, err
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
// ErrRateLimited until the window passes. Each attempt counts against the
// limit before it is checked, and is handed back if it succeeds.
func (s *Service) Login(ctx context.Context, email, pw, ip string) (Account, Session, error) {
	now := s.clock.Now()
	keys := []string{ratelimit.IPKey(ip), "email:" + strings.ToLower(strings.TrimSpace(email))}
	if !s.fails.Reserve(now, keys...) {
		s.log.Warn("login rate limited", slog.String("ip", ip))
		return Account{}, Session{}, ErrRateLimited
	}
	a, sess, reason, err := s.login(ctx, email, pw, now)
	switch {
	case err != nil:
		s.fails.Refund(now, keys...) // not the caller's failure
		return Account{}, Session{}, err
	case reason == "":
		s.fails.Refund(now, keys...)
		return Account{ID: a.ID, Email: a.Email}, sess, nil
	}
	s.log.Info("login failed", slog.String("reason", reason), slog.String("ip", ip))
	if a.ID != "" {
		// Recorded only for a real account; an unknown email has no subject.
		s.recordFailure(a.ID, reason, now)
	}
	return Account{}, Session{}, ErrInvalidCredentials
}

// Drain waits until failed-login events still being written are done, or
// ctx expires. The control plane calls it before it closes the store.
func (s *Service) Drain(ctx context.Context) error {
	done := make(chan struct{})
	go func() { s.background.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// recordFailure writes the account.login_failed event in the background.
// Waiting for it would make a failed login slower for a real account than
// for an unknown email, and a failed write would turn the answer into a 500.
func (s *Service) recordFailure(accountID, reason string, now time.Time) {
	e := events.New(events.AccountLoginFailed, events.SubjectAccount, accountID, now, map[string]any{"reason": reason})
	s.background.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), recordTimeout)
		defer cancel()
		if err := s.store.InTx(ctx, func(tx store.Tx) error { return tx.AppendEvents(ctx, e) }); err != nil {
			s.log.Error("record failed login", slog.String("account_id", accountID), slog.Any("error", err))
		}
	})
}

// login checks the password and starts a session. A non-empty reason means
// the login failed; a is set when the account exists.
func (s *Service) login(ctx context.Context, email, pw string, now time.Time) (a store.Account, sess Session, reason string, err error) {
	a, rehash, reason, err := s.check(ctx, email, pw)
	if err != nil || reason != "" {
		return a, Session{}, reason, err
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		// The hash may have changed since the check: a password reset that
		// commits first must win, not be outlived by a session started with
		// the old password, or overwritten by its upgraded hash. A change
		// that still matches the password (a parallel login upgraded the
		// same hash) is not a failure; that login already did the upgrade.
		cur, err := tx.GetAccountForUpdate(ctx, a.ID)
		if err != nil {
			return err
		}
		if cur.PasswordHash != a.PasswordHash {
			if ok, _, _ := s.verify(pw, cur.PasswordHash); !ok {
				reason = "password_changed"
				return nil
			}
			rehash = ""
		}
		if rehash != "" {
			// Upgrade a hash made with weaker settings, now that we have the password.
			if err := tx.SetPasswordHash(ctx, a.ID, rehash); err != nil {
				return err
			}
		}
		var e events.Event
		if sess, e, err = s.startSession(ctx, tx, a.ID, now); err != nil {
			return err
		}
		return tx.AppendEvents(ctx, e)
	})
	if err != nil {
		return a, Session{}, "", fmt.Errorf("start login session: %w", err)
	}
	return a, sess, reason, nil
}

// check verifies the password, holding one of the hash slots while it
// hashes. A non-empty reason means the login failed; a is set when the
// account exists. On success rehash holds a fresh hash to store if the old
// one needs upgrading, and is empty otherwise.
func (s *Service) check(ctx context.Context, email, pw string) (a store.Account, rehash, reason string, err error) {
	a, err = s.store.GetAccountByEmail(ctx, strings.TrimSpace(email))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Account{}, "", "", fmt.Errorf("find account: %w", err)
	}
	select {
	case s.hashSlots <- struct{}{}:
		defer func() { <-s.hashSlots }()
	case <-ctx.Done():
		return store.Account{}, "", "", ctx.Err()
	}
	switch {
	case err != nil: // not found
		s.dummyVerify()
		return store.Account{}, "", "unknown_email", nil
	case a.PasswordHash == "":
		s.dummyVerify()
		return a, "", "no_password", nil
	}
	ok, needsRehash, err := s.verify(pw, a.PasswordHash)
	if err != nil {
		s.log.Error("stored password hash is unreadable", slog.String("account_id", a.ID), slog.Any("error", err))
		return a, "", "bad_hash", nil
	}
	if !ok {
		return a, "", "wrong_password", nil
	}
	if needsRehash {
		if rehash, err = auth.HashPassword(pw); err != nil {
			return store.Account{}, "", "", fmt.Errorf("rehash password: %w", err)
		}
	}
	return a, rehash, "", nil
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
