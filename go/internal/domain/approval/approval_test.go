package approval

import (
	"errors"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

var t0 = time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)

func pending(t *testing.T) Request {
	t.Helper()
	r, err := NewRequest(ids.New(ids.ApprovalRequest), ids.New(ids.Execution),
		ToolCall{Title: "rm -rf build", Kind: KindExecute, Paths: []string{"build"}}, t0, t0.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNewRequestValidates(t *testing.T) {
	call := ToolCall{Kind: KindRead}
	cases := map[string]struct {
		id, exec      string
		asked, expiry time.Time
	}{
		"bad id":              {"appr-1", ids.New(ids.Execution), t0, t0.Add(time.Minute)},
		"exec id as id":       {ids.New(ids.Execution), ids.New(ids.Execution), t0, t0.Add(time.Minute)},
		"bad execution":       {ids.New(ids.ApprovalRequest), ids.New(ids.AgentRun), t0, t0.Add(time.Minute)},
		"expiry at asked":     {ids.New(ids.ApprovalRequest), ids.New(ids.Execution), t0, t0},
		"expiry before asked": {ids.New(ids.ApprovalRequest), ids.New(ids.Execution), t0, t0.Add(-time.Second)},
	}
	for name, c := range cases {
		if _, err := NewRequest(c.id, c.exec, call, c.asked, c.expiry); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: err = %v, want ErrInvalidRequest", name, err)
		}
	}
	r := pending(t)
	if !r.Pending() || r.DecidedAt != nil {
		t.Errorf("new request is not pending: %+v", r)
	}
}

func TestDecide(t *testing.T) {
	acct := ids.New(ids.Account)
	at := t0.Add(time.Minute)
	cases := []struct {
		name    string
		outcome Outcome
		by      Decider
		wantErr error
	}{
		{"allowed by policy", OutcomeAllowed, ByPolicy(), nil},
		{"allowed by account", OutcomeAllowed, ByAccount(acct), nil},
		{"denied by policy", OutcomeDenied, ByPolicy(), nil},
		{"denied by account", OutcomeDenied, ByAccount(acct), nil},
		{"expired", OutcomeExpired, Decider{}, nil},
		{"cancelled", OutcomeCancelled, Decider{}, nil},

		{"allowed by nobody", OutcomeAllowed, Decider{}, ErrInvalidDecision},
		{"denied by nobody", OutcomeDenied, Decider{}, ErrInvalidDecision},
		{"allowed by a bad account id", OutcomeAllowed, ByAccount("harsh"), ErrInvalidDecision},
		{"allowed by a worker id", OutcomeAllowed, ByAccount(ids.New(ids.Worker)), ErrInvalidDecision},
		{"policy carrying an account", OutcomeAllowed, Decider{Kind: DecidedByPolicy, AccountID: acct}, ErrInvalidDecision},
		{"unknown decider kind", OutcomeDenied, Decider{Kind: "worker"}, ErrInvalidDecision},
		{"expired with a decider", OutcomeExpired, ByPolicy(), ErrInvalidDecision},
		{"cancelled by an account", OutcomeCancelled, ByAccount(acct), ErrInvalidDecision},
		{"unknown outcome", "allowed_always", ByPolicy(), ErrInvalidDecision},
		{"empty outcome", "", ByPolicy(), ErrInvalidDecision},
	}
	for _, c := range cases {
		r := pending(t)
		got, err := r.Decide(c.outcome, c.by, at)
		if !errors.Is(err, c.wantErr) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.wantErr)
			continue
		}
		if c.wantErr != nil {
			if !got.Pending() {
				t.Errorf("%s: a refused decision changed the request: %+v", c.name, got)
			}
			continue
		}
		if got.Outcome != c.outcome || got.DecidedBy != c.by || got.DecidedAt == nil || !got.DecidedAt.Equal(at) {
			t.Errorf("%s: got %+v", c.name, got)
		}
		if !r.Pending() {
			t.Errorf("%s: Decide changed its receiver", c.name)
		}
	}
}

func TestDecidedOnce(t *testing.T) {
	for _, first := range []Outcome{OutcomeAllowed, OutcomeDenied, OutcomeExpired, OutcomeCancelled} {
		by := Decider{}
		if first == OutcomeAllowed || first == OutcomeDenied {
			by = ByPolicy()
		}
		r, err := pending(t).Decide(first, by, t0)
		if err != nil {
			t.Fatal(err)
		}
		for _, again := range []Outcome{OutcomeAllowed, OutcomeDenied, OutcomeExpired, OutcomeCancelled} {
			if _, err := r.Decide(again, ByPolicy(), t0); !errors.Is(err, ErrAlreadyDecided) {
				t.Errorf("%s then %s: err = %v, want ErrAlreadyDecided", first, again, err)
			}
		}
	}
}

func TestTooLate(t *testing.T) {
	r := pending(t)
	if r.TooLate(r.ExpiresAt.Add(-time.Second)) {
		t.Error("a click one second before expiry is too late")
	}
	if !r.TooLate(r.ExpiresAt) || !r.TooLate(r.ExpiresAt.Add(time.Second)) {
		t.Error("a click at or after expiry is not too late")
	}
	denied, err := r.Decide(OutcomeExpired, Decider{}, r.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	if !denied.TooLate(t0) {
		t.Error("a click on an answered request is not too late")
	}
}

func TestParseChoiceIsOnceOnly(t *testing.T) {
	for s, want := range map[string]Outcome{"allow_once": OutcomeAllowed, "deny": OutcomeDenied} {
		c, err := ParseChoice(s)
		if err != nil || c.Outcome() != want {
			t.Errorf("ParseChoice(%q) = %q, %v; outcome %q, want %q", s, c, err, c.Outcome(), want)
		}
	}
	for _, s := range []string{"allow_always", "reject_always"} {
		if _, err := ParseChoice(s); !errors.Is(err, ErrOnlyOnce) {
			t.Errorf("ParseChoice(%q) err = %v, want ErrOnlyOnce", s, err)
		}
	}
	for _, s := range []string{"", "allow", "yes", "ALLOW_ONCE"} {
		if _, err := ParseChoice(s); !errors.Is(err, ErrInvalidDecision) {
			t.Errorf("ParseChoice(%q) err = %v, want ErrInvalidDecision", s, err)
		}
	}
}

func TestOutcomeValid(t *testing.T) {
	for _, o := range []Outcome{OutcomeAllowed, OutcomeDenied, OutcomeExpired, OutcomeCancelled} {
		if !o.Valid() {
			t.Errorf("%q is not valid", o)
		}
	}
	for _, o := range []Outcome{"", "pending", "allowed_always"} {
		if o.Valid() {
			t.Errorf("%q is valid", o)
		}
	}
}
