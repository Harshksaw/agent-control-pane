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
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/contextslot"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/hometools"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/pty"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/rundiff"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/slots"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/update"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/usage"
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
	// Its agent and folder are what the main slot starts when tmux runs
	// nothing; a running session announces what it records (D-035).
	Session session.Config
	// ProjectsDir is the root the browser may choose agent folders under
	// (RO_PROJECTS_DIR); empty means the home directory.
	ProjectsDir string
	// RunsDir is where supervised runs keep their clones (RO_RUNS_DIR,
	// D-049). The file browser never runs git at or under it.
	RunsDir string
	// MaxTerminals is how many agents may run at once, the main one
	// included (RO_MAX_TERMINALS, default 4).
	MaxTerminals int
	// LookPath finds an agent's program; nil means exec.LookPath. For tests.
	LookPath func(string) (string, error)
	// HomeWorker turns the Home tab on under RunWithBackend(s), as the path
	// its agent would run as `ro-worker mcp` (D-046). With tmux the worker
	// uses its own path and ignores this. For tests.
	HomeWorker string
	// MinBackoff and MaxBackoff bound reconnect delays; zero uses the
	// connection's defaults. For tests.
	MinBackoff, MaxBackoff time.Duration
	// ManagedRuns turns supervised runs on (RO_MANAGED_RUNS=on, D-062):
	// the worker builds the executor at start and lists managed_runs in
	// its hello. Off, the default, it builds nothing and runs no probe.
	ManagedRuns bool
	// Shell allows plain-shell terminals (D-075): on unless RO_SHELL=off. The
	// dashboard is offered "shell" on a worker that reports it.
	Shell bool
	// ExecutionsDir holds each execution's worktree and agent config
	// directory (RO_EXECUTIONS_DIR; default $XDG_DATA_HOME, else
	// ~/.local/share, /remote-orchestrator/executions). It must not overlap
	// the state directory, which holds the worker's credential.
	ExecutionsDir string
	// OpenRuns builds supervised runs when ManagedRuns is on; nil builds
	// the executor and its bridge to the connection. For tests.
	OpenRuns func(ctx context.Context, cfg Config, instanceID string, log *slog.Logger) (SupervisedRuns, error)
	// Executions, if set, runs supervised executions, and the worker then
	// lists managed_runs in its hello, and isolation_run_user if it has a
	// RunUser() method that says so. Run sets it from OpenRuns when
	// ManagedRuns is on; set directly, it is a test's, and ManagedRuns is
	// not consulted.
	Executions connection.Hooks
	// AutoUpdate is false when RO_AUTO_UPDATE=off is set (D-033), which
	// turns self-update off and locks it off: the dashboard's switch cannot
	// turn it on (D-057). When true, the owner's setting in the state
	// directory's auto-update file decides, and with none it is on.
	AutoUpdate bool
	// UsageOff turns AI usage reporting off (RO_USAGE=off, D-053): nothing
	// is run and the report says so. UsageQuotaOff skips the plan windows
	// (RO_USAGE_QUOTA=off).
	UsageOff, UsageQuotaOff bool
	// UsageReader is RO_USAGE_READER (D-058): auto (the default), native or
	// codeburn. An unknown value is auto, with a warning.
	UsageReader string
	// UsageFirstRead and UsageInterval replace the usage schedule (30 s after
	// a welcome, then every 5 minutes). For tests.
	UsageFirstRead, UsageInterval time.Duration
	// DownloadURL is where releases are fetched from (RO_DOWNLOAD_URL);
	// empty means the server URL plus /downloads.
	DownloadURL string
	// Binary is the running ro-worker's resolved path, set by main; empty
	// turns self-update off.
	Binary string
	// Version overrides version.Version, and ReleaseKeys the built-in
	// release keys. For tests that run a control plane in the same process.
	Version     string
	ReleaseKeys []ed25519.PublicKey
}

// MaxTerminalsLimit bounds RO_MAX_TERMINALS. On every connect each slot
// queues its announce on the connection's control queue (16 frames, shared
// with heartbeats) without blocking; more slots than fit would leave some
// unannounced until the next reconnect.
const MaxTerminalsLimit = 12

