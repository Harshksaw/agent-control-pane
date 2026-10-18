// Package daemon is ro-worker's composition root: load configuration and
// identity, describe the host, and keep a session with the control plane
// until told to stop.
//
// It is written to run unattended under a service manager (systemd, launchd,
// Windows Service): no terminal interaction, logs to stderr, configuration
// from the environment, stops cleanly on context cancellation.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"runtime"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/domain/worker"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/ids"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/agents"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
)

// Config is ro-worker's configuration. See .env.example.
type Config struct {
	LogLevel  string
	LogFormat string
	// ControlPlaneURL, if set (RO_CONTROL_PLANE_URL), overrides the server
	// URL that `ro-worker join` stored with the credential.
	ControlPlaneURL string
	// WorkerID overrides the persisted identity. Intended for tests and
	// ephemeral cloud workers whose identity is assigned externally.
	WorkerID    string
	StateDir    string
	DisplayName string
	// Session configures the terminal session the worker runs. Run refuses
	// to start when it is invalid (unknown RO_AGENT, no RO_WORKSPACE_DIR).
	Session session.Config
	// MinBackoff and MaxBackoff bound reconnect delays; zero uses the
	// connection's defaults. For tests.
	MinBackoff, MaxBackoff time.Duration
	// Executions, if set, runs supervised executions, and the worker then
	// lists managed_runs in its hello. Nil until the executor exists
	// (supervised-runs plan, A6), so no worker advertises managed runs yet.
	Executions connection.Hooks
}

// LoadConfig reads configuration from env.
func LoadConfig(e *config.Env) (Config, error) {
	c := Config{
		LogLevel:        e.String("RO_LOG_LEVEL", "info"),
		LogFormat:       e.String("RO_LOG_FORMAT", "json"),
		ControlPlaneURL: e.String("RO_CONTROL_PLANE_URL", ""),
		WorkerID:        e.String("RO_WORKER_ID", ""),
		StateDir:        e.String("RO_WORKER_STATE_DIR", ""),
		DisplayName:     e.String("RO_WORKER_DISPLAY_NAME", ""),
	}
	c.Session = session.Config{
		Agent:       e.String("RO_AGENT", "claude-code"),
		TmuxSession: e.String("RO_TMUX_SESSION", "ro-main"),
		// Required by Run, not here: "ro worker status" loads this config
		// too and has no workspace.
		WorkspaceDir: e.String("RO_WORKSPACE_DIR", ""),
		HistoryLimit: e.Int("RO_TMUX_HISTORY_LIMIT", 50000),
	}
	c.Session.SnapshotLines = e.Int("RO_SNAPSHOT_LINES", c.Session.HistoryLimit)
	if c.WorkerID != "" && !ids.Valid(ids.Worker, c.WorkerID) {
		return c, fmt.Errorf("RO_WORKER_ID %q is not a valid worker id (worker_ + 26 base32 chars)", c.WorkerID)
	}
	if c.StateDir == "" {
		dir, err := identity.DefaultStateDir()
		if err != nil {
			return c, err
		}
		c.StateDir = dir
	}
	if c.DisplayName == "" {
		c.DisplayName, _ = os.Hostname()
	}
	return c, e.Err()
}

// ResolveWorkerID returns the configured override or the persisted identity,
// creating one on first run.
func ResolveWorkerID(cfg Config, log *slog.Logger) (string, error) {
	if cfg.WorkerID != "" {
		return cfg.WorkerID, nil
	}
	id, created, err := identity.LoadOrCreate(cfg.StateDir, time.Now())
	if err != nil {
		return "", fmt.Errorf("worker identity in %s: %w", cfg.StateDir, err)
	}
	if created {
		log.Info("generated new worker identity", slog.String(logging.WorkerID, id.WorkerID), slog.String("state_dir", cfg.StateDir))
	}
	return id.WorkerID, nil
}

