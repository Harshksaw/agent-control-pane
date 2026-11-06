// Package app is the control plane's composition root: it loads
// configuration, builds the modules, wires them together and runs the HTTP
// server. It is the only control-plane package that knows about every other.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/api"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/contextengine"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/contextslot"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/runs"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/store/postgres"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/terminals"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/updates"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/usage"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/workers/gateway"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/clock"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/observability"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
)

// Config is the control plane's configuration. See .env.example.
type Config struct {
	Env               string
	LogLevel          string
	LogFormat         string
	Addr              string
	DatabaseURL       string
	AutoMigrate       bool
	ContextEngineURL  string
	HeartbeatInterval time.Duration
	SessionTimeout    time.Duration
	// WebOrigins are the browser origins allowed to open a terminal stream,
	// as host[:port] patterns (path.Match syntax). The dashboard proxies
	// /api/v1/* here, so a stream's Origin is the dashboard's, which never
	// matches the host the control plane sees.
	WebOrigins []string
	// SetupToken fixes the first-run setup token, for scripted installs.
	// Empty means a random one, printed at start-up while no account exists.
	SetupToken string
	// OpenSignup lets anyone create an account on the website
	// (RO_SIGNUP=open, D-029). Then there is no setup token.
	OpenSignup bool
	// SessionTTL is how long a login lasts.
	SessionTTL time.Duration
	// SecureCookie sets Secure on the session cookie. On by default outside
	// development, where the dashboard is served over plain localhost HTTP.
	SecureCookie bool
	// DownloadURL is where this deployment publishes release packages, such
	// as https://cockpit.harshsaw.ca/downloads (D-020). When set, Add worker
	// shows the one-command installer instead of `ro-worker join`.
	DownloadURL string
	// TerminalClock, if set, is the clock of terminal sessions and their
	// requests, such as the Home agent's end waiting for the owner. Nil is
	// the real clock. For tests.
	TerminalClock clock.Clock
	// RunsClock, if set, is the runs service's clock: "last heard",
	// unreachable and lost are judged on it. Nil is the real clock. For
	// tests.
	RunsClock clock.Clock
	// Runs tunes the runs service (plan task A8); the zero value takes its
	// defaults.
	Runs runs.Config
	// ErrorDSN is where error reports go (RO_ERROR_DSN, D-070): a
	// Sentry-protocol DSN such as Better Stack's. Empty sends none.
	ErrorDSN string
	// MetricsAddr is the loopback address /metrics is served on
	// (RO_METRICS_ADDR, D-070), such as 127.0.0.1:9180. Empty serves none.
	MetricsAddr string
	// RunDiffs tunes run diffs (plan task A10); the zero value takes its
	// defaults (a 20 MiB cap).
	RunDiffs runs.DiffConfig
}

// LoadConfig reads configuration from env.
func LoadConfig(e *config.Env) (Config, error) {
	c := Config{
		Env:               e.String("RO_ENV", "development"),
		LogLevel:          e.String("RO_LOG_LEVEL", "info"),
		LogFormat:         e.String("RO_LOG_FORMAT", "json"),
		Addr:              e.String("RO_CONTROL_PLANE_ADDR", "127.0.0.1:8080"),
		DatabaseURL:       e.Required("RO_DATABASE_URL"),
		ContextEngineURL:  e.String("RO_CONTEXT_ENGINE_URL", "http://127.0.0.1:8090"),
		HeartbeatInterval: e.Duration("RO_WORKER_HEARTBEAT_INTERVAL", 10*time.Second),
		SessionTimeout:    e.Duration("RO_WORKER_SESSION_TIMEOUT", 30*time.Second),
		SetupToken:        e.String("RO_SETUP_TOKEN", ""),
		SessionTTL:        e.Duration("RO_SESSION_TTL", accounts.DefaultSessionTTL),
		ErrorDSN:          e.String("RO_ERROR_DSN", ""),
		MetricsAddr:       e.String("RO_METRICS_ADDR", ""),
	}
	// Auto-migration is convenient locally and surprising in production.
	c.AutoMigrate = e.Bool("RO_DATABASE_AUTO_MIGRATE", c.Env == "development")
	// Locally the dashboard is on localhost; anywhere else its address must
	// be named, since an allowed origin is one more site that may type into
	// the terminal.
	defaultOrigins := ""
	if c.Env == "development" {
		port := e.String("RO_WEB_PORT", "3000")
		defaultOrigins = "localhost:" + port + ",127.0.0.1:" + port
	}
	c.WebOrigins = splitList(e.String("RO_WEB_ORIGINS", defaultOrigins))
	c.SecureCookie = e.Bool("RO_COOKIE_SECURE", c.Env != "development")
	c.DownloadURL = strings.TrimRight(e.String("RO_DOWNLOAD_URL", ""), "/")
	if c.DownloadURL != "" && !downloadURLPattern.MatchString(c.DownloadURL) {
		// It is pasted into a shell on the new machine: https, no shell syntax.
		return c, fmt.Errorf("RO_DOWNLOAD_URL must be a plain https URL such as https://host/downloads, got %q", c.DownloadURL)
	}
	switch signup := e.String("RO_SIGNUP", "closed"); signup {
	case "open":
		c.OpenSignup = true
	case "closed":
	default:
		return c, fmt.Errorf("RO_SIGNUP must be open or closed, got %q", signup)
	}
	if c.HeartbeatInterval%time.Second != 0 {
		return c, fmt.Errorf("RO_WORKER_HEARTBEAT_INTERVAL must be whole seconds, got %v", c.HeartbeatInterval)
	}
	return c, e.Err()
}

