package usage

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/usage/native"
)

// installRig is an Installer over fakes: npm and CodeBurn are found when
// listed in found; the installed version is in version, which a successful
// fake npm sets to CodeBurnVersion.
type installRig struct {
	t   *testing.T
	in  *Installer
	got chan *workerv1.UsageReaderStatus

	mu        sync.Mutex
	found     map[string]bool
	version   string
	npmArgs   []string
	npmErr    error
	npmBlock  chan struct{}
	refreshes int
	reads     int
}

// rigSetup is what a test sets before the rig connects.
type rigSetup struct {
	found   []string
	version string
	npmErr  error
	block   bool
	timeout time.Duration
}

func newInstallRig(t *testing.T, setup rigSetup) *installRig {
	t.Helper()
	r := &installRig{t: t, got: make(chan *workerv1.UsageReaderStatus, 16), found: map[string]bool{},
		version: setup.version, npmErr: setup.npmErr}
	for _, f := range setup.found {
		r.found[f] = true
	}
	if setup.block {
		r.npmBlock = make(chan struct{})
	}
	reader := NewReader(Config{
		LookPath: func(name string) (string, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.found[name] {
				return "/fake/" + name, nil
			}
			return "", exec.ErrNotFound
		},
		Agents: func() []string { return nil },
		Scan:   func() native.Report { return native.Report{} },
	})
	r.in = NewInstaller(InstallConfig{
		Reader: reader, Home: "/home/someone", Timeout: setup.timeout,
		Refresh: func() { r.mu.Lock(); r.refreshes++; r.mu.Unlock() },
		RunNpm: func(ctx context.Context, npm string, args ...string) ([]byte, error) {
			r.mu.Lock()
			r.npmArgs = append([]string{npm}, args...)
			block, err := r.npmBlock, r.npmErr
			r.mu.Unlock()
			if block != nil {
				select {
				case <-block:
				case <-ctx.Done():
					return []byte("npm ERR! slow"), ctx.Err()
				}
			}
			if err != nil {
				return []byte("npm ERR! something"), err
			}
			r.mu.Lock()
			r.version = CodeBurnVersion
			r.found[program] = true
			r.mu.Unlock()
			return nil, nil
		},
		ReadVersion: func(context.Context) string {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.reads++
			return r.version
		},
	})
	r.in.Connected(nil, func(m *workerv1.WorkerMessage) bool {
		r.got <- m.GetUsageReaderStatus()
		return true
	})
	return r
}

func (r *installRig) next() *workerv1.UsageReaderStatus {
	r.t.Helper()
	select {
	case st := <-r.got:
		return st
	case <-time.After(5 * time.Second):
		r.t.Fatal("no status sent")
		return nil
	}
}

func (r *installRig) ask(id string) {
	r.in.Handle(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_UsageReaderInstall{
		UsageReaderInstall: &workerv1.UsageReaderInstall{RequestId: id},
	}})
}

func TestInstallerReportsOnConnect(t *testing.T) {
	r := newInstallRig(t, rigSetup{found: []string{"npm"}})
	st := r.next()
	if st.GetState() != workerv1.UsageReaderStatus_STATE_IDLE || st.GetRequestId() != "" ||
		st.GetOfferedVersion() != CodeBurnVersion || !st.GetNpmAvailable() || st.GetInstalledVersion() != "" {
		t.Fatalf("status on connect = %v", st)
	}
}

