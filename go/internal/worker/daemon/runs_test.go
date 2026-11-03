package daemon_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
)

// fakeRuns stands in for the executor and its bridge, and records how it
// was stopped.
type fakeRuns struct {
	noHooks
	runUser bool

	mu       sync.Mutex
	instance string
	stopped  []executor.StopReason
}

func (f *fakeRuns) RunUser() bool { return f.runUser }
func (f *fakeRuns) Busy() bool    { return false }

func (f *fakeRuns) Shutdown(reason executor.StopReason) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, reason)
	return nil
}

func (f *fakeRuns) stops() []executor.StopReason {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.stopped)
}

// opens returns an OpenRuns that hands out runs, or fails with err.
func opens(runs *fakeRuns, err error) func(context.Context, daemon.Config, string, *slog.Logger) (daemon.SupervisedRuns, error) {
	return func(_ context.Context, _ daemon.Config, instanceID string, _ *slog.Logger) (daemon.SupervisedRuns, error) {
		if err != nil {
			return nil, err
		}
		runs.mu.Lock()
		runs.instance = instanceID
		runs.mu.Unlock()
		return runs, nil
	}
}

func TestLoadConfigManagedRuns(t *testing.T) {
	load := func(env map[string]string) (daemon.Config, error) {
		env["RO_WORKER_STATE_DIR"] = t.TempDir()
		return daemon.LoadConfig(config.FromMap(env))
	}
	cfg, err := load(map[string]string{})
	if err != nil || cfg.ManagedRuns || cfg.ExecutionsDir != "" {
		t.Fatalf("default: managed runs %v, executions dir %q, %v: want off (D-062)", cfg.ManagedRuns, cfg.ExecutionsDir, err)
	}
	if cfg, _ := load(map[string]string{"RO_MANAGED_RUNS": "true"}); cfg.ManagedRuns {
		t.Fatal("RO_MANAGED_RUNS=true turned them on; only on does")
	}
	cfg, err = load(map[string]string{"RO_MANAGED_RUNS": "on", "XDG_DATA_HOME": "/data"})
	if err != nil || !cfg.ManagedRuns || cfg.ExecutionsDir != filepath.Join("/data", "remote-orchestrator", "executions") {
		t.Fatalf("on: managed runs %v, executions dir %q, %v", cfg.ManagedRuns, cfg.ExecutionsDir, err)
	}
	cfg, err = load(map[string]string{"RO_MANAGED_RUNS": "on", "RO_EXECUTIONS_DIR": "/srv/executions"})
	if err != nil || cfg.ExecutionsDir != "/srv/executions" {
		t.Fatalf("RO_EXECUTIONS_DIR: %q, %v", cfg.ExecutionsDir, err)
	}
	if _, err := load(map[string]string{"RO_MANAGED_RUNS": "on", "RO_EXECUTIONS_DIR": "executions"}); err == nil {
		t.Fatal("a relative RO_EXECUTIONS_DIR was accepted")
	}
	// With supervised runs off nothing uses it, and the worker starts.
	if _, err := load(map[string]string{"RO_EXECUTIONS_DIR": "executions"}); err != nil {
		t.Fatalf("a relative RO_EXECUTIONS_DIR with runs off: %v", err)
	}
}

// runWorker runs the worker against cp until the test ends, and returns
// its hello.
func runWorker(t *testing.T, cfg daemon.Config, cp *fakeControlPlane) (*workerv1.WorkerHello, func() error) {
	t.Helper()
	saveCredential(t, cfg.StateDir, cp.URL)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- daemon.RunWithBackend(ctx, cfg, quietLog(), sessiontest.NewBackend(nil)) }()
	stopped := false
	var runErr error
	stop := func() error {
		if !stopped {
			stopped = true
			cancel()
			runErr = <-done
		}
		return runErr
	}
	t.Cleanup(func() { _ = stop() })
	select {
	case h := <-cp.hellos:
		return h, stop
	case <-time.After(5 * time.Second):
		t.Fatal("no hello")
		return nil, nil
	}
}

