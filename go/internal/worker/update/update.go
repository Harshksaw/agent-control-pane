// Package update replaces ro-worker with a newer signed release (D-033,
// spec docs/superpowers/specs/2026-10-18-automatic-updates-design.md §5).
//
// The control plane's welcome carries its version. When that is a newer
// final release, the worker downloads that release for its platform,
// checks the signature on SHA256SUMS and the tarball's checksum, stages the
// new ro-worker (and ro, when it sits next to it) beside the running one,
// runs it once to check it starts, keeps the running one as ro-worker.prev,
// and renames the new one into place. The caller then re-execs. tmux, and
// the agent in it, are not touched.
package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/release"
)

// Size limits for what is downloaded.
const (
	maxSmallFile = 64 << 10
	maxTarball   = 512 << 20
	maxBinary    = 256 << 20
)

// busyRetry is how long to wait before checking again while a supervised
// execution is running.
const busyRetry = time.Minute

// Config describes the running worker.
type Config struct {
	// Binary is the absolute path of the running ro-worker.
	Binary string
	// StateDir holds update.json.
	StateDir string
	// DownloadBase is the URL that holds <version>/SHA256SUMS…, e.g.
	// https://cockpit.example.com/downloads. HTTPS, or http to loopback.
	DownloadBase string
	// Current is the running version.
	Current string
	// AutoUpdateOff is the setting the Updater starts with: when set, a
	// welcome only reports, and only Recheck(true) installs (D-056).
	// SetAutoUpdate changes it (D-057).
	AutoUpdateOff bool
	// AutoUpdateLocked is RO_AUTO_UPDATE=off on the machine: auto-update is
	// off whatever AutoUpdateOff says, and SetAutoUpdate refuses (D-057).
	AutoUpdateLocked bool
	// SettingUnreadable means the setting file is there but could not be
	// read, so AutoUpdateOff is set to be safe; the status gives
	// ReasonSettingUnreadable until SetAutoUpdate saves a new one.
	SettingUnreadable bool
	GOOS, GOARCH      string
	// Keys are the trusted release keys; with none, nothing is installed.
	Keys []ed25519.PublicKey
	// Busy reports whether a supervised execution is running. Optional.
	Busy   func() bool
	Client *http.Client
	Log    *slog.Logger
}

// Updater installs at most one update per process.
type Updater struct {
	cfg   Config
	ctx   context.Context
	ready func(version string)

	// setMu keeps SetAutoUpdate's file and memory in step.
	setMu sync.Mutex

	mu      sync.Mutex
	autoOff bool // auto-update is off: the setting, or the machine's lock
	// unreadable: autoOff because the setting file could not be read.
	unreadable bool
	running    bool // a download or swap is in progress
	applied    bool // swapped in; waiting for the restart
	timer      *time.Timer
	reported   map[string]bool // reasons already logged, so reconnects stay quiet
	offered    string          // the release the last welcome offered
	status     Status
	watch      func(Status)
}

// New returns an Updater. ready is called once, after a new binary has been
// swapped in; the caller must then stop and re-exec. Work stops when ctx
// ends.
func New(ctx context.Context, cfg Config, ready func(version string)) *Updater {
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 10 * time.Minute}
	}
	u := &Updater{cfg: cfg, ctx: ctx, ready: ready, reported: map[string]bool{},
		autoOff: cfg.AutoUpdateOff || cfg.AutoUpdateLocked, unreadable: cfg.SettingUnreadable && !cfg.AutoUpdateLocked}
	u.set(PhaseUpToDate, "")
	return u
}

// Phase is where an Updater stands, for the owner to read (D-056).
type Phase string

