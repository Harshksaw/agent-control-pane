package gateway_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/contextslot"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/events"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// fakeContext records every ContextHandler call.
type fakeContext struct {
	replies chan contextFrom
	gone    chan gateway.ConnID
}

type contextFrom struct {
	conn     gateway.ConnID
	workerID string
	reply    *workerv1.ContextReply
}

func newFakeContext() *fakeContext {
	return &fakeContext{replies: make(chan contextFrom, 8), gone: make(chan gateway.ConnID, 8)}
}

func (f *fakeContext) FromWorker(_ context.Context, conn gateway.ConnID, workerID string, reply *workerv1.ContextReply) {
	f.replies <- contextFrom{conn, workerID, reply}
}

func (f *fakeContext) ConnGone(_ context.Context, conn gateway.ConnID) { f.gone <- conn }

// startGatewayContext is a gateway with a context handler (nil: no context
// slot) and no session handler.
func startGatewayContext(t *testing.T, c gateway.ContextHandler) (*target, *gateway.Registry) {
	t.Helper()
	return startGatewayConfigured(t, func(gw *gateway.Handler) {
		if c != nil {
			gw.WithContextSlot(c)
		}
	})
}

func contextRequest(id string) *workerv1.ControlPlaneMessage {
	return &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_ContextRequest{ContextRequest: &workerv1.ContextRequest{
		RequestId: id, Kind: &workerv1.ContextRequest_Abort{Abort: &workerv1.ContextAbort{}},
	}}}
}

func contextReply(id string) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ContextReply{ContextReply: &workerv1.ContextReply{
		RequestId: id, Body: &workerv1.ContextReply_Ready{Ready: &workerv1.ContextReady{}},
	}}}
}

func TestWelcomeListsContextSlotOnlyWithAHandler(t *testing.T) {
	t.Run("no handler", func(t *testing.T) {
		tg, _ := startGatewayContext(t, nil)
		w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureContextSlot)
		if f := w.welcome.GetFeatures(); slices.Contains(f, workerws.FeatureContextSlot) {
			t.Fatalf("features = %v, want no %q", f, workerws.FeatureContextSlot)
		}
	})
	t.Run("with handler, whether or not the worker listed it", func(t *testing.T) {
		tg, _ := startGatewayContext(t, newFakeContext())
		for _, features := range [][]string{{workerws.FeatureContextSlot}, nil} {
			w := dialInstance(t, tg, ids.New(ids.Worker), "", features...)
			if f := w.welcome.GetFeatures(); !slices.Contains(f, workerws.FeatureContextSlot) {
				t.Fatalf("worker listing %v: features = %v, want %q", features, f, workerws.FeatureContextSlot)
			}
		}
	})
}

// A worker that predates the feature hears of it in the welcome, which it
// ignores, and is never sent a request: an older worker stays as it was.
func TestRegistrySendsContextRequestsOnlyOnANegotiatedConnection(t *testing.T) {
	tg, reg := startGatewayContext(t, newFakeContext())

	plain := dialWorker(t, tg, ids.New(ids.Worker))
	registered(t, plain)
	if connected, supported := reg.ContextSlot(plain.id); !connected || supported {
		t.Fatalf("ContextSlot(plain) = %v, %v; want connected, not supported", connected, supported)
	}
	if err := reg.Send(plain.id, contextRequest("creq_plain")); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
		t.Fatalf("Send to a worker without the feature = %v, want ErrFeatureNotNegotiated", err)
	}

	with := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureContextSlot)
	registered(t, with)
	if connected, supported := reg.ContextSlot(with.id); !connected || !supported {
		t.Fatalf("ContextSlot(with) = %v, %v; want connected and supported", connected, supported)
	}
	if err := reg.Send(with.id, contextRequest("creq_sent")); err != nil {
		t.Fatal(err)
	}
	if got := with.read().GetContextRequest(); got.GetRequestId() != "creq_sent" {
		t.Fatalf("worker read %v, want the context request", got)
	}

	if connected, supported := reg.ContextSlot(ids.New(ids.Worker)); connected || supported {
		t.Fatalf("ContextSlot(unknown) = %v, %v; want neither", connected, supported)
	}

	// Listing it means nothing on a control plane without the handler.
	bare, bareReg := startGatewayContext(t, nil)
	listed := dialInstance(t, bare, ids.New(ids.Worker), "", workerws.FeatureContextSlot)
	registered(t, listed)
	if err := bareReg.Send(listed.id, contextRequest("creq_bare")); !errors.Is(err, gateway.ErrFeatureNotNegotiated) {
		t.Fatalf("Send with no handler = %v, want ErrFeatureNotNegotiated", err)
	}
}

