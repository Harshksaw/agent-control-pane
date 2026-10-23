package daemon

import (
	"testing"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// A control plane that lists worker_release offers that field, even when it
// is empty (nothing published) and server_version is a release; one from
// before D-040 offers its own version.
func TestOfferedRelease(t *testing.T) {
	for _, tc := range []struct {
		name string
		w    *workerv1.WorkerWelcome
		want string
	}{
		{"dev build of main", &workerv1.WorkerWelcome{ServerVersion: "0.0.0-dev+abc", WorkerRelease: "v1.2.0", Features: []string{workerws.FeatureWorkerRelease}}, "v1.2.0"},
		{"nothing published", &workerv1.WorkerWelcome{ServerVersion: "v1.3.0", Features: []string{workerws.FeatureWorkerRelease}}, ""},
		{"before D-040", &workerv1.WorkerWelcome{ServerVersion: "v1.1.0", WorkerRelease: "v9.9.9"}, "v1.1.0"},
	} {
		if got := offeredRelease(tc.w); got != tc.want {
			t.Errorf("%s: offeredRelease = %q, want %q", tc.name, got, tc.want)
		}
	}
}