// The phases an Updater reports.
const (
	// PhaseUpToDate: running the offered release or newer, or none is offered.
	PhaseUpToDate Phase = "up_to_date"
	// PhasePending: a newer release is offered and will be installed.
	PhasePending Phase = "pending"
	// PhaseWaitingForRun: a newer release is offered; a supervised run is
	// active, so the Updater tries again every minute.
	PhaseWaitingForRun Phase = "waiting_for_run"
	// PhaseAutoUpdateOff: a newer release is offered; only an explicit
	// request installs it.
	PhaseAutoUpdateOff Phase = "auto_update_off"
	// PhaseNotWritable: the worker cannot replace its own binary.
	PhaseNotWritable Phase = "not_writable"
	// PhaseFailedHere: the offered release started badly here before.
	PhaseFailedHere Phase = "failed_here"
	// PhaseDownloading: fetching, verifying or swapping in the release.
	PhaseDownloading Phase = "downloading"
	// PhaseRestarting: the new binary is in place.
	PhaseRestarting Phase = "restarting"
	// PhaseDevBuild: a development build never updates.
	PhaseDevBuild Phase = "dev_build"
	// PhaseNoReleaseKey: this build carries no release key.
	PhaseNoReleaseKey Phase = "no_release_key"
	// PhaseError: the last attempt failed; Reason says how.
	PhaseError Phase = "error"
)

// Status is what an Updater reports.
type Status struct {
	Phase Phase
	// Current is the running version; Offered the release last offered.
	Current, Offered string
	// Reason is words for the owner, for the phases that need them.
	Reason string
	// AutoUpdate is false when auto-update is off, on the machine or from
	// the dashboard.
	AutoUpdate bool
	// AutoUpdateLocked is true when RO_AUTO_UPDATE=off is set on the
	// machine, which the dashboard cannot override.
	AutoUpdateLocked bool
}

// Status returns where the Updater stands now.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

// Watch calls fn, outside any lock, whenever the status may have changed.
// Call it before the Updater is used. fn must not block.
func (u *Updater) Watch(fn func(Status)) {
	u.mu.Lock()
	u.watch = fn
	u.mu.Unlock()
}

// notify tells the watcher; the caller holds no lock.
func (u *Updater) notify() {
	u.mu.Lock()
	fn, st := u.watch, u.status
	u.mu.Unlock()
	if fn != nil {
		fn(st)
	}
}

// ReasonSettingUnreadable is the status's reason while auto-update is off
// because its setting file could not be read. It names no path.
const ReasonSettingUnreadable = "the auto-update setting on this machine could not be read, so auto-update is off; set it again from the dashboard"

// set records the status; the caller holds u.mu.
func (u *Updater) set(p Phase, reason string) {
	if reason == "" && u.unreadable && (p == PhaseUpToDate || p == PhaseAutoUpdateOff) {
		reason = ReasonSettingUnreadable
	}
	u.status = Status{Phase: p, Current: u.cfg.Current, Offered: u.offered, Reason: reason,
		AutoUpdate: !u.autoOff, AutoUpdateLocked: u.cfg.AutoUpdateLocked}
}

// SetAutoUpdate turns auto-update on or off from the dashboard (D-057). It
// records the setting in the state directory first, so it survives restarts
// and updates, then changes it at once. Turning it on looks at the offered
// release again, as a welcome would, so a newer release starts to install;
// turning it off stops nothing already downloading. With RO_AUTO_UPDATE=off
// it changes nothing and returns ErrAutoUpdateLocked.
func (u *Updater) SetAutoUpdate(on bool) error {
	if u.cfg.AutoUpdateLocked {
		return ErrAutoUpdateLocked
	}
	u.setMu.Lock()
	defer u.setMu.Unlock()
	if err := SaveAutoUpdate(u.cfg.StateDir, on); err != nil {
		return fmt.Errorf("save the auto-update setting: %w", err)
	}
	u.mu.Lock()
	u.autoOff = !on
	if u.unreadable {
		// The file is good again; Recheck below reports afresh, and a
		// status it leaves alone (downloading) loses the old reason here.
		u.unreadable = false
		if u.status.Reason == ReasonSettingUnreadable {
			u.status.Reason = ""
		}
	}
	u.mu.Unlock()
	u.cfg.Log.Info("auto-update changed from the dashboard", slog.Bool("enabled", on))
	u.Recheck(false)
	return nil
}

