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
	"fmt"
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
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
)

// Config is ro-worker's configuration. See .env.example.
type Config struct {
	LogLevel        string
	LogFormat       string
	ControlPlaneURL string
	// WorkerID overrides the persisted identity. Intended for tests and
	// ephemeral cloud workers whose identity is assigned externally.
	WorkerID    string
	StateDir    string
	DisplayName string
}

// LoadConfig reads configuration from env.
func LoadConfig(e *config.Env) (Config, error) {
	c := Config{
		LogLevel:        e.String("RO_LOG_LEVEL", "info"),
		LogFormat:       e.String("RO_LOG_FORMAT", "json"),
		ControlPlaneURL: e.String("RO_CONTROL_PLANE_URL", "http://127.0.0.1:8080"),
		WorkerID:        e.String("RO_WORKER_ID", ""),
		StateDir:        e.String("RO_WORKER_STATE_DIR", ""),
		DisplayName:     e.String("RO_WORKER_DISPLAY_NAME", ""),
	}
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

// Run keeps the worker connected until ctx is cancelled.
func Run(ctx context.Context, cfg Config, log *slog.Logger) error {
	workerID, err := ResolveWorkerID(cfg, log)
	if err != nil {
		return err
	}
	log = log.With(slog.String(logging.WorkerID, workerID))
	hello := &workerv1.WorkerHello{
		WorkerId:                  workerID,
		WorkerVersion:             version.Version,
		SupportedProtocolVersions: []string{worker.ProtocolV1},
		Os:                        runtime.GOOS,
		Architecture:              runtime.GOARCH,
		DisplayName:               cfg.DisplayName,
		Capabilities: &workerv1.WorkerCapabilities{
			// No agent adapters or features exist yet; report none rather
			// than claim what the worker cannot do.
			Agents:    []string{},
			Features:  []string{},
			Resources: &workerv1.WorkerResources{CpuCount: uint32(runtime.NumCPU())},
		},
	}
	log.Info("ro-worker starting", slog.String("version", version.Version),
		slog.String("os", runtime.GOOS), slog.String("architecture", runtime.GOARCH),
		slog.String("control_plane_url", cfg.ControlPlaneURL))

	err = connection.Run(ctx, connection.Config{ControlPlaneURL: cfg.ControlPlaneURL, Hello: hello, Log: log})
	if err == nil {
		log.Info("ro-worker stopped")
	}
	return err
}
