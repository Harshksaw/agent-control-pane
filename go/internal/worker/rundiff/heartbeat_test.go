package rundiff_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/rundiff"
)

// frame is one frame the fake control plane read, and when.
type frame struct {
	at  time.Time
	msg *workerv1.WorkerMessage
}

// A maximum-size diff (over 20 MiB, so cut at the cap) streams over the
// real connection while the control plane reads slowly: heartbeats keep
// arriving at their interval, and terminal output sent during it is not
// held up behind it, since diff parts wait on the bulk queue.
func TestHeartbeatsFlowDuringAMaximumSizeDiff(t *testing.T) {
	if testing.Short() {
		t.Skip("a 21 MiB diff")
	}
	repo, base := repoWithBranch(t, 21, 1<<20)
	diffs := rundiff.New(target(repo, base), quiet)

	frames := make(chan frame, 4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(workerws.MaxFrameBytes)
		ctx := r.Context()
		var hello workerv1.WorkerMessage
		if workerws.Read(ctx, conn, &hello) != nil {
			return
		}
		for _, m := range []*workerv1.ControlPlaneMessage{
			{Body: &workerv1.ControlPlaneMessage_Welcome{Welcome: &workerv1.WorkerWelcome{
				WorkerSessionId: "wsess_test", SelectedProtocolVersion: "v1", HeartbeatIntervalSeconds: 1,
				Features: []string{workerws.FeatureManagedRuns, workerws.FeatureRunDiffs},
			}}},
			request("req_big", "exec_t", 0),
		} {
			if workerws.Write(ctx, conn, m) != nil {
				return
			}
		}
		for {
			var msg workerv1.WorkerMessage
			if workerws.Read(ctx, conn, &msg) != nil {
				return
			}
			frames <- frame{time.Now(), &msg}
			switch {
			case msg.GetHeartbeat() != nil:
				_ = workerws.Write(ctx, conn, &workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_HeartbeatAck{
					HeartbeatAck: &workerv1.WorkerHeartbeatAck{Sequence: msg.GetHeartbeat().GetSequence()}}})
			case msg.GetDiffReply() != nil:
				// A slow reader: the whole diff takes seconds to arrive.
				time.Sleep(7 * time.Millisecond)
			}
		}
	}))
	t.Cleanup(srv.Close)

	// Terminal output, sent through the same connection while the diff
	// streams.
	output := &outputHooks{connected: make(chan func(*workerv1.WorkerMessage) bool, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- connection.Run(ctx, connection.Config{
			ControlPlaneURL: srv.URL, Log: quiet, Diffs: diffs, Session: output,
			Hello: &workerv1.WorkerHello{WorkerId: "wrk_test", InstanceId: "inst_a", SupportedProtocolVersions: []string{"v1"}},
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	send := <-output.connected

	var first, last time.Time
	var beats []time.Time
	var outputAt []time.Time
	parts, data := 0, 0
	sentOutput := false
	deadline := time.After(2 * time.Minute)
	for last.IsZero() {
		var f frame
		select {
		case f = <-frames:
		case <-deadline:
			t.Fatalf("the diff did not arrive: %d parts", parts)
		}
		switch {
		case f.msg.GetHeartbeat() != nil:
			beats = append(beats, f.at)
		case f.msg.GetSessionOutput() != nil:
			outputAt = append(outputAt, f.at)
		case f.msg.GetDiffReply() != nil:
			p := f.msg.GetDiffReply()
			if p.GetError() != nil || p.GetPart() != uint32(parts) {
				t.Fatalf("part %d: %v", parts, p)
			}
			parts++
			data += len(p.GetData())
			if first.IsZero() {
				first = f.at
			}
			if parts == 50 && !sentOutput {
				sentOutput = true
				if !send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_SessionOutput{SessionOutput: &workerv1.SessionOutput{
					SessionId: "tsess_00000000000000000000000000", Seq: 1, Data: []byte("still here")}}}) {
					t.Fatal("terminal output refused during a diff")
				}
			}
			if p.GetLast() {
				last = f.at
				if !p.GetTruncated() || p.GetSummary().GetBytes() <= workerws.MaxDiffBytes || data > workerws.MaxDiffBytes {
					t.Fatalf("last part: truncated %v, summary %v, %d bytes sent", p.GetTruncated(), p.GetSummary(), data)
				}
			}
		}
	}
	took := last.Sub(first)
	t.Logf("%d parts, %d bytes in %v; %d heartbeats", parts, data, took, len(beats))
	if took < 2*time.Second {
		t.Fatalf("the diff took %v: too fast to show anything", took)
	}
	// Every gap between heartbeats, and from the diff's first part to the
	// first heartbeat after it, stays near the 1 s interval.
	var during []time.Time
	for _, b := range beats {
		if b.After(first) && b.Before(last) {
			during = append(during, b)
		}
	}
	if len(during) < int(took/time.Second)-1 {
		t.Fatalf("%d heartbeats during a %v diff", len(during), took)
	}
	prev := first
	for _, b := range append(during, last) {
		if gap := b.Sub(prev); gap > 2500*time.Millisecond {
			t.Fatalf("a %v gap without a heartbeat during the diff", gap)
		}
		prev = b
	}
	if len(outputAt) != 1 || !outputAt[0].Before(last) {
		t.Fatalf("terminal output arrived at %v, the diff ended at %v", outputAt, last)
	}
}

// outputHooks hands the test the connection's send.
type outputHooks struct {
	connected chan func(*workerv1.WorkerMessage) bool
}

func (h *outputHooks) Connected(_ []string, send func(*workerv1.WorkerMessage) bool) {
	select {
	case h.connected <- send:
	default:
	}
}
func (h *outputHooks) Disconnected()                          {}
func (h *outputHooks) Handle(_ *workerv1.ControlPlaneMessage) {}