// Run starts the terminal session and keeps the worker connected until ctx
// is cancelled. It refuses to start on an invalid session configuration.
func Run(ctx context.Context, cfg Config, log *slog.Logger) error {
	return run(ctx, cfg, log, nil)
}

// RunWithBackend is Run with the terminal session on b instead of tmux. For
// tests that drive a whole worker with a fake terminal.
func RunWithBackend(ctx context.Context, cfg Config, log *slog.Logger, b session.Backend) error {
	return run(ctx, cfg, log, b)
}

func run(ctx context.Context, cfg Config, log *slog.Logger, b session.Backend) error {
	// The session is checked first: a worker that cannot run its agent
	// should not register as one that can.
	var rt *session.Runtime
	if b == nil {
		var err error
		if rt, err = session.New(cfg.Session, log); err != nil {
			return err
		}
	} else {
		rt = session.NewWithBackend(cfg.Session, log, b)
	}
	release, err := identity.LockStateDir(cfg.StateDir)
	if err != nil {
		return err
	}
	defer release()
	cred, err := identity.LoadCredential(cfg.StateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("this worker has not joined an account (no %s in %s); run: ro-worker join --server https://<your domain> (and approve it in the browser), or use the code from Add worker with --code XXXX-XXXX",
			identity.CredentialFileName, cfg.StateDir)
	}
	if err != nil {
		return err
	}
	serverURL := cred.ServerURL
	if cfg.ControlPlaneURL != "" {
		serverURL = cfg.ControlPlaneURL
	}
	workerID, err := ResolveWorkerID(cfg, log)
	if err != nil {
		return err
	}
	// A new instance id for every process start: the control plane tells a
	// reconnect of this process from a second copy of the worker by it.
	instanceID := identity.NewInstanceID()
	log = log.With(slog.String(logging.WorkerID, workerID), slog.String("instance_id", instanceID))
	hello := &workerv1.WorkerHello{
		WorkerId:                  workerID,
		WorkerVersion:             version.Version,
		SupportedProtocolVersions: []string{worker.ProtocolV1},
		Os:                        runtime.GOOS,
		Architecture:              runtime.GOARCH,
		DisplayName:               cfg.DisplayName,
		InstanceId:                instanceID,
		Capabilities: &workerv1.WorkerCapabilities{
			Agents:    agents.Names(),
			Features:  helloFeatures(cfg.Executions != nil),
			Resources: &workerv1.WorkerResources{CpuCount: uint32(runtime.NumCPU())},
		},
	}
	log.Info("ro-worker starting", slog.String("version", version.Version),
		slog.String("os", runtime.GOOS), slog.String("architecture", runtime.GOARCH),
		slog.String("control_plane_url", serverURL),
		slog.String("agent_type", cfg.Session.Agent), slog.String("tmux_session", cfg.Session.TmuxSession),
		slog.String("workspace_dir", cfg.Session.WorkspaceDir))

	// The runtime is created once and outlives every connection: a
	// reconnect must not restart the agent's terminal.
	if err := rt.Start(ctx); err != nil {
		return fmt.Errorf("start terminal session: %w", err)
	}
	defer func() { _ = rt.Close() }()

	err = connection.Run(ctx, connection.Config{
		ControlPlaneURL: serverURL, Secret: cred.Secret, Hello: hello, Log: log,
		MinBackoff: cfg.MinBackoff, MaxBackoff: cfg.MaxBackoff,
		Session: rt, Executions: cfg.Executions,
	})
	switch {
	case err == nil:
		log.Info("ro-worker stopped")
	case errors.Is(err, connection.ErrCredentialRefused):
		log.Error("worker credential refused; run ro-worker join again")
	}
	return err
}

// helloFeatures lists what this worker can do. managed_runs is listed only
// with an executor, so a control plane never sends runs to a worker that
// cannot run them.
func helloFeatures(managedRuns bool) []string {
	features := []string{"pty", "tmux"}
	if managedRuns {
		features = append(features, workerws.FeatureManagedRuns)
	}
	return features
}
