package postgres

import (
	"context"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
)

// BackendPID is the PostgreSQL backend serving tx, for tests that watch
// what it blocks.
func BackendPID(ctx context.Context, t store.Tx) (int32, error) {
	var pid int32
	err := t.(*tx).QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid)
	return pid, err
}