func TestInstallerInstallsIntoLocalWithoutScripts(t *testing.T) {
	r := newInstallRig(t, rigSetup{found: []string{"npm"}})
	r.next()
	r.ask("ureq_1")

	st := r.next()
	if st.GetRequestId() != "ureq_1" || st.GetRefused() || st.GetState() != workerv1.UsageReaderStatus_STATE_INSTALLING {
		t.Fatalf("answer = %v, want accepted and installing", st)
	}
	st = r.next()
	if st.GetRequestId() != "ureq_1" || st.GetState() != workerv1.UsageReaderStatus_STATE_INSTALLED ||
		st.GetInstalledVersion() != CodeBurnVersion || st.GetReason() != "" {
		t.Fatalf("end = %v, want installed", st)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	want := []string{"/fake/npm", "install", "--global", "--prefix", filepath.Join("/home/someone", ".local"),
		"--ignore-scripts", "--no-audit", "--no-fund", "--loglevel=error", "codeburn@" + CodeBurnVersion}
	if !slices.Equal(r.npmArgs, want) {
		t.Fatalf("npm ran with %q, want %q", r.npmArgs, want)
	}
	if r.refreshes != 1 {
		t.Fatalf("usage read again %d times, want 1", r.refreshes)
	}
}

func TestInstallerRefusesWithoutNpm(t *testing.T) {
	r := newInstallRig(t, rigSetup{})
	if st := r.next(); st.GetNpmAvailable() {
		t.Fatal("npm reported available")
	}
	r.ask("ureq_1")
	st := r.next()
	if !st.GetRefused() || st.GetRequestId() != "ureq_1" || !strings.Contains(st.GetReason(), "npm is not on this machine's PATH") ||
		st.GetState() != workerv1.UsageReaderStatus_STATE_IDLE {
		t.Fatalf("answer = %v, want refused for npm", st)
	}
}

func TestInstallerRefusesWhenTheVersionIsThere(t *testing.T) {
	r := newInstallRig(t, rigSetup{found: []string{"npm", "codeburn"}, version: CodeBurnVersion})
	r.next()
	r.ask("ureq_1")
	if st := r.next(); !st.GetRefused() || !strings.Contains(st.GetReason(), "already installed") {
		t.Fatalf("answer = %v, want refused: already installed", st)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.npmArgs != nil {
		t.Fatal("npm ran")
	}
}

func TestInstallerUpdatesAnOlderVersion(t *testing.T) {
	r := newInstallRig(t, rigSetup{found: []string{"npm", "codeburn"}, version: "0.9.1"})
	if st := r.next(); st.GetInstalledVersion() != "0.9.1" {
		t.Fatalf("installed = %q", st.GetInstalledVersion())
	}
	r.ask("ureq_1")
	if st := r.next(); st.GetRefused() || st.GetState() != workerv1.UsageReaderStatus_STATE_INSTALLING {
		t.Fatalf("answer = %v, want taken", st)
	}
	if st := r.next(); st.GetState() != workerv1.UsageReaderStatus_STATE_INSTALLED {
		t.Fatalf("end = %v", st)
	}
}

func TestInstallerReportsAFailedNpm(t *testing.T) {
	exit := exec.Command("sh", "-c", "exit 3").Run()
	r := newInstallRig(t, rigSetup{found: []string{"npm"}, npmErr: exit})
	r.next()
	r.ask("ureq_1")
	r.next() // installing
	st := r.next()
	if st.GetState() != workerv1.UsageReaderStatus_STATE_FAILED || st.GetRequestId() != "ureq_1" ||
		st.GetReason() != "npm failed (exit code 3); the worker's log has its output" {
		t.Fatalf("end = %v", st)
	}
	if strings.Contains(st.GetReason(), "npm ERR!") {
		t.Fatal("npm's output reached the status")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refreshes != 0 {
		t.Fatal("usage read again after a failure")
	}
}

func TestInstallerTimesOut(t *testing.T) {
	r := newInstallRig(t, rigSetup{found: []string{"npm"}, block: true, timeout: 50 * time.Millisecond})
	r.next()
	r.ask("ureq_1")
	r.next() // installing
	if st := r.next(); st.GetState() != workerv1.UsageReaderStatus_STATE_FAILED || !strings.HasPrefix(st.GetReason(), "npm took longer than") {
		t.Fatalf("end = %v", st)
	}
}

func TestInstallerTakesOneInstallAtATime(t *testing.T) {
	r := newInstallRig(t, rigSetup{found: []string{"npm"}, block: true})
	r.next()
	r.ask("ureq_1")
	if st := r.next(); st.GetRefused() {
		t.Fatalf("first = %v", st)
	}
	r.ask("ureq_2")
	st := r.next()
	if st.GetRequestId() != "ureq_2" || !st.GetRefused() || st.GetReason() != "an install is already running" {
		t.Fatalf("second = %v, want refused", st)
	}
	close(r.npmBlock)
	if st := r.next(); st.GetRequestId() != "ureq_1" || st.GetState() != workerv1.UsageReaderStatus_STATE_INSTALLED {
		t.Fatalf("end = %v", st)
	}
}

func TestInstallerReportsAnEndMissedWhileOffline(t *testing.T) {
	r := newInstallRig(t, rigSetup{found: []string{"npm"}, block: true})
	r.next()
	r.ask("ureq_1")
	r.next() // installing
	r.in.Disconnected()
	close(r.npmBlock)
	// The end is not sent with no connection; wait until it has happened.
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.in.mu.Lock()
		done := !r.in.running
		r.in.mu.Unlock()
		if done || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.in.Connected(nil, func(m *workerv1.WorkerMessage) bool { r.got <- m.GetUsageReaderStatus(); return true })
	if st := r.next(); st.GetRequestId() != "ureq_1" || st.GetState() != workerv1.UsageReaderStatus_STATE_INSTALLED {
		t.Fatalf("on reconnect = %v, want the install's end", st)
	}
}

func TestCanInstallReader(t *testing.T) {
	for _, c := range []struct {
		mode          Mode
		off, quotaOff bool
		want          bool
	}{
		{ModeAuto, false, false, true},
		{ModeCodeBurn, false, false, true},
		{ModeNative, false, false, false},
		{ModeAuto, true, false, false},
		{ModeAuto, false, true, false},
	} {
		if got := CanInstallReader(c.mode, c.off, c.quotaOff); got != c.want {
			t.Errorf("CanInstallReader(%s, off=%v, quotaOff=%v) = %v", c.mode, c.off, c.quotaOff, got)
		}
	}
}

func TestLookPathOrLocalFindsLocalBin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	if _, err := LookPathOrLocal("codeburn"); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "codeburn"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LookPathOrLocal("codeburn"); err == nil {
		t.Fatal("found a file that cannot run")
	}
	if err := os.Chmod(filepath.Join(bin, "codeburn"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := LookPathOrLocal("codeburn"); err != nil || got != filepath.Join(bin, "codeburn") {
		t.Fatalf("LookPathOrLocal = %q, %v", got, err)
	}
}

func TestInstallerReadsTheVersionOnceBeforeItAnswers(t *testing.T) {
	r := newInstallRig(t, rigSetup{found: []string{"npm"}, block: true})
	r.next() // the status on connect read it once
	r.mu.Lock()
	r.reads = 0
	r.mu.Unlock()
	r.ask("ureq_1")
	r.next() // installing
	r.mu.Lock()
	reads := r.reads
	r.mu.Unlock()
	if reads != 1 {
		t.Fatalf("read the version %d times before answering, want 1", reads)
	}
	r.ask("ureq_2") // refused at once, from what is known
	if st := r.next(); !st.GetRefused() {
		t.Fatalf("second = %v", st)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.reads != 1 {
		t.Fatalf("a refusal read the version again (%d reads)", r.reads)
	}
	close(r.npmBlock)
}

func TestDefaultLookPathFindsCodeBurnInLocalBinFirst(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	onPath := t.TempDir()
	t.Setenv("PATH", onPath)
	for _, dir := range []string{onPath, filepath.Join(home, ".local", "bin")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"codeburn", "npm"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	// An older CodeBurn earlier on the PATH must not hide the one installed.
	if got, err := defaultLookPath("codeburn"); err != nil || got != filepath.Join(home, ".local", "bin", "codeburn") {
		t.Fatalf("codeburn = %q, %v", got, err)
	}
	// Anything else: the PATH first.
	if got, err := defaultLookPath("npm"); err != nil || got != filepath.Join(onPath, "npm") {
		t.Fatalf("npm = %q, %v", got, err)
	}
}
