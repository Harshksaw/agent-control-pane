package accounts

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/auth"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
)

var t0 = time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)

const (
	email = "owner@example.com"
	pw    = "correct horse battery"
)

type fixture struct {
	svc   *Service
	store *memory.Store
	clock *clock.Fake
	// hashes counts calls to the password hasher, real or dummy.
	hashes atomic.Int32
}

func newFixture(t *testing.T, cfg Config) *fixture {
	t.Helper()
	f := &fixture{store: memory.New(), clock: clock.NewFake(t0)}
	svc, err := New(context.Background(), f.store, f.clock, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	verify, dummy := svc.verify, svc.dummyVerify
	svc.verify = func(p, phc string) (bool, bool, error) { f.hashes.Add(1); return verify(p, phc) }
	svc.dummyVerify = func() { f.hashes.Add(1); dummy() }
	f.svc = svc
	return f
}

// setUp runs first-run setup and returns the session it starts.
func (f *fixture) setUp(t *testing.T) (Account, Session) {
	t.Helper()
	a, s, err := f.svc.Setup(context.Background(), f.svc.SetupToken(), email, pw)
	if err != nil {
		t.Fatal(err)
	}
	return a, s
}

func TestSetupWorksOnceAndOnlyWithTheToken(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	if needed, err := f.svc.SetupNeeded(ctx); err != nil || !needed {
		t.Fatalf("setup needed = %v, %v; want true", needed, err)
	}
	token := f.svc.SetupToken()
	if len(token) < 32 {
		t.Fatalf("setup token %q is too short to guess-proof a public site", token)
	}
	if _, _, err := f.svc.Setup(ctx, "wrong-token", email, pw); !errors.Is(err, ErrBadSetupToken) {
		t.Errorf("setup with a wrong token: err = %v, want ErrBadSetupToken", err)
	}
	if _, _, err := f.svc.Setup(ctx, token, email, "short"); !errors.Is(err, auth.ErrPasswordTooShort) {
		t.Errorf("setup with a short password: err = %v, want ErrPasswordTooShort", err)
	}
	if _, _, err := f.svc.Setup(ctx, token, "not-an-email", pw); !errors.Is(err, ErrInvalidEmail) {
		t.Errorf("setup with a bad email: err = %v, want ErrInvalidEmail", err)
	}

	a, s, err := f.svc.Setup(ctx, token, " Owner@Example.com ", pw)
	if err != nil {
		t.Fatal(err)
	}
	if a.Email != "Owner@Example.com" || !strings.HasPrefix(s.Token, auth.LoginTokenPrefix) || !s.ExpiresAt.Equal(t0.Add(DefaultSessionTTL)) {
		t.Errorf("setup = %+v, %+v", a, s)
	}
	if got, err := f.svc.Resolve(ctx, s.Token); err != nil || got.ID != a.ID {
		t.Errorf("setup's session resolves to %+v, %v; want %s", got, err, a.ID)
	}

	if f.svc.SetupToken() != "" {
		t.Error("setup token still set after setup")
	}
	if needed, err := f.svc.SetupNeeded(ctx); err != nil || needed {
		t.Errorf("setup needed after setup = %v, %v; want false", needed, err)
	}
	if _, _, err := f.svc.Setup(ctx, token, "second@example.com", pw); !errors.Is(err, ErrSetupDone) {
		t.Errorf("second setup: err = %v, want ErrSetupDone", err)
	}
	evts, _ := f.store.ListEventsUnscoped(ctx, events.SubjectAccount, a.ID)
	// Setup signs the new account in, so its session is on record too.
	if len(evts) != 2 || evts[0].Type != events.AccountCreated || evts[0].Payload["via"] != "setup" ||
		evts[1].Type != events.AccountLoginSucceeded {
		t.Errorf("events = %+v, want account.created via setup, then account.login_succeeded", evts)
	}
}

func TestSetupTokenFromConfig(t *testing.T) {
	f := newFixture(t, Config{SetupToken: "a-scripted-install-token-0123456789"})
	if got := f.svc.SetupToken(); got != "a-scripted-install-token-0123456789" {
		t.Errorf("setup token = %q, want the configured one", got)
	}
}

func TestNoSetupTokenOnceAnAccountExists(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	f.setUp(t)
	// A restart: a new service over the same store.
	svc, err := New(ctx, f.store, f.clock, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if svc.SetupToken() != "" {
		t.Error("a restart with an account generated a setup token")
	}
}

func TestLoginFailuresLookAlike(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	a, _ := f.setUp(t)

	f.hashes.Store(0)
	_, _, unknown := f.svc.Login(ctx, "nobody@example.com", pw, "198.51.100.1")
	_, _, wrong := f.svc.Login(ctx, email, "wrong horse battery", "198.51.100.1")
	if !errors.Is(unknown, ErrInvalidCredentials) || !errors.Is(wrong, ErrInvalidCredentials) || unknown.Error() != wrong.Error() {
		t.Errorf("unknown email: %v; wrong password: %v; want the same ErrInvalidCredentials", unknown, wrong)
	}
	if n := f.hashes.Load(); n != 2 {
		t.Errorf("hasher ran %d times for two failed logins, want 2", n)
	}

	got, s, err := f.svc.Login(ctx, "OWNER@example.com", pw, "198.51.100.1")
	if err != nil || got.ID != a.ID {
		t.Fatalf("login = %+v, %v; want %s", got, err, a.ID)
	}
	if r, err := f.svc.Resolve(ctx, s.Token); err != nil || r.ID != a.ID {
		t.Errorf("resolve after login = %+v, %v", r, err)
	}

	f.svc.background.Wait() // the failure event is written in the background
	evts, _ := f.store.ListEventsUnscoped(ctx, events.SubjectAccount, a.ID)
	var types []events.Type
	for _, e := range evts {
		types = append(types, e.Type)
		for k, v := range e.Payload {
			if s, ok := v.(string); ok && strings.Contains(s, "horse") {
				t.Errorf("event %s payload %s carries the password", e.Type, k)
			}
		}
	}
	want := []events.Type{events.AccountCreated, events.AccountLoginSucceeded, events.AccountLoginFailed, events.AccountLoginSucceeded}
	if strings.Join(eventNames(types), ",") != strings.Join(eventNames(want), ",") {
		t.Errorf("events = %v, want %v", types, want)
	}
}

func eventNames(ts []events.Type) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = string(t)
	}
	return out
}

