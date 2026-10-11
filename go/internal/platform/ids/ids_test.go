package ids

import (
	"strings"
	"testing"
	"time"
)

func TestNewIsValidAndUnique(t *testing.T) {
	seen := make(map[string]bool)
	for range 1000 {
		id := New(Worker)
		if !Valid(Worker, id) {
			t.Fatalf("New produced invalid id %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestIDsSortByTime(t *testing.T) {
	t0 := time.UnixMilli(1_700_000_000_000)
	a := NewAt(Event, t0)
	b := NewAt(Event, t0.Add(time.Millisecond))
	if a >= b {
		t.Fatalf("expected %q < %q", a, b)
	}
}

func TestValidRejects(t *testing.T) {
	good := New(Worker)
	cases := map[string]string{
		"wrong prefix":   New(Project),
		"no prefix":      good[len("worker_"):],
		"too short":      good[:len(good)-1],
		"uppercase":      "worker_" + "01HZZZZZZZZZZZZZZZZZZZZZZZ",
		"hostname":       "harsh-macbook",
		"excluded char":  "worker_0000000000000000000000000u",
		"overflow first": "worker_z" + good[len("worker_")+1:],
	}
	for name, id := range cases {
		if Valid(Worker, id) {
			t.Errorf("%s: Valid(%q) = true", name, id)
		}
	}
}

func TestTerminalSessionPrefix(t *testing.T) {
	id := New(TerminalSession)
	if !strings.HasPrefix(id, "tsess_") {
		t.Fatalf("got %q, want tsess_ prefix", id)
	}
	if !Valid(TerminalSession, id) {
		t.Fatalf("%q should be valid", id)
	}
	if Valid(Worker, id) {
		t.Fatalf("%q must not validate as a worker id", id)
	}
}

func TestKnownIsUnique(t *testing.T) {
	seen := map[Prefix]bool{}
	for _, p := range Known() {
		if seen[p] {
			t.Errorf("prefix %q listed twice", p)
		}
		seen[p] = true
	}
}
