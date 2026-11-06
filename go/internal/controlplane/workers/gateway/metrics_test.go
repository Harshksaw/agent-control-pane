package gateway

import (
	"errors"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

func TestRegistryMetrics(t *testing.T) {
	r := NewRegistry()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(r.Collectors()...)
	value := func(name string) float64 {
		t.Helper()
		mfs, err := reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		for _, mf := range mfs {
			if mf.GetName() == name {
				m := mf.GetMetric()[0]
				if g := m.GetGauge(); g != nil {
					return g.GetValue()
				}
				return m.GetCounter().GetValue()
			}
		}
		t.Fatalf("no %s", name)
		return 0
	}

	a := newOutbound(1)
	unregA := r.Register("worker_a", a)
	b := newOutbound(1)
	r.Register("worker_b", b)
	if got := value("ro_workers_connected"); got != 2 {
		t.Fatalf("connected = %v, want 2", got)
	}
	a2 := newOutbound(1)
	r.Register("worker_a", a2) // a reconnect replaces a
	unregA(nil)                // the old connection's unregister leaves a2 in place
	if got := value("ro_workers_connected"); got != 2 {
		t.Fatalf("connected after reconnect = %v, want 2", got)
	}
	if value("ro_worker_connections_total") != 3 || value("ro_worker_reconnects_total") != 1 {
		t.Fatal("connects or reconnects miscounted")
	}

	msg := &workerv1.ControlPlaneMessage{}
	if err := r.Send("worker_b", msg); err != nil {
		t.Fatal(err)
	}
	if err := r.Send("worker_b", msg); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("second send: %v, want ErrQueueFull", err)
	}
	if got := value("ro_worker_queue_full_total"); got != 1 {
		t.Fatalf("queue full = %v, want 1", got)
	}
	problems, err := testutil.CollectAndLint(collectorsOf(r))
	if err != nil || len(problems) > 0 {
		t.Fatalf("lint: %v %v", err, problems)
	}
}

type multi []prometheus.Collector

func (m multi) Describe(ch chan<- *prometheus.Desc) {
	for _, c := range m {
		c.Describe(ch)
	}
}

func (m multi) Collect(ch chan<- prometheus.Metric) {
	for _, c := range m {
		c.Collect(ch)
	}
}

func collectorsOf(r *Registry) multi { return multi(r.Collectors()) }
