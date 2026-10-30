package connection_test

import (
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// Usage reporting follows a connection only when the welcome lists usage
// (D-053).
func TestUsageFollowsUsageConnections(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, []string{workerws.FeatureTerminalSessions, workerws.FeatureUsage})
	usage := newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Usage = usage
	runUntilDone(t, cfg)
	waitConnected(t, usage)
}

func TestUsageIgnoresConnectionsWithoutUsage(t *testing.T) {
	srv, _ := featureControlPlane(t, 0, testFeatures)
	session, usage := newRecordingHooks(), newRecordingHooks()
	cfg := baseConfig(srv.URL)
	cfg.Session, cfg.Usage = session, usage
	runUntilDone(t, cfg)
	waitConnected(t, session)
	select {
	case <-usage.connected:
		t.Fatal("usage followed a connection without usage")
	case <-time.After(300 * time.Millisecond):
	}
}
