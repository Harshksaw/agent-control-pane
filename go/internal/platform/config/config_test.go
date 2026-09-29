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
