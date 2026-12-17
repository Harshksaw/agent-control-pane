package usage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// Install CodeBurn from the dashboard (D-089). The owner's click is the
// consent for one install of the version below, with npm, into ~/.local,
// as the worker's own user. ro-worker never installs Node, and nothing else
// runs: npm's own install scripts are off (--ignore-scripts; CodeBurn has
// none), and npm's output stays in the worker's log.
const (
	// CodeBurnVersion is the CodeBurn release this ro-worker installs. It is
	// within supportedPrefix, the line the reader knows how to read.
	CodeBurnVersion = "0.9.29"
	// InstallTimeout bounds one npm install.
	InstallTimeout = 3 * time.Minute
	// versionTimeout bounds `codeburn --version` when the status is made.
	versionTimeout = 15 * time.Second
	// maxNpmLog is how much of npm's output the worker logs on a failure.
	maxNpmLog  = 2000
	npmProgram = "npm"
)

// CanInstallReader reports whether this worker reads plan windows with
// CodeBurn, so installing it would show something: usage and plan windows
// on, and a reader mode that runs CodeBurn.
func CanInstallReader(mode Mode, off, quotaOff bool) bool {
	return !off && !quotaOff && mode != ModeNative
}

// InstallConfig configures an Installer.
type InstallConfig struct {
	// Reader is the usage reader; its LookPath finds CodeBurn and npm.
	Reader *Reader
	// Home is the worker user's home; "" means os.UserHomeDir.
	Home string
	// Refresh asks for a usage read now, once CodeBurn is installed.
	Refresh func()
	// Timeout bounds the npm install; zero means InstallTimeout.
	Timeout time.Duration
	// RunNpm replaces running npm. For tests.
	RunNpm func(ctx context.Context, npm string, args ...string) ([]byte, error)
	// ReadVersion replaces `codeburn --version`. For tests.
	ReadVersion func(ctx context.Context) string
	Log         *slog.Logger
}

// Installer installs CodeBurn when the owner asks, and reports where the
// worker stands on it. It implements connection.Hooks, for the connections
// whose welcome lists usage_reader_install.
type Installer struct {
	cfg InstallConfig

	mu      sync.Mutex
	send    func(*workerv1.WorkerMessage) bool
	running bool
	state   workerv1.UsageReaderStatus_State
	reason  string
	// requestID is the install running, or the one that ended last.
	requestID string
	// installed is the CodeBurn version last read, so an answer never waits
	// for `codeburn --version` twice.
	installed string
}