func TestContextRepliesReachTheHandlerOnlyOnANegotiatedConnection(t *testing.T) {
	t.Run("worker without the feature", func(t *testing.T) {
		h := newFakeContext()
		tg, _ := startGatewayContext(t, h)
		w := dialWorker(t, tg, ids.New(ids.Worker))
		w.write(contextReply("creq_ignored"))
		// A heartbeat after it proves the reply was read and passed over.
		w.write(w.heartbeat(1))
		if ack := w.read().GetHeartbeatAck(); ack == nil {
			t.Fatal("no heartbeat ack")
		}
		select {
		case r := <-h.replies:
			t.Fatalf("handler got %v from a worker that never listed %q", r.reply, workerws.FeatureContextSlot)
		default:
		}
	})
	t.Run("worker with the feature", func(t *testing.T) {
		h := newFakeContext()
		tg, reg := startGatewayContext(t, h)
		w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureContextSlot)
		registered(t, w)
		conn, err := reg.SendConn(w.id, contextRequest("creq_routed"))
		if err != nil {
			t.Fatal(err)
		}
		w.write(contextReply("creq_routed"))
		select {
		case r := <-h.replies:
			if r.reply.GetRequestId() != "creq_routed" || r.workerID != w.id || r.conn != conn {
				t.Fatalf("reply %v from %s on %d, want creq_routed from %s on %d", r.reply, r.workerID, r.conn, w.id, conn)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the reply never reached the handler")
		}
	})
}

func TestContextHandlerHearsTheConnectionGo(t *testing.T) {
	t.Run("it ends", func(t *testing.T) {
		h := newFakeContext()
		tg, reg := startGatewayContext(t, h)
		w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureContextSlot)
		registered(t, w)
		conn, err := reg.SendConn(w.id, contextRequest("creq_x"))
		if err != nil {
			t.Fatal(err)
		}
		_ = w.conn.CloseNow()
		select {
		case got := <-h.gone:
			if got != conn {
				t.Fatalf("ConnGone(%d), want %d", got, conn)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("ConnGone never ran")
		}
	})
	t.Run("a newer one replaces it", func(t *testing.T) {
		h := newFakeContext()
		tg, reg := startGatewayContext(t, h)
		workerID := ids.New(ids.Worker)
		first := dialInstance(t, tg, workerID, "", workerws.FeatureContextSlot)
		registered(t, first)
		old, err := reg.SendConn(workerID, contextRequest("creq_old"))
		if err != nil {
			t.Fatal(err)
		}
		second := dialInstance(t, tg, workerID, "", workerws.FeatureContextSlot)
		registered(t, second)
		select {
		case got := <-h.gone:
			if got != old {
				t.Fatalf("ConnGone(%d), want the superseded %d", got, old)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("ConnGone never ran for the superseded connection")
		}
	})
	t.Run("a connection without the feature is not reported", func(t *testing.T) {
		h := newFakeContext()
		tg, _ := startGatewayContext(t, h)
		w := dialWorker(t, tg, ids.New(ids.Worker))
		registered(t, w)
		_ = w.conn.CloseNow()
		select {
		case got := <-h.gone:
			t.Fatalf("ConnGone(%d) for a connection without the feature", got)
		case <-time.After(200 * time.Millisecond):
		}
	})
}

// registryConns is a Registry named once the gateway has made it.
type registryConns struct{ *gateway.Registry }

// startGatewayRelay is a gateway with the real relay, recording to recorded.
func startGatewayRelay(t *testing.T, recorded chan<- events.Type) (*target, *contextslot.Service) {
	t.Helper()
	conns := &registryConns{}
	svc := contextslot.New(func(context.Context, string, string) error { return nil },
		func(_ context.Context, _ string, typ events.Type, _ map[string]any) error {
			recorded <- typ
			return nil
		}, conns, contextslot.Config{}, quiet)
	tg, reg := startGatewayConfigured(t, func(gw *gateway.Handler) { gw.WithContextSlot(svc) })
	conns.Registry = reg
	return tg, svc
}

func uploadOf(body []byte) contextslot.UploadRequest {
	return contextslot.UploadRequest{
		Directory: "/srv/app", Name: "spec.pdf", Size: int64(len(body)), Body: bytes.NewReader(body),
		SetReadDeadline: func(time.Time) error { return nil },
	}
}

func contextAnswer(req *workerv1.ContextRequest, r *workerv1.ContextReply) *workerv1.WorkerMessage {
	r.RequestId = req.GetRequestId()
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_ContextReply{ContextReply: r}}
}