// ErrRestartForUpdate is returned by Run when a new binary has been put in
// place (or the previous one restored): the caller re-execs Config.Binary.
var ErrRestartForUpdate = errors.New("restart into the updated ro-worker")

// ErrRestart is returned by Run when the owner asked for a restart from the
// dashboard (D-057): the caller re-execs Config.Binary, as for an update.
// The agents keep running in tmux, and the new process announces them.
var ErrRestart = errors.New("restart at the owner's request")

// LoadConfig reads configuration from env.
func LoadConfig(e *config.Env) (Config, error) {
	c := Config{
		LogLevel:        e.String("RO_LOG_LEVEL", "info"),
		LogFormat:       e.String("RO_LOG_FORMAT", "json"),
		ControlPlaneURL: e.String("RO_CONTROL_PLANE_URL", ""),
		WorkerID:        e.String("RO_WORKER_ID", ""),
		StateDir:        e.String("RO_WORKER_STATE_DIR", ""),
		DisplayName:     e.String("RO_WORKER_DISPLAY_NAME", ""),
		AutoUpdate:      e.String("RO_AUTO_UPDATE", "on") != "off",
		UsageOff:        e.String("RO_USAGE", "on") == "off",
		UsageQuotaOff:   e.String("RO_USAGE_QUOTA", "on") == "off",
		UsageReader:     e.String("RO_USAGE_READER", "auto"),
		DownloadURL:     e.String("RO_DOWNLOAD_URL", ""),
		ProjectsDir:     e.String("RO_PROJECTS_DIR", ""),
		RunsDir:         e.String("RO_RUNS_DIR", files.DefaultRunsDir),
		MaxTerminals:    e.Int("RO_MAX_TERMINALS", 4),
		ManagedRuns:     e.String("RO_MANAGED_RUNS", "off") == "on",
		Shell:           e.String("RO_SHELL", "on") != "off",
		ExecutionsDir:   e.String("RO_EXECUTIONS_DIR", ""),
	}
	// Only supervised runs use it: a worker with them off starts whatever
	// it says.
	if c.ManagedRuns {
		if c.ExecutionsDir != "" && !filepath.IsAbs(c.ExecutionsDir) {
			return c, fmt.Errorf("RO_EXECUTIONS_DIR %q is relative; it must be an absolute path", c.ExecutionsDir)
		}
		if c.ExecutionsDir == "" {
			c.ExecutionsDir = defaultExecutionsDir(e.String("XDG_DATA_HOME", ""))
		}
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
	if c.Session.Agent == agents.Shell && !c.Shell {
		return c, errors.New("RO_AGENT=shell conflicts with RO_SHELL=off")
	}
	if c.MaxTerminals < 1 || c.MaxTerminals > MaxTerminalsLimit {
		return c, fmt.Errorf("RO_MAX_TERMINALS is %d; it must be between 1 and %d", c.MaxTerminals, MaxTerminalsLimit)
	}
	// A relative folder would match no resolved path, and so turn off the
	// file browser's rule that git never runs under it (D-050).
	if !filepath.IsAbs(c.RunsDir) {
		return c, fmt.Errorf("RO_RUNS_DIR %q is relative; it must be an absolute path", c.RunsDir)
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
	// The hello carries it as a protobuf string, which must be UTF-8.
	c.DisplayName = strings.ToValidUTF8(c.DisplayName, "\uFFFD")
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
	return run(ctx, cfg, log, func(session.Config) session.Backend { return b })
}

// RunWithBackends is Run with each terminal slot on the backend newBackend
// returns for it, instead of tmux. For tests that run several agents.
func RunWithBackends(ctx context.Context, cfg Config, log *slog.Logger, newBackend func(session.Config) session.Backend) error {
	return run(ctx, cfg, log, newBackend)
}

func run(ctx context.Context, cfg Config, log *slog.Logger, newBackend func(session.Config) session.Backend) error {
	if cfg.Version == "" {
		cfg.Version = version.Version
	}
	// The state directory is locked before anything reads or changes it:
	// deciding the main slot may remove main-slot.json, which a second copy
	// of this worker must not do to the running one.
	release, err := identity.LockStateDir(cfg.StateDir)
	if err != nil {
		return err
	}
	defer release()
	// The session is checked before registering: a worker that cannot run
	// its agent should not register as one that can.
	env := slots.Slot{Agent: cfg.Session.Agent, Dir: cfg.Session.WorkspaceDir}
	mcfg := session.ManagerConfig{
		Main: cfg.Session, EnvMain: env, StateDir: cfg.StateDir,
		Max: cfg.MaxTerminals, LookPath: cfg.lookPath(), Shell: cfg.Shell,
	}
	if newBackend == nil {
		if cfg.Session.WorkspaceDir != "" {
			roots := projectRoots(cfg, log)
			mcfg.Main, mcfg.Roots = decideMain(ctx, cfg, roots, log), roots
		}
		if err := mcfg.Main.Validate(); err != nil {
			return err
		}
		mcfg.List = func(ctx context.Context) ([]pty.SessionInfo, error) {
			return pty.Tmux{}.ListSessions(ctx, slots.OptionAgent, slots.OptionDir, slots.OptionRole)
		}
		mcfg.HomeWorker = homeWorker(log)
	} else {
		mcfg.NewBackend = newBackend
		if fi, err := os.Stat(cfg.Session.WorkspaceDir); err == nil && fi.IsDir() {
			mcfg.Roots = projectRoots(cfg, log)
		}
		if cfg.HomeWorker != "" && hometools.Supported {
			mcfg.HomeWorker = cfg.HomeWorker
		}
	}
	if mcfg.HomeWorker != "" {
		// The Home socket renews its token before each Home agent starts.
		mcfg.HomeStarting = func() error { return hometools.RenewToken(cfg.StateDir) }
	}
	slotsRunner := session.NewManager(mcfg, log)
	// The file browser (D-047) needs the folders it may show.
	var fileBrowser *files.Service
	// The context slot (D-069) needs them too.
	var contextSlots *contextslot.Service
	if mcfg.Roots != nil {
		fileBrowser = files.New(files.Config{Roots: *mcfg.Roots, RunsDir: cfg.RunsDir}, log)
		defer func() { _ = fileBrowser.Close() }()
		contextSlots = contextslot.New(contextslot.Config{Roots: *mcfg.Roots, Forbidden: contextSlotForbidden(cfg)}, log)
		defer func() { _ = contextSlots.Close() }()
	}
	// The Home agent's tools (D-046): the socket its MCP server calls, and
	// the commands it sends to the control plane.
	var homeCommands *hometools.Commands
	if mcfg.HomeWorker != "" && fileBrowser != nil {
		homeCommands = hometools.NewCommands()
		tools := &hometools.Tools{Slots: slotsRunner, Roots: *mcfg.Roots, Files: fileBrowser, Commands: homeCommands}
		srv, err := hometools.Listen(cfg.StateDir, slotsRunner, tools, log)
		if err != nil {
			log.Warn("this worker offers no Home tab: its tools cannot listen", slog.Any("error", err))
			homeCommands = nil
		} else {
			defer func() { _ = srv.Close() }()
		}
	}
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
	if cfg.Binary != "" {
		rolledBack, err := update.Startup(cfg.StateDir, cfg.Binary, cfg.Version)
		if err != nil {
			log.Warn("reading the update state", slog.Any("error", err))
		}
		if rolledBack {
			log.Error("this version failed to start three times; restored the previous ro-worker",
				slog.String("version", cfg.Version))
			return ErrRestartForUpdate
		}
	}
	// A new instance id for every process start: the control plane tells a
	// reconnect of this process from a second copy of the worker by it.
	instanceID := identity.NewInstanceID()
	log = log.With(slog.String(logging.WorkerID, workerID), slog.String("instance_id", instanceID))
	// Supervised runs, with RO_MANAGED_RUNS=on (D-062). Their executions
	// are stopped before the state directory is unlocked: for StopRevoked
	// when the credential is refused (the exit-3 path, failure model F11).
	stopRuns := executor.StopWorkerShutdown
	if runs := startRuns(ctx, cfg, instanceID, log); runs != nil {
		cfg.Executions = runs
		defer func() {
			if err := runs.Shutdown(stopRuns); err != nil {
				log.Warn("stopping supervised runs", slog.Any("error", err))
			}
		}()
	}
	// Run diffs (A10): the hello lists run_diffs exactly when the
	// connection is given them.
	diffs := runDiffs(cfg.Executions)
	hello := &workerv1.WorkerHello{
		WorkerId:                  workerID,
		WorkerVersion:             cfg.Version,
		SupportedProtocolVersions: []string{worker.ProtocolV1},
		Os:                        runtime.GOOS,
		Architecture:              runtime.GOARCH,
		DisplayName:               cfg.DisplayName,
		InstanceId:                instanceID,
		Capabilities: &workerv1.WorkerCapabilities{
			Agents: reportedAgents(cfg.lookPath(), mcfg.Main.Agent, cfg.Shell),
			Features: helloFeatures(can{
				managedRuns: cfg.Executions != nil, runUser: runsAsRunUser(cfg.Executions), fileBrowser: fileBrowser != nil,
				updateControl: cfg.Binary != "", restart: canRestart(cfg), home: homeCommands != nil,
				runDiffs: diffs != nil, contextSlot: contextSlots != nil,
				usageInstall: usage.CanInstallReader(usageMode(cfg), cfg.UsageOff, cfg.UsageQuotaOff),
			}),
			// Every slot counts, the main one included.
			MaxTerminalSessions: uint32(max(cfg.MaxTerminals, 1)),
			Resources:           &workerv1.WorkerResources{CpuCount: uint32(runtime.NumCPU())},
		},
	}
	log.Info("ro-worker starting", slog.String("version", cfg.Version),
		slog.String("os", runtime.GOOS), slog.String("architecture", runtime.GOARCH),
		slog.String("control_plane_url", serverURL),
		slog.String("agent_type", mcfg.Main.Agent), slog.String("tmux_session", mcfg.Main.TmuxSession),
		slog.String("workspace_dir", mcfg.Main.WorkspaceDir), slog.Int("max_terminals", cfg.MaxTerminals))

	// The slots are created once and outlive every connection: a reconnect
	// must not restart an agent's terminal.
	if err := slotsRunner.Start(ctx); err != nil {
		return fmt.Errorf("start terminal session: %w", err)
	}
	defer func() { _ = slotsRunner.Close() }()

	ctx, restart := context.WithCancelCause(ctx)
	defer restart(nil)
	onWelcome, updates, updating := selfUpdate(ctx, cfg, serverURL, log, func() { restart(ErrRestartForUpdate) })

	connCfg := connection.Config{
		ControlPlaneURL: serverURL, Secret: cred.Secret, Hello: hello, Log: log,
		MinBackoff: cfg.MinBackoff, MaxBackoff: cfg.MaxBackoff,
		Session: slotsRunner, Executions: cfg.Executions, OnWelcome: onWelcome,
	}
	if fileBrowser != nil {
		connCfg.Files = fileBrowser // never a nil *files.Service in the interface
	}
	if diffs != nil {
		connCfg.Diffs = diffs
	}
	if contextSlots != nil {
		connCfg.Context = contextSlots // never a nil *contextslot.Service in the interface
	}
	if updates != nil {
		connCfg.Updates = updates
	}
	if homeCommands != nil {
		connCfg.Home = homeCommands
	}
	if canRestart(cfg) {
		// Restart worker (D-057): refused during a supervised run, as an
		// update waits for one.
		connCfg.Restart = &restartControl{
			busy: executionsBusy(cfg), updating: updating, log: log,
			restart: func() { restart(ErrRestart) },
		}
	}
	// AI usage (D-053): every worker can say what it knows, even that CodeBurn
	// is not installed. The agents are read on every read, so an agent
	// installed later counts at once.
	if _, ok := usage.ParseMode(cfg.UsageReader); !ok {
		log.Warn("RO_USAGE_READER is not auto, native or codeburn; reading usage as auto", slog.String("value", cfg.UsageReader))
	}
	reader := usage.NewReader(usage.Config{
		Mode:     usageMode(cfg),
		Version:  cfg.Version,
		Agents:   func() []string { return reportedAgents(cfg.lookPath(), mcfg.Main.Agent, cfg.Shell) },
		Off:      cfg.UsageOff,
		QuotaOff: cfg.UsageQuotaOff,
		Log:      log,
	})
	usageHook := usage.NewHook(reader, cfg.UsageFirstRead, cfg.UsageInterval)
	connCfg.Usage = usageHook
	// Install CodeBurn from the dashboard (D-088), where it would be read.
	if usage.CanInstallReader(usageMode(cfg), cfg.UsageOff, cfg.UsageQuotaOff) {
		connCfg.UsageInstall = usage.NewInstaller(usage.InstallConfig{
			Reader: reader, Refresh: usageHook.ReadNow, Log: log,
		})
	}
	err = connection.Run(ctx, connCfg)
	if errors.Is(err, connection.ErrCredentialRefused) {
		stopRuns = executor.StopRevoked
	}
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, ErrRestartForUpdate):
		return ErrRestartForUpdate
	case errors.Is(cause, ErrRestart):
		return ErrRestart
	}
	switch {
	case err == nil:
		log.Info("ro-worker stopped")
	case errors.Is(err, connection.ErrCredentialRefused):
		log.Error("worker credential refused; run ro-worker join again")
	}
	return err
}