// NewInstaller returns an Installer.
func NewInstaller(cfg InstallConfig) *Installer {
	if cfg.Timeout <= 0 {
		cfg.Timeout = InstallTimeout
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Refresh == nil {
		cfg.Refresh = func() {}
	}
	return &Installer{cfg: cfg, state: workerv1.UsageReaderStatus_STATE_IDLE}
}

// Connected sends where the worker stands, so the dashboard is right without
// a click. An install that ended while no connection was up reports its end
// here, with its request id.
func (i *Installer) Connected(_ []string, send func(*workerv1.WorkerMessage) bool) {
	i.mu.Lock()
	i.send = send
	i.mu.Unlock()
	go func() {
		installed := i.version(context.Background())
		i.mu.Lock()
		state, reason, id := i.state, i.reason, ""
		if state == workerv1.UsageReaderStatus_STATE_INSTALLED || state == workerv1.UsageReaderStatus_STATE_FAILED {
			id = i.requestID
		}
		i.mu.Unlock()
		i.emit(i.status(id, false, state, reason, installed))
	}()
}

// Disconnected stops reporting. An install keeps running and reports on the
// next connection.
func (i *Installer) Disconnected() {
	i.mu.Lock()
	i.send = nil
	i.mu.Unlock()
}

// Handle takes a UsageReaderInstall. It returns at once: the answer, and the
// install, follow on their own goroutine.
func (i *Installer) Handle(msg *workerv1.ControlPlaneMessage) {
	req := msg.GetUsageReaderInstall()
	if req == nil {
		return
	}
	id := req.GetRequestId()
	i.mu.Lock()
	if i.running {
		i.mu.Unlock()
		go i.refuse(id, "an install is already running")
		return
	}
	i.running = true // taken now, so two clicks cannot both start one
	i.mu.Unlock()
	go i.install(id)
}

// install checks what can be checked only by running something, answers the
// request, and runs npm when it was taken.
func (i *Installer) install(id string) {
	ctx := context.Background()
	release := func() {
		i.mu.Lock()
		i.running = false
		i.mu.Unlock()
	}
	npm, err := i.cfg.Reader.cfg.LookPath(npmProgram)
	if err != nil {
		release()
		i.refuse(id, "npm is not on this machine's PATH; install Node.js there first")
		return
	}
	before := i.version(ctx)
	if before == CodeBurnVersion {
		release()
		i.refuse(id, fmt.Sprintf("CodeBurn %s is already installed", CodeBurnVersion))
		return
	}
	i.set(id, workerv1.UsageReaderStatus_STATE_INSTALLING, "")
	i.emit(i.status(id, false, workerv1.UsageReaderStatus_STATE_INSTALLING, "", before))

	state, reason := workerv1.UsageReaderStatus_STATE_INSTALLED, ""
	if err := i.runNpm(ctx, npm); err != nil {
		state, reason = workerv1.UsageReaderStatus_STATE_FAILED, err.Error()
	}
	after := i.version(ctx)
	if state == workerv1.UsageReaderStatus_STATE_INSTALLED && after != CodeBurnVersion {
		state = workerv1.UsageReaderStatus_STATE_FAILED
		reason = fmt.Sprintf("npm finished, but CodeBurn %s does not answer from ~/.local/bin or the PATH", CodeBurnVersion)
	}
	i.set(id, state, reason)
	// The end is made from what this install found, before another may
	// start, so it never carries a later install's state.
	end := i.status(id, false, state, reason, after)
	release()
	if state == workerv1.UsageReaderStatus_STATE_INSTALLED {
		i.cfg.Log.Info("CodeBurn installed from the dashboard", slog.String("version", CodeBurnVersion), slog.String("request_id", id))
		i.cfg.Refresh()
	} else {
		i.cfg.Log.Error("CodeBurn install from the dashboard failed", slog.String("request_id", id), slog.String("error", reason))
	}
	i.emit(end)
}

// runNpm installs CodeBurnVersion into ~/.local. Its error is words for the
// owner; npm's output goes to the worker's log only.
func (i *Installer) runNpm(ctx context.Context, npm string) error {
	home := i.cfg.Home
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return errors.New("the worker cannot find its user's home folder")
		}
		home = h
	}
	args := []string{
		"install", "--global", "--prefix", filepath.Join(home, ".local"),
		"--ignore-scripts", "--no-audit", "--no-fund", "--loglevel=error",
		"codeburn@" + CodeBurnVersion,
	}
	ctx, cancel := context.WithTimeout(ctx, i.cfg.Timeout)
	defer cancel()
	run := i.cfg.RunNpm
	if run == nil {
		run = runCommand
	}
	out, err := run(ctx, npm, args...)
	if err == nil {
		return nil
	}
	i.cfg.Log.Warn("npm install of CodeBurn failed", slog.String("output", tail(string(out), maxNpmLog)), slog.Any("error", err))
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("npm took longer than %s", i.cfg.Timeout)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("npm failed (exit code %d); the worker's log has its output", exit.ExitCode())
	}
	return errors.New("npm could not be run; the worker's log says why")
}

// runCommand runs program with args and returns its stdout and stderr
// together, as the worker's own user, with the worker's environment.
func runCommand(ctx context.Context, program string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	killGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

// version reads the CodeBurn version the worker finds, "" when none answers,
// and keeps it for answers that must not wait.
func (i *Installer) version(ctx context.Context) string {
	v := ""
	if i.cfg.ReadVersion != nil {
		v = i.cfg.ReadVersion(ctx)
	} else if path, err := i.cfg.Reader.cfg.LookPath(program); err == nil {
		if out, err := execRunner(path, versionTimeout, i.cfg.Log)(ctx, "--version"); err == nil {
			v = cleanString(strings.TrimSpace(string(out)), maxLabelRunes)
		}
	}
	i.mu.Lock()
	i.installed = v
	i.mu.Unlock()
	return v
}

func (i *Installer) set(id string, state workerv1.UsageReaderStatus_State, reason string) {
	i.mu.Lock()
	i.requestID, i.state, i.reason = id, state, reason
	i.mu.Unlock()
}

// refuse answers a request that was not taken, at once, from what is known:
// nothing on the worker changed.
func (i *Installer) refuse(id, reason string) {
	i.mu.Lock()
	state, installed := i.state, i.installed
	i.mu.Unlock()
	i.emit(i.status(id, true, state, reason, installed))
}

func (i *Installer) status(id string, refused bool, state workerv1.UsageReaderStatus_State, reason, installed string) *workerv1.UsageReaderStatus {
	_, npmErr := i.cfg.Reader.cfg.LookPath(npmProgram)
	return &workerv1.UsageReaderStatus{
		RequestId: id, State: state, InstalledVersion: installed, OfferedVersion: CodeBurnVersion,
		NpmAvailable: npmErr == nil, Refused: refused, Reason: reason,
	}
}

// emit sends st on the current connection, if there is one. A full queue
// drops it: the next change or connection reports again.
func (i *Installer) emit(st *workerv1.UsageReaderStatus) {
	i.mu.Lock()
	send := i.send
	i.mu.Unlock()
	if send == nil {
		return
	}
	send(&workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_UsageReaderStatus{UsageReaderStatus: st}})
}

// tail keeps the last n bytes of s, for the log.
func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + strings.ToValidUTF8(s[len(s)-n:], "")
}