// Off, the default, the worker builds no executor and its hello lists
// neither managed_runs nor isolation_run_user (D-062).
func TestManagedRunsOffBuildsNothing(t *testing.T) {
	cfg := runConfig(t)
	cfg.OpenRuns = func(context.Context, daemon.Config, string, *slog.Logger) (daemon.SupervisedRuns, error) {
		t.Error("supervised runs were built with RO_MANAGED_RUNS off")
		return nil, errors.New("off")
	}
	hello, _ := runWorker(t, cfg, newFakeControlPlane(t))
	if f := hello.GetCapabilities().GetFeatures(); slices.Contains(f, workerws.FeatureManagedRuns) || slices.Contains(f, workerws.FeatureIsolationRunUser) {
		t.Fatalf("features = %v", f)
	}
}

// On, the worker builds them for this process's instance, lists
// managed_runs (and isolation_run_user when the run user's check passed),
// and stops them on its way out.
func TestManagedRunsOnAreListedAndStoppedAtShutdown(t *testing.T) {
	runs := &fakeRuns{runUser: true}
	cfg := runConfig(t)
	cfg.ManagedRuns, cfg.OpenRuns = true, opens(runs, nil)
	hello, stop := runWorker(t, cfg, newFakeControlPlane(t))
	if f := hello.GetCapabilities().GetFeatures(); !slices.Contains(f, workerws.FeatureManagedRuns) || !slices.Contains(f, workerws.FeatureIsolationRunUser) {
		t.Fatalf("features = %v", f)
	}
	runs.mu.Lock()
	instance := runs.instance
	runs.mu.Unlock()
	if instance == "" || instance != hello.GetInstanceId() {
		t.Fatalf("runs built for instance %q, hello says %q", instance, hello.GetInstanceId())
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if got := runs.stops(); !slices.Equal(got, []executor.StopReason{executor.StopWorkerShutdown}) {
		t.Fatalf("stopped for %v, want worker_shutdown", got)
	}
}

// An executor that cannot be built leaves supervised runs off, and the
// worker still connects for its terminals.
func TestManagedRunsThatCannotBeBuiltAreLeftOff(t *testing.T) {
	cfg := runConfig(t)
	cfg.ManagedRuns, cfg.OpenRuns = true, opens(nil, errors.New("no lingering"))
	hello, _ := runWorker(t, cfg, newFakeControlPlane(t))
	if f := hello.GetCapabilities().GetFeatures(); slices.Contains(f, workerws.FeatureManagedRuns) {
		t.Fatalf("features = %v", f)
	}
}

// The exit-3 path, a refused credential, stops every execution as revoked
// (failure model F11).
func TestRefusedCredentialStopsRunsAsRevoked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	runs := &fakeRuns{}
	cfg := runConfig(t)
	cfg.ManagedRuns, cfg.OpenRuns = true, opens(runs, nil)
	saveCredential(t, cfg.StateDir, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := daemon.RunWithBackend(ctx, cfg, quietLog(), sessiontest.NewBackend(nil))
	if !errors.Is(err, connection.ErrCredentialRefused) {
		t.Fatalf("err = %v, want ErrCredentialRefused", err)
	}
	if got := runs.stops(); !slices.Equal(got, []executor.StopReason{executor.StopRevoked}) {
		t.Fatalf("stopped for %v, want revoked", got)
	}
}

// The executions folder never overlaps the state directory, which holds
// the worker's credential; without one nothing is built.
func TestOpenRunsRefusesAnExecutionsDirNextToTheCredential(t *testing.T) {
	state := t.TempDir()
	// A symlink to the state directory: the same folder by another name.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(state, link); err != nil {
		t.Fatal(err)
	}
	runs := filepath.Join(t.TempDir(), "runs")
	for _, dir := range []string{"", state, filepath.Join(state, "executions"), filepath.Dir(state),
		filepath.Join(link, "not", "made", "yet"), runs, filepath.Join(runs, "executions")} {
		cfg := daemon.Config{StateDir: state, ExecutionsDir: dir, RunsDir: runs}
		if _, err := daemon.OpenRunsForTest(context.Background(), cfg, "inst_x", quietLog()); err == nil ||
			(dir != "" && !strings.Contains(err.Error(), "overlap")) {
			t.Errorf("executions dir %q: err = %v", dir, err)
		}
	}
}
