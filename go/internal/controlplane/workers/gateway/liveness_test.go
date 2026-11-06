package gateway_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/memory"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// liveExecutions is fakeExecutions that also follows liveness.
type liveExecutions struct {
	*fakeExecutions

	mu    sync.Mutex
	heard []gateway.Sender
	gone  []gateway.Sender
}

func newLiveExecutions() *liveExecutions { return &liveExecutions{fakeExecutions: newFakeExecutions()} }

func (l *liveExecutions) Heard(_ context.Context, from gateway.Sender) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.heard = append(l.heard, from)
}

func (l *liveExecutions) Gone(_ context.Context, from gateway.Sender) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gone = append(l.gone, from)
}

func (l *liveExecutions) calls() (heard, gone []gateway.Sender) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.heard), slices.Clone(l.gone)
}

// Every heartbeat of a managed_runs connection reaches the handler's
// liveness hook, and its end does, once. A connection without the feature
// tells it nothing.
func TestHeartbeatsAndGoneReachTheLivenessHook(t *testing.T) {
	live := newLiveExecutions()
	tg, reg := startGatewayWith(t, nil, live)
	w := dialInstance(t, tg, ids.New(ids.Worker), "inst_a", workerws.FeatureManagedRuns)
	plain := dialInstance(t, tg, ids.New(ids.Worker), "inst_b")
	// The welcome goes out before the connection is registered.
	eventually(t, "the connections to register", func() bool {
		_, a := reg.Instance(w.id)
		_, b := reg.Instance(plain.id)
		return a && b
	})
	if c, ok := reg.ManagedRuns(w.id); !c || !ok {
		t.Errorf("ManagedRuns(managed) = %v, %v; want connected and supported", c, ok)
	}
	if c, ok := reg.ManagedRuns(plain.id); !c || ok {
		t.Errorf("ManagedRuns(plain) = %v, %v; want connected, not supported", c, ok)
	}
	if c, ok := reg.ManagedRuns(ids.New(ids.Worker)); c || ok {
		t.Errorf("ManagedRuns(unknown) = %v, %v; want neither", c, ok)
	}
	for seq := uint64(1); seq <= 2; seq++ {
		for _, c := range []*testWorker{w, plain} {
			c.write(c.heartbeat(seq))
			if c.read().GetHeartbeatAck() == nil {
				t.Fatal("want a heartbeat ack")
			}
		}
	}
	want := gateway.Sender{WorkerID: w.id, InstanceID: "inst_a", WorkerSessionID: w.sessionID}
	if heard, gone := live.calls(); !slices.Equal(heard, []gateway.Sender{want, want}) || len(gone) != 0 {
		t.Fatalf("heard %+v, gone %+v; want two heartbeats from %+v only", heard, gone, want)
	}

	_ = w.conn.CloseNow()
	_ = plain.conn.CloseNow()
	eventually(t, "the connections to end", func() bool {
		_, a := reg.Instance(w.id)
		_, b := reg.Instance(plain.id)
		return !a && !b
	})
	eventually(t, "Gone", func() bool { _, gone := live.calls(); return len(gone) == 1 })
	if _, gone := live.calls(); gone[0] != want {
		t.Fatalf("gone %+v, want %+v", gone, want)
	}
}

// A replaced connection's end is not the worker's: Gone does not run for it.
func TestReplacedConnectionIsNotGone(t *testing.T) {
	live := newLiveExecutions()
	tg, _ := startGatewayWith(t, nil, live)
	id := ids.New(ids.Worker)
	old := dialInstance(t, tg, id, "inst_a", workerws.FeatureManagedRuns)
	fresh := dialInstance(t, tg, id, "inst_a", workerws.FeatureManagedRuns)
	_ = old.expectClose()
	fresh.write(fresh.heartbeat(1))
	if fresh.read().GetHeartbeatAck() == nil {
		t.Fatal("want a heartbeat ack")
	}
	heard, gone := live.calls()
	if len(gone) != 0 || len(heard) != 1 || heard[0].WorkerSessionID != fresh.sessionID {
		t.Fatalf("heard %+v, gone %+v; want one heartbeat from the new connection and no Gone", heard, gone)
	}
}

// outageStore fails every transaction while down, as an unreachable
// database would.
type outageStore struct {
	*memory.Store
	down atomic.Bool
}

var errDatabaseDown = errors.New("database is down")

func (s *outageStore) InTx(ctx context.Context, fn func(store.Tx) error) error {
	if s.down.Load() {
		return errDatabaseDown
	}
	return s.Store.InTx(ctx, fn)
}

// A heartbeat the store cannot record keeps the connection, is still
// acknowledged, and still reaches the liveness hook: a database outage must
// not cut off a worker whose work does not need the database (failure model
// F10). Once the database is back, the stale session is ended and the
// worker told to reconnect.
func TestHeartbeatStoreFailureKeepsTheConnection(t *testing.T) {
	live := newLiveExecutions()
	var outage *outageStore
	tg, reg := startGatewayOver(t, nil, live, func(st *memory.Store) store.Store {
		outage = &outageStore{Store: st}
		return outage
	})
	w := dialInstance(t, tg, ids.New(ids.Worker), "inst_a", workerws.FeatureManagedRuns)

	outage.down.Store(true)
	for seq := uint64(1); seq <= 3; seq++ {
		w.write(w.heartbeat(seq))
		if ack := w.read().GetHeartbeatAck(); ack.GetSequence() != seq {
			t.Fatalf("heartbeat %d during the outage: got %v, want its ack", seq, ack)
		}
		time.Sleep(1200 * time.Millisecond) // past the 3 s session timeout by the end
	}
	if heard, _ := live.calls(); len(heard) != 3 {
		t.Fatalf("heard %d heartbeats during the outage, want 3", len(heard))
	}
	if _, ok := reg.Instance(w.id); !ok {
		t.Fatal("the connection was dropped during the outage")
	}

	outage.down.Store(false)
	w.write(w.heartbeat(4))
	if ce := w.expectClose(); ce.Code != workerws.CloseSessionEnded {
		t.Fatalf("after the outage: %v, want close %d so the worker reconnects", ce, workerws.CloseSessionEnded)
	}
}