// selfUpdate returns the welcome hook that records a finished update and
// offers the release the control plane offers to the updater (D-033, D-040),
// and the hook that lets the owner ask for a check or an install from the
// dashboard (D-056) or turn auto-update on and off (D-057), and whether an
// update is being downloaded or put in place. All are nil without a binary
// path to replace.
func selfUpdate(ctx context.Context, cfg Config, serverURL string, log *slog.Logger, restart func()) (func(*workerv1.WorkerWelcome), connection.Hooks, func() bool) {
	if cfg.Binary == "" {
		return nil, nil, nil
	}
	keys := cfg.ReleaseKeys
	if keys == nil {
		keys = update.ReleaseKeys()
	}
	base := cfg.DownloadURL
	if base == "" {
		base = strings.TrimRight(serverURL, "/") + "/downloads"
	}
	off, unreadable := autoUpdateOff(cfg, log)
	u := update.New(ctx, update.Config{
		Binary: cfg.Binary, StateDir: cfg.StateDir, DownloadBase: base,
		Current: cfg.Version, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		AutoUpdateOff: off, AutoUpdateLocked: !cfg.AutoUpdate, SettingUnreadable: unreadable,
		Keys: keys, Busy: executionsBusy(cfg), Log: log,
	}, func(string) { restart() })
	control := newUpdateControl(u, log)
	updating := func() bool { return u.Status().Phase == update.PhaseDownloading }
	return func(w *workerv1.WorkerWelcome) {
		if from, err := update.Registered(cfg.StateDir, cfg.Version); err != nil {
			log.Warn("recording the update", slog.Any("error", err))
		} else if from != "" {
			log.Info("updated", slog.String("from", from), slog.String("to", cfg.Version))
		}
		u.Offer(offeredRelease(w))
	}, control, updating
}