// A file through a real connection: full chunks fit its frames, replies come
// back through the read loop, and the window holds on the wire as it does in
// the relay.
func TestAnUploadThroughARealConnection(t *testing.T) {
	recorded := make(chan events.Type, 1)
	tg, svc := startGatewayRelay(t, recorded)
	w := dialInstance(t, tg, ids.New(ids.Worker), "", workerws.FeatureContextSlot)
	registered(t, w)

	body := bytes.Repeat([]byte{7}, 20*workerws.MaxContextChunkBytes+1)
	type result struct {
		stored contextslot.Stored
		err    error
	}
	res := make(chan result, 1)
	go func() {
		st, err := svc.Upload(context.Background(), testAccount, w.id, uploadOf(body))
		res <- result{st, err}
	}()

	hash := sha256.New()
	var written uint32
	for done := false; !done; {
		req := w.read().GetContextRequest()
		switch k := req.GetKind().(type) {
		case *workerv1.ContextRequest_Begin:
			w.write(contextAnswer(req, &workerv1.ContextReply{Body: &workerv1.ContextReply_Ready{Ready: &workerv1.ContextReady{}}}))
		case *workerv1.ContextRequest_Chunk:
			hash.Write(k.Chunk.GetData())
			written++
			w.write(contextAnswer(req, &workerv1.ContextReply{Body: &workerv1.ContextReply_Ack{Ack: &workerv1.ContextAck{NextIndex: written}}}))
		case *workerv1.ContextRequest_Commit:
			got := hex.EncodeToString(hash.Sum(nil))
			if k.Commit.GetSha256() != got {
				t.Fatalf("commit = %s, the bytes that arrived hash to %s", k.Commit.GetSha256(), got)
			}
			w.write(contextAnswer(req, &workerv1.ContextReply{Body: &workerv1.ContextReply_Stored{Stored: &workerv1.ContextStored{
				Path: "/srv/app/.ro-context/spec.pdf", Name: "spec.pdf", Size: uint64(len(body)), Sha256: got,
			}}}))
			done = true
		default:
			t.Fatalf("the worker read %v", req)
		}
	}
	select {
	case r := <-res:
		if r.err != nil || r.stored.Name != "spec.pdf" || r.stored.Size != uint64(len(body)) {
			t.Fatalf("upload = %+v, %v", r.stored, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the upload never ended")
	}
	if typ := <-recorded; typ != events.ContextFileAdded {
		t.Fatalf("recorded %s", typ)
	}
}

// An upload on a connection that a newer one replaced fails as soon as the
// connection is retired, not when its close handshake ends, which takes seconds
// when the old worker no longer reads.
func TestASupersededConnectionsUploadFailsAtOnce(t *testing.T) {
	tg, svc := startGatewayRelay(t, make(chan events.Type, 1))
	workerID := ids.New(ids.Worker)
	first := dialInstance(t, tg, workerID, "", workerws.FeatureContextSlot)
	registered(t, first)
	res := make(chan error, 1)
	go func() {
		_, err := svc.Upload(context.Background(), testAccount, workerID, uploadOf([]byte("hello")))
		res <- err
	}()
	if req := first.read().GetContextRequest(); req.GetBegin() == nil {
		t.Fatalf("the worker read %v, want the begin", req)
	}
	start := time.Now()
	dialInstance(t, tg, workerID, "", workerws.FeatureContextSlot)
	select {
	case err := <-res:
		if !errors.Is(err, contextslot.ErrWorkerOffline) {
			t.Fatalf("err = %v, want ErrWorkerOffline", err)
		}
		if took := time.Since(start); took > time.Second {
			t.Fatalf("the upload failed %v after the connection was replaced, want well under 1s", took)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the upload never ended")
	}
}
