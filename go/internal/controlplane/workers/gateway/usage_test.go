package gateway_test

import (
	"context"
	"slices"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// fakeUsage records every UsageHandler call.
type fakeUsage struct{ reports chan usageFrom }

type usageFrom struct {
	workerID string
	agents   []string
	report   *workerv1.UsageReport
}

func (f *fakeUsage) FromWorker(_ context.Context, workerID string, agents []string, rep *workerv1.UsageReport) {
	f.reports <- usageFrom{workerID, agents, rep}
}

func startGatewayUsage(t *testing.T, u gateway.UsageHandler) *target {
	t.Helper()
	tg, _ := startGatewayConfigured(t, func(gw *gateway.Handler) {
		if u != nil {
			gw.WithUsage(u)
		}
	})
	return tg
}

func usageReport() *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_UsageReport{UsageReport: &workerv1.UsageReport{
		Status: workerv1.UsageReport_STATUS_OK, Reader: "codeburn",
	}}}
}

func TestWelcomeListsUsageOnlyWithAHandler(t *testing.T) {
	t.Run("no handler", func(t *testing.T) {
		w := dialInstance(t, startGatewayUsage(t, nil), ids.New(ids.Worker), "", workerws.FeatureUsage)
		if f := w.welcome.GetFeatures(); slices.Contains(f, workerws.FeatureUsage) {
			t.Fatalf("features = %v, want no %q", f, workerws.FeatureUsage)
		}
	})
	t.Run("with handler", func(t *testing.T) {
		w := dialInstance(t, startGatewayUsage(t, &fakeUsage{reports: make(chan usageFrom, 4)}), ids.New(ids.Worker), "", workerws.FeatureUsage)
		if f := w.welcome.GetFeatures(); !slices.Contains(f, workerws.FeatureUsage) {
			t.Fatalf("features = %v, want %q", f, workerws.FeatureUsage)
		}
	})
}

func TestUsageReportsReachTheHandlerOnlyOnANegotiatedConnection(t *testing.T) {
	t.Run("worker without the feature", func(t *testing.T) {
		u := &fakeUsage{reports: make(chan usageFrom, 4)}
		w := dialWorker(t, startGatewayUsage(t, u), ids.New(ids.Worker))
		w.write(usageReport())
		w.write(w.heartbeat(1))
		if ack := w.read().GetHeartbeatAck(); ack == nil {
			t.Fatal("no heartbeat ack")
		}
		select {
		case r := <-u.reports:
			t.Fatalf("handler got %v from a worker that never listed %q", r.report, workerws.FeatureUsage)
		case <-time.After(100 * time.Millisecond):
		}
	})
	t.Run("worker with the feature", func(t *testing.T) {
		u := &fakeUsage{reports: make(chan usageFrom, 4)}
		w := dialInstance(t, startGatewayUsage(t, u), ids.New(ids.Worker), "", workerws.FeatureUsage)
		registered(t, w)
		w.write(usageReport())
		select {
		case r := <-u.reports:
			if r.workerID != w.id || r.report.GetReader() != "codeburn" {
				t.Fatalf("report %v from %s", r.report, r.workerID)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the report never reached the handler")
		}
	})
}