// autoUpdateOff settles whether auto-update starts off (D-057):
// RO_AUTO_UPDATE=off always wins and locks it; otherwise the owner's setting
// in the state directory; with none, it is on (D-033). A setting that is
// there but cannot be read is reported, and auto-update is off for this run
// (unreadable), so an owner's "off" is never lost to a bad file.
func autoUpdateOff(cfg Config, log *slog.Logger) (off, unreadable bool) {
	if !cfg.AutoUpdate {
		log.Info("auto-update is off (RO_AUTO_UPDATE=off) and the dashboard cannot turn it on; the dashboard's Update now still works")
		return true, false
	}
	on, err := update.LoadAutoUpdate(cfg.StateDir)
	if err != nil {
		log.Warn("the auto-update setting cannot be read; auto-update is off until the dashboard sets it again",
			slog.String("file", filepath.Join(cfg.StateDir, update.AutoUpdateFile)), slog.Any("error", err))
		return true, true
	}
	if !on {
		log.Info("auto-update is off (turned off from the dashboard); the dashboard's Update now still works")
	}
	return !on, false
}

// executionsBusy reports a running supervised execution, or is nil without
// an executor that can tell.
func executionsBusy(cfg Config) func() bool {
	if b, ok := cfg.Executions.(interface{ Busy() bool }); ok {
		return b.Busy
	}
	return nil
}

