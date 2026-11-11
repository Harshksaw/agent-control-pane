package runs_test

import (
	"context"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
)

// The owner's inbox holds the oldest MaxPendingApprovals pending requests
// and says there are more; a request leaves it at its expiry, on the
// control plane's clock.
func TestPendingApprovalsCappedAndExpire(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	v, id := f.running(time.Hour)
	for range runs.MaxPendingApprovals + 1 {
		f.send(instA, askedAlone(askedMsg(id, ids.New(ids.ApprovalRequest))))
	}
	list, more, err := f.svc.PendingApprovals(ctx, f.account)
	if err != nil || len(list) != runs.MaxPendingApprovals || !more {
		t.Fatalf("pending = %d, %v, %v; want %d and more", len(list), more, err, runs.MaxPendingApprovals)
	}
	for i, p := range list {
		if p.RunID != v.Run.ID || p.RunTask != v.Run.Task || !p.Request.Pending() || (i > 0 && p.Request.ID < list[i-1].Request.ID) {
			t.Fatalf("[%d] = %+v", i, p)
		}
	}
	if other, more, err := f.svc.PendingApprovals(ctx, ids.New(ids.Account)); err != nil || len(other) != 0 || more {
		t.Errorf("another account's pending = %+v, %v, %v", other, more, err)
	}

	f.clock.Advance(30*time.Minute - time.Millisecond)
	if list, _, _ := f.svc.PendingApprovals(ctx, f.account); len(list) != runs.MaxPendingApprovals {
		t.Errorf("before the expiry: %d pending", len(list))
	}
	f.clock.Advance(time.Millisecond)
	if list, more, err := f.svc.PendingApprovals(ctx, f.account); err != nil || len(list) != 0 || more {
		t.Errorf("at the expiry: %d pending, %v, %v; want none", len(list), more, err)
	}
}
