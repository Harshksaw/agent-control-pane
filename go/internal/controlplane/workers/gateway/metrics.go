package gateway

import (
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

type registryCounters struct {
	connects, replaced, refused, queueFull atomic.Uint64
}

// Connected is how many workers have a live connection now.
func (r *Registry) Connected() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.conns)
}

// Collectors returns the registry's metrics (D-070). None is labelled by
// worker.
func (r *Registry) Collectors() []prometheus.Collector {
	counter := func(name, help string, v *atomic.Uint64) prometheus.Collector {
		return prometheus.NewCounterFunc(prometheus.CounterOpts{Name: name, Help: help},
			func() float64 { return float64(v.Load()) })
	}
	return []prometheus.Collector{
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "ro_workers_connected",
			Help: "Workers with a live connection to this control plane.",
		}, func() float64 { return float64(r.Connected()) }),
		counter("ro_worker_connections_total", "Worker connections admitted.", &r.counters.connects),
		counter("ro_worker_reconnects_total", "Connections that replaced the same worker's live one.", &r.counters.replaced),
		counter("ro_worker_instance_refusals_total", "Connections refused because another copy of the worker is connected.", &r.counters.refused),
		counter("ro_worker_queue_full_total", "Messages not sent because a worker's outbound queue was full.", &r.counters.queueFull),
	}
}