// canRestart reports whether the dashboard's Restart worker is offered
// (D-057): main must be able to re-exec the binary at Config.Binary.
func canRestart(cfg Config) bool { return canReexec && cfg.Binary != "" }

// offeredRelease is the release the control plane offers: worker_release
// when it lists the feature (D-040), otherwise its own version, as a control
// plane from before D-040 offers.
func offeredRelease(w *workerv1.WorkerWelcome) string {
	if slices.Contains(w.GetFeatures(), workerws.FeatureWorkerRelease) {
		return w.GetWorkerRelease()
	}
	return w.GetServerVersion()
}

// contextSlotForbidden are the folders no context slot may be in, whether or
// not supervised runs are on: a run's clone, an execution's worktree and the
// worker's own state.
func contextSlotForbidden(cfg Config) []string {
	executions := cfg.ExecutionsDir
	if executions == "" {
		executions = defaultExecutionsDir(os.Getenv("XDG_DATA_HOME"))
	}
	return []string{cfg.RunsDir, executions, cfg.StateDir}
}

// can is what this worker can do beyond its terminals and usage, as its
// hello lists it.
type can struct {
	managedRuns, runUser, fileBrowser, updateControl, restart, home, runDiffs, contextSlot, usageInstall bool
}

// runDiffs is the executor's run diffs (plan task A10), or nil without
// supervised runs.
func runDiffs(h connection.Hooks) *rundiff.Server {
	if d, ok := h.(interface{ Diffs() *rundiff.Server }); ok {
		return d.Diffs()
	}
	return nil
}