var downloadURLPattern = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._/-]*)?$`)

// splitList splits a comma-separated setting, dropping blanks.
func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Serve runs the control plane until ctx is cancelled.
func Serve(ctx context.Context, cfg Config, log *slog.Logger) error {
	tel := observability.Setup(ctx, log, observability.Options{
		Service:     "control-plane",
		Release:     version.Version,
		Environment: cfg.Env,
		ErrorDSN:    cfg.ErrorDSN,
	})
	defer func() {
		if err := tel.ShutdownTimeout(); err != nil {
			log.Warn("error reports did not all send", slog.Any("error", err))
		}
	}()
	// While reporting is on, this logger also reports each Error record.
	log = tel.Logger()

	db, err := postgres.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if cfg.AutoMigrate {
		if err := db.Migrate(ctx, log); err != nil {
			return err
		}
	}

	st, err := NewStack(ctx, db, cfg, log)
	if err != nil {
		return err
	}
	// Failed-login events are written in the background. Wait for them on
	// every way out, with a budget of their own, before the deferred
	// db.Close above runs.
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := st.Accounts.Drain(dctx); err != nil {
			log.Warn("failed-login events did not finish writing", slog.Any("error", err))
		}
	}()
	if n, err := st.Workers.RecoverAfterRestart(ctx); err != nil {
		return fmt.Errorf("recover worker sessions: %w", err)
	} else if n > 0 {
		log.Info("ended worker sessions left open by previous run", slog.Int("count", n))
	}
	// A generated token is printed, since the log is the only way to learn
	// it. A configured one is not: the operator has it, and logs travel.
	switch token := st.Accounts.SetupToken(); {
	case token == "":
	case cfg.SetupToken != "":
		log.Warn("setup required; use RO_SETUP_TOKEN (open /setup on the dashboard)")
	default:
		log.Warn("setup required; setup token: " + token + " (open /setup on the dashboard)")
	}
	svc, mux, gw, streams := st.Workers, st.Handler, st.gateway, st.streams

	// Metrics (D-070): product counts, the pool, worker connections and the
	// HTTP routes, on a loopback listener for the machine's own collector.
	tel.Metrics().Register(db.Collectors()...)
	tel.Metrics().Register(st.Connections.Collectors()...)
	if err := tel.ServeMetrics(ctx, cfg.MetricsAddr); err != nil {
		// Never a reason not to start.
		log.Warn("metrics are off", slog.Any("error", err))
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           tel.Instrument(tel.Recover(mux)),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}

	go svc.RunExpiry(ctx)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Info("control plane listening", slog.String("addr", ln.Addr().String()),
		slog.String("version", version.Version), slog.String("env", cfg.Env))

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("control plane shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// Worker connections and terminal streams close when ctx (their
	// BaseContext) is cancelled; wait for each to finish its writes before
	// the store closes.
	if err := gw.Drain(shutdownCtx); err != nil {
		log.Warn("worker connections did not drain; the next start will end their sessions", slog.Any("error", err))
	}
	if err := streams.Drain(shutdownCtx); err != nil {
		log.Warn("terminal streams did not drain", slog.Any("error", err))
	}
	if err := st.Runs.Drain(shutdownCtx); err != nil {
		log.Warn("the runs service did not stop", slog.Any("error", err))
	}
	return nil
}

// Migrate applies (up) or reports (status) database migrations.
func Migrate(ctx context.Context, cfg Config, log *slog.Logger, cmd string) error {
	db, err := postgres.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	switch cmd {
	case "up":
		return db.Migrate(ctx, log)
	case "status":
		st, err := db.MigrationStatus(ctx)
		if err != nil {
			return err
		}
		for _, m := range st {
			state := "pending"
			if m.Applied {
				state = "applied " + m.AppliedAt.Format(time.RFC3339)
			}
			fmt.Printf("%05d  %-45s %s\n", m.Version, m.Source, state)
		}
		return nil
	default:
		return fmt.Errorf("unknown migrate command %q (want up or status)", cmd)
	}
}

// Database is the store the control plane runs on, which it can also ping.
type Database interface {
	store.Store
	Ping(ctx context.Context) error
}

// Stack is the control plane's HTTP surface (the public API and the worker
// gateway on one handler) and the services behind it, wired over db. Serve
// runs it on PostgreSQL; end-to-end tests run it on the memory store.
type Stack struct {
	Handler  http.Handler
	Workers  *workers.Service
	Accounts *accounts.Service
	// Connections holds each worker's live connection, and whether a second
	// copy of a worker has been refused (Registry.InstanceConflict).
	Connections *gateway.Registry
	// Runs is the runs service (plan task A8): the gateway's execution
	// handler. Its API routes come with plan task A9.
	Runs *runs.Service

	gateway *gateway.Handler
	streams *terminals.Endpoints
}

// NewStack wires the control plane over db.
func NewStack(ctx context.Context, db Database, cfg Config, log *slog.Logger) (*Stack, error) {
	svc, err := workers.NewService(db, clock.Real{}, workers.Config{
		HeartbeatInterval: cfg.HeartbeatInterval, SessionTimeout: cfg.SessionTimeout,
	}, log)
	if err != nil {
		return nil, err
	}
	// Accounts (D-009): every /api/ route but sign-in needs a session.
	accts, err := accounts.New(ctx, db, clock.Real{}, accounts.Config{SessionTTL: cfg.SessionTTL, SetupToken: cfg.SetupToken, OpenSignup: cfg.OpenSignup}, log)
	if err != nil {
		return nil, err
	}

	// Terminal sessions: the bridge is the gateway's session handler, which
	// turns on the terminal_sessions feature in every welcome.
	var termClock clock.Clock = clock.Real{}
	if cfg.TerminalClock != nil {
		termClock = cfg.TerminalClock
	}
	terms := terminals.New(db, termClock, log)
	hub := terminals.NewHub()
	reg := gateway.NewRegistry()
	bridge := terminals.NewBridge(terms, hub, reg, log)
	streams := terminals.NewEndpoints(terms, hub, bridge, cfg.WebOrigins, log)
	// The file browser (D-047): requests relayed to workers, nothing stored.
	fileBrowser := files.New(func(ctx context.Context, workerID, accountID string) error {
		_, err := svc.Get(ctx, workerID, accountID)
		return err
	}, reg, 0, log)

	// The context slot (D-069): files relayed to workers, nothing stored.
	contextSlots := contextslot.New(func(ctx context.Context, workerID, accountID string) error {
		_, err := svc.Get(ctx, workerID, accountID)
		return err
	}, svc.RecordWorkerEvent, reg, contextslot.Config{}, log)

	// Update control (D-056) and worker controls (D-057): the owner's check,
	// install, auto-update and restart commands, relayed to workers; their
	// reports are kept in memory.
	updateControl := updates.New(func(ctx context.Context, workerID, accountID string) error {
		_, err := svc.Get(ctx, workerID, accountID)
		return err
	}, svc.RecordWorkerControl, reg, 0, log)

	// AI usage (D-053): each worker's latest report, in memory.
	usageStore := usage.New(log)

	// Supervised runs (plan task A8): the gateway's execution handler, so
	// every welcome lists managed_runs. It watches what had not ended
	// before a restart, and checks for lost executions until ctx ends. Its
	// routes are the runs API (A9).
	var runsClock clock.Clock = clock.Real{}
	if cfg.RunsClock != nil {
		runsClock = cfg.RunsClock
	}
	runsSvc := runs.New(db, reg, runsClock, cfg.Runs, log)
	if err := runsSvc.Recover(ctx); err != nil {
		return nil, err
	}
	runsSvc.Start(ctx)
	// Run diffs (plan task A10): relayed from the worker on request, never
	// stored; every welcome that lists managed_runs lists run_diffs too.
	runDiffs := runs.NewDiffs(runsSvc, reg, cfg.RunDiffs, log)

	mux := http.NewServeMux()
	api.Routes(mux, api.Deps{
		Database: db, Workers: svc, ContextEngine: contextengine.New(cfg.ContextEngineURL),
		Terminals: streams, Files: files.NewEndpoints(fileBrowser, log), ContextSlot: contextslot.NewEndpoints(contextSlots, log), Updates: updates.NewEndpoints(updateControl, log), Usage: usageStore,
		Runs: runs.NewEndpoints(runsSvc, log).WithDiffs(runDiffs), Accounts: accts, Connections: reg,
		WebOrigins: cfg.WebOrigins, SecureCookie: cfg.SecureCookie, DownloadURL: cfg.DownloadURL, Log: log,
	})

	gw := gateway.New(svc, reg, bridge, cfg.SessionTimeout, log).WithFiles(fileBrowser).WithContextSlot(contextSlots).WithUpdates(updateControl).WithUsage(usageStore).
		WithExecutions(runsSvc).WithDiffs(runDiffs)
	mux.Handle("GET "+gateway.Path, gw)
	return &Stack{Handler: mux, Workers: svc, Accounts: accts, Connections: reg, Runs: runsSvc, gateway: gw, streams: streams}, nil
}

// Drain waits for worker connections, terminal streams and the runs
// service to finish, after their context has ended, and reports any that
// did not.
func (s *Stack) Drain(ctx context.Context) error {
	var errs []error
	if err := s.gateway.Drain(ctx); err != nil {
		errs = append(errs, fmt.Errorf("worker connections: %w", err))
	}
	if err := s.streams.Drain(ctx); err != nil {
		errs = append(errs, fmt.Errorf("terminal streams: %w", err))
	}
	if err := s.Runs.Drain(ctx); err != nil {
		errs = append(errs, fmt.Errorf("runs service: %w", err))
	}
	return errors.Join(errs...)
}
