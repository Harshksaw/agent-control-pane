package config

import (
	"testing"
	"time"
)

func TestEnv(t *testing.T) {
	e := FromMap(map[string]string{"A": "x", "D": "5s", "B": "true", "BAD": "soon"})
	if got := e.String("A", "d"); got != "x" {
		t.Errorf("String = %q", got)
	}
	if got := e.String("MISSING", "d"); got != "d" {
		t.Errorf("String default = %q", got)
	}
	if got := e.Duration("D", time.Second); got != 5*time.Second {
		t.Errorf("Duration = %v", got)
	}
	if !e.Bool("B", false) {
		t.Error("Bool = false")
	}
	if e.Err() != nil {
		t.Fatalf("unexpected error: %v", e.Err())
	}
	e.Duration("BAD", time.Second)
	e.Required("NOPE")
	if e.Err() == nil {
		t.Fatal("expected errors")
	}
}

func TestInt(t *testing.T) {
	e := FromMap(map[string]string{"N": "50000", "NEG": "-3", "EMPTY": ""})
	if got := e.Int("N", 1); got != 50000 {
		t.Errorf("Int = %d, want 50000", got)
	}
	if got := e.Int("NEG", 1); got != -3 {
		t.Errorf("Int negative = %d, want -3", got)
	}
	if got := e.Int("UNSET", 7); got != 7 {
		t.Errorf("Int unset = %d, want the default 7", got)
	}
	if got := e.Int("EMPTY", 7); got != 7 {
		t.Errorf("Int empty = %d, want the default 7", got)
	}
	if e.Err() != nil {
		t.Fatalf("unexpected error: %v", e.Err())
	}

	bad := FromMap(map[string]string{"N": "lots"})
	if got := bad.Int("N", 9); got != 9 {
		t.Errorf("Int invalid = %d, want the default 9", got)
	}
	if bad.Err() == nil {
		t.Fatal("an invalid integer recorded no error")
	}
}