// Offer is called with the release the control plane offers on every welcome. It
// returns at once; the update, if any, runs in the background. With
// auto-update off it only reports.
func (u *Updater) Offer(serverVersion string) { u.request(serverVersion, false) }

// Recheck looks at the release last offered again, as a welcome would. With
// install it installs a newer one even when auto-update is off: the owner's
// consent for this update. It returns at once, like Offer.
func (u *Updater) Recheck(install bool) {
	u.mu.Lock()
	target := u.offered
	u.mu.Unlock()
	u.request(target, install)
}

func (u *Updater) request(serverVersion string, install bool) {
	u.mu.Lock()
	u.offered = serverVersion
	if u.running || u.applied || u.ctx.Err() != nil {
		// Downloading or restarting is already the status.
		u.status.Offered, u.status.AutoUpdate = serverVersion, !u.autoOff
		u.mu.Unlock()
		u.notify()
		return
	}
	if err := u.wanted(serverVersion); err != nil {
		u.skipped(err, serverVersion)
		u.mu.Unlock()
		u.notify()
		return
	}
	if u.autoOff && !install {
		u.set(PhaseAutoUpdateOff, "")
		u.once(slog.LevelInfo, "auto-update is off; waiting for the owner", "", serverVersion)
		u.mu.Unlock()
		u.notify()
		return
	}
	if u.cfg.Busy != nil && u.cfg.Busy() {
		u.set(PhaseWaitingForRun, "a supervised run is active; trying again every minute")
		u.once(slog.LevelInfo, "auto-update waits for the running execution to end", "", serverVersion)
		if u.timer != nil {
			u.timer.Stop()
		}
		u.timer = time.AfterFunc(busyRetry, func() { u.request(serverVersion, install) })
		u.mu.Unlock()
		u.notify()
		return
	}
	u.running = true
	u.set(PhaseDownloading, "")
	u.mu.Unlock()
	u.notify()
	go u.install(serverVersion)
}

// skipped sets the status for a release that wanted refused; the caller
// holds u.mu.
func (u *Updater) skipped(err error, target string) {
	switch {
	case errors.Is(err, errNotNewer):
		u.set(PhaseUpToDate, "")
		return
	case errors.Is(err, errDevBuild):
		u.set(PhaseDevBuild, "this is a development build")
	case errors.Is(err, errNoKey):
		u.set(PhaseNoReleaseKey, "this build has no release key")
	case errors.Is(err, errFailedHere):
		u.set(PhaseFailedHere, err.Error())
	default:
		u.set(PhaseError, err.Error())
	}
	u.once(slog.LevelInfo, "auto-update skipped", err.Error(), target)
}

func (u *Updater) once(level slog.Level, msg, reason, target string) {
	key := msg + "|" + reason + "|" + target
	if u.reported[key] {
		return
	}
	u.reported[key] = true
	attrs := []any{slog.String("current", u.cfg.Current), slog.String("server_version", target)}
	if reason != "" {
		attrs = append(attrs, slog.String("reason", reason))
	}
	u.cfg.Log.Log(u.ctx, level, msg, attrs...)
}

var (
	errNotNewer   = errors.New("not newer")
	errDevBuild   = errors.New("this is a development build")
	errNoKey      = errors.New("no release key is built in")
	errFailedHere = errors.New("this version failed to start here before; re-run install.sh to try again")
)

// wanted returns nil when target should be installed.
func (u *Updater) wanted(target string) error {
	tv, ok := release.Parse(target)
	if !ok || !tv.Final() {
		return errNotNewer // a dev or pre-release control plane: nothing to follow
	}
	cv, ok := release.Parse(u.cfg.Current)
	if !ok {
		return errDevBuild
	}
	if tv.Compare(cv) <= 0 {
		return errNotNewer
	}
	if len(u.cfg.Keys) == 0 {
		return errNoKey
	}
	s, err := loadState(u.cfg.StateDir)
	if err != nil {
		return err
	}
	if s.failed(target) {
		return errFailedHere
	}
	return nil
}

