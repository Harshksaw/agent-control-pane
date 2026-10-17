package events_test

import (
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
)

// A nil payload and an empty one record the same fact, so a resend that
// carries {} where the stored event had nil is not an integrity error.
func TestNilAndEmptyPayloadsAreTheSame(t *testing.T) {
	p, err := events.NormalizePayload(nil)
	if err != nil || p == nil || len(p) != 0 {
		t.Fatalf("NormalizePayload(nil) = %#v, %v; want an empty map", p, err)
	}
	at := time.Now()
	a := events.Event{Type: "execution.started", SchemaVersion: 1, OccurredAt: at}
	b := a
	b.Payload = map[string]any{}
	if !events.SameContent(a, b) {
		t.Fatal("a nil payload and an empty payload compare as different")
	}
}
