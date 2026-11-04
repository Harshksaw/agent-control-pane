package runs

import (
	"context"
	"log/slog"
	"testing"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// What a call allocates is always within what it reserved, or the budget
// does not bound memory: a diff recorded at 10 MiB that comes to 20 MiB
// must not sit on a 20 MiB buffer against a 10 MiB reservation (the
// challenge of #161).
func TestDiffReservationCoversWhatIsAllocated(t *testing.T) {
	const account, worker, id = "acc", "wrk", "req"
	d := NewDiffs(nil, nil, DiffConfig{}, slog.New(slog.DiscardHandler))
	c := &diffCall{workerID: worker, accountID: account, maxBytes: d.cfg.MaxBytes, done: make(chan struct{}),
		reserved: d.initialReserve(10 << 20)}
	c.data = make([]byte, 0, 10<<20)
	d.calls[id], d.used, d.accountBytes[account] = c, c.reserved, c.reserved

	data := make([]byte, workerws.MaxFilesPartBytes-4<<10)
	sent := 0
	for part := uint32(0); sent+len(data) <= workerws.MaxDiffBytes; part++ {
		d.FromWorker(context.Background(), 0, worker, &workerv1.DiffReply{RequestId: id, Part: part, Data: data})
		sent += len(data)
		if c.finished {
			t.Fatalf("after %d bytes: %v", sent, c.err)
		}
		if int64(cap(c.data)) > c.reserved {
			t.Fatalf("after %d bytes: %d allocated against %d reserved", sent, cap(c.data), c.reserved)
		}
		if d.used != c.reserved || d.accountBytes[account] != c.reserved {
			t.Fatalf("after %d bytes: used %d, the account %d, the call %d", sent, d.used, d.accountBytes[account], c.reserved)
		}
	}
	if len(c.data) != sent || sent <= 10<<20 {
		t.Fatalf("kept %d of %d bytes", len(c.data), sent)
	}
}