func (u *Updater) install(target string) {
	log := u.cfg.Log.With(slog.String("from", u.cfg.Current), slog.String("to", target))
	log.Info("auto-update: downloading")
	st, err := u.Prepare(u.ctx, target)
	if err == nil {
		err = st.Apply()
		if err != nil {
			st.Discard()
		}
	}
	u.mu.Lock()
	u.running = false
	switch {
	case err == nil:
		u.applied = true
		u.set(PhaseRestarting, "")
	case errors.Is(err, ErrNotWritable):
		u.set(PhaseNotWritable, err.Error()+"; re-run install.sh")
		u.once(slog.LevelWarn, "auto-update unavailable", err.Error()+"; re-run install.sh", target)
	case u.ctx.Err() == nil:
		// The next welcome tries again.
		u.set(PhaseError, err.Error())
		log.Error("auto-update failed; staying on the current version", slog.Any("error", err))
	}
	u.mu.Unlock()
	u.notify()
	if err == nil {
		log.Info("auto-update: new version in place; restarting")
		u.ready(target)
	}
}

// ErrNotWritable means the worker cannot replace its own binary.
var ErrNotWritable = errors.New("the worker's binary directory is not writable")

// Staged is a verified release staged beside the running binary.
type Staged struct {
	cfg    Config
	target string
	// staged maps each final path to its staged temporary file.
	staged map[string]string
}

// Prepare downloads target, verifies it and stages it next to the running
// binary. Nothing running is changed.
func (u *Updater) Prepare(ctx context.Context, target string) (*Staged, error) {
	c := u.cfg
	dir := filepath.Dir(c.Binary)
	probe, err := os.CreateTemp(dir, ".ro-worker-probe-*")
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNotWritable, dir)
	}
	probe.Close()
	os.Remove(probe.Name())

	base, err := checkBase(c.DownloadBase)
	if err != nil {
		return nil, err
	}
	verURL := base.JoinPath(target)
	sums, err := u.fetchSmall(ctx, verURL.JoinPath(release.SumsFile).String())
	if err != nil {
		return nil, err
	}
	sig, err := u.fetchSmall(ctx, verURL.JoinPath(release.SigFile).String())
	if err != nil {
		return nil, err
	}
	if err := release.Verify(c.Keys, target, sums, string(sig)); err != nil {
		return nil, err
	}
	pkg := release.PackageName(target, c.GOOS, c.GOARCH)
	want, err := release.SumFor(sums, pkg+".tar.gz")
	if err != nil {
		return nil, err
	}
	tarball, err := u.fetchTarball(ctx, verURL.JoinPath(pkg+".tar.gz").String(), want)
	if err != nil {
		return nil, err
	}
	defer os.Remove(tarball)

	st := &Staged{cfg: c, target: target, staged: map[string]string{}}
	members := map[string]string{pkg + "/ro-worker": c.Binary}
	// ro is replaced too when it was installed next to ro-worker.
	if ro := filepath.Join(dir, "ro"); fileExists(ro) {
		members[pkg+"/ro"] = ro
	}
	if err := st.extract(tarball, members); err != nil {
		st.Discard()
		return nil, err
	}
	if _, ok := st.staged[c.Binary]; !ok {
		st.Discard()
		return nil, fmt.Errorf("%s.tar.gz has no ro-worker", pkg)
	}
	got, err := versionOf(st.staged[c.Binary])
	if err != nil || got != target {
		st.Discard()
		if err == nil {
			err = fmt.Errorf("it reports %q", got)
		}
		return nil, fmt.Errorf("the new ro-worker does not run here: %w", err)
	}
	return st, nil
}

