package worker

import (
	"errors"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

func TestStatusAt(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	timeout := 30 * time.Second
	ended := now.Add(-time.Minute)

	cases := []struct {
		name string
		s    *Session
		want Status
	}{
		{"never connected", nil, StatusOffline},
		{"fresh heartbeat", &Session{LastHeartbeatAt: now.Add(-5 * time.Second)}, StatusOnline},
		{"exactly at timeout", &Session{LastHeartbeatAt: now.Add(-timeout)}, StatusOnline},
		{"stale heartbeat, not yet swept", &Session{LastHeartbeatAt: now.Add(-timeout - time.Second)}, StatusOffline},
		{"ended session", &Session{LastHeartbeatAt: now, EndedAt: &ended}, StatusOffline},
	}
	for _, c := range cases {
		if got := StatusAt(c.s, now, timeout); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestHelloValidate(t *testing.T) {
	good := Hello{
		WorkerID: ids.New(ids.Worker), WorkerVersion: "0.1.0",
		SupportedProtocolVersions: []string{"orchestrator.worker.v9", ProtocolV1},
		OS:                        "linux", Architecture: "amd64",
	}
	v, err := good.Validate([]string{ProtocolV1})
	if err != nil || v != ProtocolV1 {
		t.Fatalf("got %q, %v", v, err)
	}

	bad := good
	bad.WorkerID = "my-laptop"
	if _, err := bad.Validate([]string{ProtocolV1}); !errors.Is(err, ErrInvalidWorkerID) {
		t.Errorf("hostname id: %v", err)
	}
	bad = good
	bad.SupportedProtocolVersions = []string{"orchestrator.worker.v2"}
	if _, err := bad.Validate([]string{ProtocolV1}); !errors.Is(err, ErrUnsupportedProtocol) {
		t.Errorf("protocol: %v", err)
	}
	bad = good
	bad.OS = ""
	if _, err := bad.Validate([]string{ProtocolV1}); !errors.Is(err, ErrMissingPlatform) {
		t.Errorf("platform: %v", err)
	}
}