// runsAsRunUser reports whether the executor can run agents as the run user
// (executor.ProbeRunUser passed).
func runsAsRunUser(h connection.Hooks) bool {
	r, ok := h.(interface{ RunUser() bool })
	return ok && r.RunUser()
}

// usageMode is RO_USAGE_READER, auto when it is not one the worker knows.
func usageMode(cfg Config) usage.Mode {
	mode, _ := usage.ParseMode(cfg.UsageReader)
	return mode
}

// helloFeatures lists what this worker can do. managed_runs is listed only
// with an executor, so a control plane never sends runs to a worker that
// cannot run them, isolation_run_user with it once the run user's
// self-check passed (D-049), run_diffs with it when the executor answers
// diff requests (A10), file_browser only with the folders it may show,
// update_control and auto_update_setting only with a binary it can replace
// (D-056, D-057), worker_restart only where main can re-exec it (D-057),
// home_agent only with the Home socket listening (D-046), usage always:
// even a worker without CodeBurn says so (D-053), and usage_reader_install
// where CodeBurn would be read (D-088).
func helloFeatures(c can) []string {
	features := []string{"pty", "tmux", workerws.FeatureParallelTerminals, workerws.FeatureUsage}
	if c.managedRuns {
		features = append(features, workerws.FeatureManagedRuns)
		if c.runUser {
			features = append(features, workerws.FeatureIsolationRunUser)
		}
		if c.runDiffs {
			features = append(features, workerws.FeatureRunDiffs)
		}
	}
	if c.fileBrowser {
		features = append(features, workerws.FeatureFileBrowser)
	}
	if c.contextSlot {
		features = append(features, workerws.FeatureContextSlot)
	}
	if c.updateControl {
		features = append(features, workerws.FeatureUpdateControl, workerws.FeatureAutoUpdateSetting)
	}
	if c.restart {
		features = append(features, workerws.FeatureWorkerRestart)
	}
	if c.home {
		features = append(features, workerws.FeatureHomeAgent)
	}
	if c.usageInstall {
		features = append(features, workerws.FeatureUsageReaderInstall)
	}
	return features
}