func TestSessionsEndOnExpiryAndLogout(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{SessionTTL: time.Hour})
	_, s := f.setUp(t)

	if err := f.svc.Logout(ctx, s.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Resolve(ctx, s.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("resolve after logout: err = %v, want ErrUnauthenticated", err)
	}

	_, s2, err := f.svc.Login(ctx, email, pw, "198.51.100.1")
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Hour)
	if _, err := f.svc.Resolve(ctx, s2.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("resolve at expiry: err = %v, want ErrUnauthenticated", err)
	}
	for _, bad := range []string{"", "rols_", "rowk_" + strings.Repeat("A", 43), "garbage"} {
		if _, err := f.svc.Resolve(ctx, bad); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("resolve %q: err = %v, want ErrUnauthenticated", bad, err)
		}
	}
}

func TestResolveTouchesAtMostOnceAMinute(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	_, s := f.setUp(t)
	lastSeen := func() time.Time {
		ls, err := f.store.GetLiveLoginSessionByHash(ctx, auth.HashToken(s.Token), f.clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		return ls.LastSeenAt
	}

	f.clock.Advance(59 * time.Second)
	if _, err := f.svc.Resolve(ctx, s.Token); err != nil {
		t.Fatal(err)
	}
	if !lastSeen().Equal(t0) {
		t.Errorf("last seen moved after 59s: %v", lastSeen())
	}
	f.clock.Advance(time.Second)
	if _, err := f.svc.Resolve(ctx, s.Token); err != nil {
		t.Fatal(err)
	}
	if want := t0.Add(time.Minute); !lastSeen().Equal(want) {
		t.Errorf("last seen = %v after a minute, want %v", lastSeen(), want)
	}
}

func TestLoginRateLimit(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	f.setUp(t)

	for i := range 10 {
		if _, _, err := f.svc.Login(ctx, email, "wrong horse battery", "198.51.100.1"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: err = %v, want ErrInvalidCredentials", i+1, err)
		}
	}
	f.hashes.Store(0)
	// The eleventh, even with the right password, from the same IP...
	if _, _, err := f.svc.Login(ctx, email, pw, "198.51.100.1"); !errors.Is(err, ErrRateLimited) {
		t.Errorf("11th attempt: err = %v, want ErrRateLimited", err)
	}
	// ...or for the same email from another IP.
	if _, _, err := f.svc.Login(ctx, email, pw, "203.0.113.9"); !errors.Is(err, ErrRateLimited) {
		t.Errorf("11th attempt for the email from another IP: err = %v, want ErrRateLimited", err)
	}
	if n := f.hashes.Load(); n != 0 {
		t.Errorf("a rate-limited login ran the hasher %d times, want 0", n)
	}
	// Another email from a fresh IP is unaffected.
	if _, _, err := f.svc.Login(ctx, "other@example.com", pw, "203.0.113.9"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("other email: err = %v, want ErrInvalidCredentials", err)
	}

	f.clock.Advance(15 * time.Minute)
	if _, _, err := f.svc.Login(ctx, email, pw, "198.51.100.1"); err != nil {
		t.Errorf("after the window: err = %v, want success", err)
	}
}

func TestSuccessfulLoginsAreNotLimited(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	f.setUp(t)
	for i := range maxFailedLogins + 2 {
		if _, _, err := f.svc.Login(ctx, email, pw, "198.51.100.1"); err != nil {
			t.Fatalf("login %d: %v", i+1, err)
		}
	}
}

func TestWeakHashIsUpgradedOnLogin(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	a, _ := f.setUp(t)
	weak := weakHash(pw)
	if err := f.store.InTx(ctx, func(tx store.Tx) error { return tx.SetPasswordHash(ctx, a.ID, weak) }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Login(ctx, email, pw, "198.51.100.1"); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.GetAccount(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PasswordHash == weak || !strings.HasPrefix(got.PasswordHash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("hash after login = %q, want an upgraded one", got.PasswordHash)
	}
	if got.LastLoginAt == nil || !got.LastLoginAt.Equal(t0) {
		t.Errorf("last login = %v, want %v", got.LastLoginAt, t0)
	}
}

func TestAdminCreateAndResetPassword(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	a, s := f.setUp(t)

	b, err := f.svc.CreateAccount(ctx, "second@example.com", pw)
	if err != nil || b.Email != "second@example.com" {
		t.Fatalf("create = %+v, %v", b, err)
	}
	if _, err := f.svc.CreateAccount(ctx, "OWNER@example.com", pw); !errors.Is(err, ErrEmailInUse) {
		t.Errorf("create with a used email: err = %v, want ErrEmailInUse", err)
	}

	const newPW = "a brand new passphrase"
	if err := f.svc.ResetPassword(ctx, email, newPW); err != nil {
		t.Fatal(err)
	}
	// A reset signs the account out everywhere.
	if _, err := f.svc.Resolve(ctx, s.Token); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("old session after reset: err = %v, want ErrUnauthenticated", err)
	}
	if _, _, err := f.svc.Login(ctx, email, pw, "198.51.100.1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("old password after reset: err = %v, want ErrInvalidCredentials", err)
	}
	if got, _, err := f.svc.Login(ctx, email, newPW, "198.51.100.1"); err != nil || got.ID != a.ID {
		t.Errorf("new password = %+v, %v", got, err)
	}
	if err := f.svc.ResetPassword(ctx, "nobody@example.com", newPW); !errors.Is(err, ErrNoSuchAccount) {
		t.Errorf("reset unknown: err = %v, want ErrNoSuchAccount", err)
	}
}

// weakHash is an argon2id hash below today's parameters, as an old install
// would have stored.
func weakHash(pw string) string {
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte(pw), salt, 1, 8*1024, 1, 32)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=19$m=8192,t=1,p=1$%s$%s", b64.EncodeToString(salt), b64.EncodeToString(key))
}

// A parallel burst of wrong passwords gets exactly the limit's worth of
// checks: each attempt counts before it is hashed, not after.
func TestParallelBurstIsLimited(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	f.setUp(t)

	const n = 3 * maxFailedLogins
	var wrong, limited atomic.Int32
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			_, _, err := f.svc.Login(ctx, email, "wrong horse battery", "198.51.100.1")
			switch {
			case errors.Is(err, ErrInvalidCredentials):
				wrong.Add(1)
			case errors.Is(err, ErrRateLimited):
				limited.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if wrong.Load() != maxFailedLogins || limited.Load() != n-maxFailedLogins {
		t.Errorf("%d parallel attempts: %d checked, %d limited; want %d and %d",
			n, wrong.Load(), limited.Load(), maxFailedLogins, n-maxFailedLogins)
	}
}

// At most maxConcurrentHashes password checks run at once; the rest wait.
func TestHashesInFlightAreCapped(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	var inFlight, peak atomic.Int32
	f.svc.dummyVerify = func() {
		cur := inFlight.Add(1)
		for {
			p := peak.Load()
			if cur <= p || peak.CompareAndSwap(p, cur) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
	}
	var wg sync.WaitGroup
	for i := range 4 * maxConcurrentHashes {
		wg.Go(func() {
			// Distinct emails and IPs, so the limiter stays out of the way.
			_, _, err := f.svc.Login(ctx, fmt.Sprintf("u%d@example.com", i), pw, fmt.Sprintf("198.51.100.%d", i))
			if !errors.Is(err, ErrInvalidCredentials) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if p := peak.Load(); p > maxConcurrentHashes {
		t.Errorf("%d checks ran at once, want at most %d", p, maxConcurrentHashes)
	}

	// A login waiting for a slot gives up when its request does.
	for range maxConcurrentHashes {
		f.svc.hashSlots <- struct{}{}
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, _, err := f.svc.Login(cctx, email, pw, "198.51.100.1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("login with every slot taken: err = %v, want DeadlineExceeded", err)
	}
}

// A password reset that commits while a login is checking the old password
// wins: the login fails, starts no session, and does not overwrite the new
// hash with an upgrade of the old one.
func TestLoginLosesToAConcurrentReset(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	a, _ := f.setUp(t)
	if err := f.store.InTx(ctx, func(tx store.Tx) error { return tx.SetPasswordHash(ctx, a.ID, weakHash(pw)) }); err != nil {
		t.Fatal(err)
	}
	const newPW = "a brand new passphrase"
	verify := f.svc.verify
	f.svc.verify = func(p, phc string) (bool, bool, error) {
		ok, rehash, err := verify(p, phc)
		f.svc.verify = verify
		if err := f.svc.ResetPassword(ctx, email, newPW); err != nil {
			t.Fatal(err)
		}
		return ok, rehash, err
	}
	if _, s, err := f.svc.Login(ctx, email, pw, "198.51.100.1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("login racing a reset = %+v, %v; want ErrInvalidCredentials", s, err)
	}
	got, err := f.store.GetAccount(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _, _ := auth.VerifyPassword(newPW, got.PasswordHash); !ok {
		t.Error("the reset's new password no longer works")
	}
	if _, _, err := f.svc.Login(ctx, email, newPW, "198.51.100.1"); err != nil {
		t.Errorf("login with the new password: %v", err)
	}
}

// staleStore reports no accounts outside a transaction, as a read made just
// before the admin command commits would.
type staleStore struct{ *memory.Store }

func (staleStore) CountAccounts(context.Context) (int, error) { return 0, nil }

// Setup re-checks under the account lock, so it cannot add a second account
// when the admin command creates one after setup's first check.
func TestSetupLosesToAdminCreate(t *testing.T) {
	ctx := context.Background()
	st := staleStore{memory.New()}
	svc, err := New(ctx, st, clock.NewFake(t0), Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	token := svc.SetupToken()
	if _, err := svc.CreateAccount(ctx, "admin@example.com", pw); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Setup(ctx, token, email, pw); !errors.Is(err, ErrSetupDone) {
		t.Errorf("setup after the admin command: err = %v, want ErrSetupDone", err)
	}
	if svc.SetupToken() != "" {
		t.Error("setup token still open after losing the race")
	}
	if _, err := st.GetAccountByEmail(ctx, email); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("setup created a second account: err = %v", err)
	}
}

// failingEvents refuses every transaction once broken.
type failingEvents struct {
	*memory.Store
	broken atomic.Bool
}

func (s *failingEvents) InTx(ctx context.Context, fn func(store.Tx) error) error {
	if s.broken.Load() {
		return errors.New("database unavailable")
	}
	return s.Store.InTx(ctx, fn)
}

// Recording a failed login cannot change the answer: a write error is
// logged, and the caller still sees ErrInvalidCredentials.
func TestFailedLoginEventWriteErrorIsNotTheAnswer(t *testing.T) {
	ctx := context.Background()
	st := &failingEvents{Store: memory.New()}
	svc, err := New(ctx, st, clock.NewFake(t0), Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Setup(ctx, svc.SetupToken(), email, pw); err != nil {
		t.Fatal(err)
	}
	st.broken.Store(true)
	if _, _, err := svc.Login(ctx, email, "wrong horse battery", "198.51.100.1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("wrong password with a failing event write: err = %v, want ErrInvalidCredentials", err)
	}
	svc.background.Wait()
}

// Two correct logins at once on an account with an old hash: the first
// upgrades it, and the second, which checked the old hash, still succeeds.
func TestParallelLoginsOnAWeakHashBothSucceed(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{})
	a, _ := f.setUp(t)
	if err := f.store.InTx(ctx, func(tx store.Tx) error { return tx.SetPasswordHash(ctx, a.ID, weakHash(pw)) }); err != nil {
		t.Fatal(err)
	}
	verify := f.svc.verify
	f.svc.verify = func(p, phc string) (bool, bool, error) {
		ok, rehash, err := verify(p, phc)
		f.svc.verify = verify
		// The other login commits its upgrade between this check and our
		// transaction.
		upgraded, _ := auth.HashPassword(pw)
		if err := f.store.InTx(ctx, func(tx store.Tx) error { return tx.SetPasswordHash(ctx, a.ID, upgraded) }); err != nil {
			t.Fatal(err)
		}
		return ok, rehash, err
	}
	if _, _, err := f.svc.Login(ctx, email, pw, "198.51.100.1"); err != nil {
		t.Fatalf("login after a parallel upgrade: %v", err)
	}
	if err := f.svc.Drain(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSignupIsClosedByDefault(t *testing.T) {
	f := newFixture(t, Config{})
	if f.svc.SignupOpen() {
		t.Error("sign-up open without OpenSignup")
	}
	if _, _, err := f.svc.Signup(context.Background(), email, pw, "198.51.100.1"); !errors.Is(err, ErrSignupClosed) {
		t.Errorf("sign-up while closed: err = %v, want ErrSignupClosed", err)
	}
}

func TestSignupCreatesAndSignsIn(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{OpenSignup: true})
	// Open sign-up has no first-run setup.
	if f.svc.SetupToken() != "" {
		t.Error("a setup token was made although sign-up is open")
	}
	if needed, err := f.svc.SetupNeeded(ctx); err != nil || needed {
		t.Errorf("setup needed = %v, %v; want false", needed, err)
	}
	if _, _, err := f.svc.Signup(ctx, "not-an-email", pw, "198.51.100.1"); !errors.Is(err, ErrInvalidEmail) {
		t.Errorf("bad email: err = %v, want ErrInvalidEmail", err)
	}
	if _, _, err := f.svc.Signup(ctx, email, "short", "198.51.100.1"); !errors.Is(err, auth.ErrPasswordTooShort) {
		t.Errorf("short password: err = %v, want ErrPasswordTooShort", err)
	}

	a, s, err := f.svc.Signup(ctx, email, pw, "198.51.100.1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Resolve(ctx, s.Token); err != nil || got.ID != a.ID {
		t.Errorf("sign-up's session resolves to %+v, %v; want %s", got, err, a.ID)
	}
	if _, _, err := f.svc.Login(ctx, email, pw, "198.51.100.1"); err != nil {
		t.Errorf("login after sign-up: %v", err)
	}
	if _, _, err := f.svc.Signup(ctx, "OWNER@example.com", pw, "203.0.113.9"); !errors.Is(err, ErrEmailInUse) {
		t.Errorf("same email again: err = %v, want ErrEmailInUse", err)
	}
	evts, _ := f.store.ListEventsUnscoped(ctx, events.SubjectAccount, a.ID)
	if len(evts) < 2 || evts[0].Type != events.AccountCreated || evts[0].Payload["via"] != "signup" ||
		evts[1].Type != events.AccountLoginSucceeded {
		t.Errorf("events = %+v, want account.created via signup, then account.login_succeeded", evts)
	}
}

func TestSignupRateLimitCountsAccountsMade(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{OpenSignup: true})
	const ip = "198.51.100.1"
	if _, _, err := f.svc.Signup(ctx, "other@example.com", pw, "203.0.113.9"); err != nil {
		t.Fatal(err)
	}
	for i := range maxSignups {
		// A failed attempt is not counted.
		if _, _, err := f.svc.Signup(ctx, "other@example.com", pw, ip); !errors.Is(err, ErrEmailInUse) {
			t.Fatalf("taken email %d: err = %v, want ErrEmailInUse", i+1, err)
		}
		if _, _, err := f.svc.Signup(ctx, fmt.Sprintf("u%d@example.com", i), pw, ip); err != nil {
			t.Fatalf("sign-up %d: %v", i+1, err)
		}
	}
	if _, _, err := f.svc.Signup(ctx, "next@example.com", pw, ip); !errors.Is(err, ErrSignupRateLimited) {
		t.Errorf("sign-up %d from one IP: err = %v, want ErrSignupRateLimited", maxSignups+1, err)
	}
	if _, _, err := f.svc.Signup(ctx, "third@example.com", pw, "203.0.113.9"); err != nil {
		t.Errorf("another IP: %v", err)
	}
	f.clock.Advance(signupWindow)
	if _, _, err := f.svc.Signup(ctx, "next@example.com", pw, ip); err != nil {
		t.Errorf("after the window: %v", err)
	}
}

// Failed attempts are not free: each hashes a password, so they have their
// own, looser limit, which is never refunded.
func TestSignupAttemptsAreLimitedToo(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, Config{OpenSignup: true})
	const ip = "198.51.100.1"
	if _, _, err := f.svc.Signup(ctx, email, pw, "203.0.113.9"); err != nil {
		t.Fatal(err)
	}
	for i := range maxSignupAttempts {
		if _, _, err := f.svc.Signup(ctx, email, pw, ip); !errors.Is(err, ErrEmailInUse) {
			t.Fatalf("attempt %d: err = %v, want ErrEmailInUse", i+1, err)
		}
	}
	if _, _, err := f.svc.Signup(ctx, "fresh@example.com", pw, ip); !errors.Is(err, ErrSignupRateLimited) {
		t.Errorf("after %d failed attempts: err = %v, want ErrSignupRateLimited", maxSignupAttempts, err)
	}
}