func checkBase(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("download URL %q is not a URL", raw)
	}
	switch u.Scheme {
	case "https":
		return u, nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return u, nil
		}
	}
	return nil, fmt.Errorf("download URL %q must be https", raw)
}

func (u *Updater) get(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := u.cfg.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
	}
	return resp, nil
}

func (u *Updater) fetchSmall(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := u.get(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxSmallFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxSmallFile {
		return nil, fmt.Errorf("GET %s: larger than %d bytes", rawURL, maxSmallFile)
	}
	return b, nil
}

// fetchTarball downloads to a temporary file and checks its sha256.
func (u *Updater) fetchTarball(ctx context.Context, rawURL, wantHex string) (string, error) {
	resp, err := u.get(ctx, rawURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	f, err := os.CreateTemp("", "ro-worker-update-*.tar.gz")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxTarball+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxTarball {
		err = fmt.Errorf("GET %s: larger than %d bytes", rawURL, maxTarball)
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != wantHex {
		err = fmt.Errorf("%s does not match %s", filepath.Base(rawURL), release.SumsFile)
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// extract writes the wanted tar members to temporary files beside their
// final paths.
func (s *Staged) extract(tarball string, members map[string]string) error {
	f, err := os.Open(tarball)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		dest, ok := members[h.Name]
		if !ok || h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxBinary {
			return fmt.Errorf("%s is larger than %d bytes", h.Name, maxBinary)
		}
		out, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".new-*")
		if err != nil {
			return err
		}
		s.staged[dest] = out.Name()
		_, err = io.Copy(out, io.LimitReader(tr, maxBinary))
		if err == nil {
			err = out.Chmod(0o755)
		}
		if err == nil {
			err = out.Sync()
		}
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
}

// Discard removes the staged files.
func (s *Staged) Discard() {
	for _, tmp := range s.staged {
		os.Remove(tmp)
	}
}

// Apply keeps each running binary as <name>.prev, records the update as
// pending, and renames the staged binaries into place.
func (s *Staged) Apply() error {
	for dest := range s.staged {
		if err := copyFile(dest, prevPath(dest)); err != nil {
			return fmt.Errorf("keep the current %s: %w", filepath.Base(dest), err)
		}
	}
	st, err := loadState(s.cfg.StateDir)
	if err != nil {
		return err
	}
	st.Status, st.From, st.To, st.Attempts, st.At = statusPending, s.cfg.Current, s.target, 0, time.Now().UTC()
	if err := saveState(s.cfg.StateDir, st); err != nil {
		return err
	}
	// ro-worker last: if anything before it fails, the running version is
	// still the installed one, and the next start marks the update failed.
	order := make([]string, 0, len(s.staged))
	for dest := range s.staged {
		if dest != s.cfg.Binary {
			order = append(order, dest)
		}
	}
	order = append(order, s.cfg.Binary)
	for _, dest := range order {
		if err := os.Rename(s.staged[dest], dest); err != nil {
			return fmt.Errorf("install the new %s: %w", filepath.Base(dest), err)
		}
	}
	return nil
}

func prevPath(p string) string { return p + ".prev" }

// restorePrevious renames ro-worker.prev (and ro.prev beside it) back.
func restorePrevious(binary string) error {
	if err := os.Rename(prevPath(binary), binary); err != nil {
		return err
	}
	ro := filepath.Join(filepath.Dir(binary), "ro")
	if fileExists(prevPath(ro)) {
		return os.Rename(prevPath(ro), ro)
	}
	return nil
}

// copyFile copies src to dst through a temporary file, keeping its mode.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(fi.Mode().Perm())
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(out.Name(), dst)
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// versionOf runs `<path> version` and returns the version it prints
// ("ro-worker v1.2.3 (commit)").
func versionOf(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(out))
	if len(f) < 2 || f[0] != "ro-worker" {
		return "", fmt.Errorf("unexpected version output %q", strings.TrimSpace(string(out)))
	}
	return f[1], nil
}