// decideMain settles what the main slot runs: what its running tmux session
// records, else the browser's last choice, else RO_AGENT in RO_WORKSPACE_DIR
// (slots.DecideMain).
func decideMain(ctx context.Context, cfg Config, roots *projects.Roots, log *slog.Logger) session.Config {
	sc := cfg.Session
	resolve := func(string) (string, error) { return "", errors.New("RO_WORKSPACE_DIR is not a directory") }
	if roots != nil {
		resolve = roots.Resolve
	}
	known := func(agent string) bool {
		_, err := agents.Get(agent)
		return err == nil && (agent != agents.Shell || cfg.Shell)
	}
	d := slots.DecideMain(ctx, pty.Tmux{Session: sc.TmuxSession}, cfg.StateDir,
		slots.Slot{Agent: sc.Agent, Dir: sc.WorkspaceDir}, known, resolve)
	attrs := []any{slog.String("source", string(d.Source)), slog.String("agent_type", d.Agent), slog.String("workspace_dir", d.Dir)}
	if d.Note != "" {
		attrs = append(attrs, slog.String("note", d.Note))
	}
	switch {
	case d.Source == slots.FromTmux && (d.Agent != sc.Agent || d.Dir != sc.WorkspaceDir):
		log.Info("the running main session keeps its agent and folder; RO_AGENT and RO_WORKSPACE_DIR apply to the next one", attrs...)
	case d.Source == slots.FromUnrecorded:
		log.Info("the running main session records no agent (started by an older worker); assuming RO_AGENT", attrs...)
	default:
		log.Info("main terminal slot", attrs...)
	}
	sc.Agent, sc.WorkspaceDir, sc.Record = d.Agent, d.Dir, d.Record
	return sc
}

// projectRoots are the folders the browser may start agents in: under
// RO_PROJECTS_DIR, and RO_WORKSPACE_DIR. Nil if even the workspace is
// unusable, which Validate then reports.
func projectRoots(cfg Config, log *slog.Logger) *projects.Roots {
	ws := cfg.Session.WorkspaceDir
	roots, err := projects.New(projectsDir(cfg.ProjectsDir, ws), ws)
	if err != nil {
		log.Warn("RO_PROJECTS_DIR is unusable; agents can be started only in RO_WORKSPACE_DIR", slog.Any("error", err))
		if roots, err = projects.New(ws, ws); err != nil {
			return nil
		}
	}
	return &roots
}

// projectsDir is RO_PROJECTS_DIR, else the home directory. Without either it
// is the workspace alone: never "/", which would allow every folder.
func projectsDir(dir, workspace string) string {
	if dir != "" {
		return dir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return workspace
}

// reportedAgents is capabilities.agents: the adapters whose program is on
// PATH, "shell" unless RO_SHELL=off, and the running one even if it is not,
// since it runs.
func reportedAgents(lookPath func(string) (string, error), running string, shell bool) []string {
	list := agents.Installed(lookPath)
	if shell {
		list = append(list, agents.Shell)
	}
	if !slices.Contains(list, running) {
		list = append(list, running)
		slices.Sort(list)
	}
	return list
}

func (c Config) lookPath() func(string) (string, error) {
	if c.LookPath != nil {
		return c.LookPath
	}
	return exec.LookPath
}

// homeWorker is this binary's resolved path, which the Home agent runs as
// `ro-worker mcp` (D-046), or "" when it cannot be found or the Home
// socket's checks cannot run here: then the worker runs no Home slot.
func homeWorker(log *slog.Logger) string {
	if !hometools.Supported {
		return ""
	}
	path, err := os.Executable()
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		log.Warn("this worker cannot find its own path, so it runs no Home tab", slog.Any("error", err))
		return ""
	}
	return path
}
