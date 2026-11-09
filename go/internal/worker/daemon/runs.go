package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/runbridge"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/signin"
)

// Supervised runs (D-062): with RO_MANAGED_RUNS=on the worker builds the
// executor at start, with the bridge to its connection (runbridge), and
// lists managed_runs in its hello. Off, the default, it builds nothing and
// runs no probe.

// SupervisedRuns is what the worker needs of supervised runs: the
// connection's hooks, whether executions can run as the run user (the
// hello's isolation_run_user), whether one is running (a self-update and a
// restart wait), and the stop at the end.
type SupervisedRuns interface {
	connection.Hooks
	RunUser() bool
	Busy() bool
	// Shutdown stops every execution for reason and waits until each has
	// ended: StopRevoked on the exit-3 path (failure model F11),
	// StopWorkerShutdown otherwise.
	Shutdown(reason executor.StopReason) error
}

// defaultExecutionsDir is RO_EXECUTIONS_DIR's default: under the user's
// data directory ($XDG_DATA_HOME, or ~/.local/share), never under the state
// directory (~/.config/...), which holds the worker's credential.
func defaultExecutionsDir(xdgDataHome string) string {
	if xdgDataHome != "" && filepath.IsAbs(xdgDataHome) {
		return filepath.Join(xdgDataHome, "remote-orchestrator", "executions")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", "remote-orchestrator", "executions")
}

// openRuns builds the executor and its bridge: the host's containment, the
// run user's self-check (a failure leaves executions without the run
// user), and the executions folder.
func openRuns(ctx context.Context, cfg Config, instanceID string, log *slog.Logger) (SupervisedRuns, error) {
	root := cfg.ExecutionsDir
	if root == "" {
		return nil, errors.New("no folder for executions: set RO_EXECUTIONS_DIR")
	}
	if overlaps(root, cfg.StateDir) {
		return nil, fmt.Errorf("RO_EXECUTIONS_DIR %s and the state directory %s overlap: an agent can read what is next to its worktree, and the state directory holds the worker's credential", root, cfg.StateDir)
	}
	if cfg.RunsDir != "" && overlaps(root, cfg.RunsDir) {
		return nil, fmt.Errorf("RO_EXECUTIONS_DIR %s and RO_RUNS_DIR %s overlap: the run user's clones and the worker's own worktrees must stay apart (D-049)", root, cfg.RunsDir)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create the executions folder: %w", err)
	}
	containment, capability := hostContainment(ctx)
	if containment == nil || !capability.ManagedRuns {
		return nil, fmt.Errorf("no containment for executions: %s", capability.Reason)
	}
	if !capability.VerifiedStops {
		log.Warn("executions run in the process-group fallback: their stops are not verified", slog.String("reason", capability.Reason))
	}
	runUser, err := executor.ProbeRunUser(ctx, capability, executor.RunUser{RunsDir: cfg.RunsDir})
	if err != nil {
		log.Warn("executions cannot run as the run user here, so no real agent can run supervised (D-049)", slog.Any("error", err))
		runUser = nil
	}
	return runbridge.Open(executor.Config{
		StateDir:      cfg.StateDir,
		WorkspaceRoot: root,
		InstanceID:    instanceID,
		Agents:        executor.AdapterAgents,
		Containment:   containment,
		RunUser:       runUser,
		// Each run's sign-in, found at dispatch (D-077): the worker's own
		// environment and home, and a setup-token in its state directory.
		Credentials: signin.Sources{StateDir: cfg.StateDir},
		Logger:      log,
	}, runbridge.Options{Log: log})
}

// startRuns builds supervised runs when RO_MANAGED_RUNS=on and no test
// hook is set. A failure is logged and leaves them off: the worker still
// serves its terminals (D-062).
func startRuns(ctx context.Context, cfg Config, instanceID string, log *slog.Logger) SupervisedRuns {
	if !cfg.ManagedRuns || cfg.Executions != nil {
		return nil
	}
	open := cfg.OpenRuns
	if open == nil {
		open = openRuns
	}
	runs, err := open(ctx, cfg, instanceID, log)
	if err != nil {
		log.Error("supervised runs are off: the executor cannot be built", slog.Any("error", err))
		return nil
	}
	log.Info("supervised runs are on (RO_MANAGED_RUNS=on)", slog.Bool("run_user", runs.RunUser()))
	return runs
}

// overlaps reports whether either folder is the other or inside it, once
// symlinks in the part of each path that exists are resolved.
func overlaps(a, b string) bool {
	in := func(dir, parent string) bool {
		rel, err := filepath.Rel(parent, dir)
		return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
	}
	a, b = resolved(a), resolved(b)
	return in(a, b) || in(b, a)
}

// resolved is path, absolute and clean, with the symlinks of its deepest
// existing ancestor resolved: the folder it is, or will be once made.
func resolved(path string) string {
	p, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	var rest []string
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(append([]string{r}, rest...)...)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Clean(path)
		}
		rest = append([]string{filepath.Base(p)}, rest...)
		p = parent
	}
}
