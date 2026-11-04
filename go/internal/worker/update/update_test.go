package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/release"
)

// fakeBinary is a shell script that answers `version` like ro-worker.
func fakeBinary(name, version string) []byte {
	return []byte(fmt.Sprintf("#!/bin/sh\necho \"%s %s (test)\"\n", name, version))
}

type fakeRelease struct {
	version string
	files   map[string][]byte // path under the base URL -> body
}

// newRelease builds a signed release for this platform holding ro-worker
// (reporting workerVersion) and ro.
func newRelease(t *testing.T, key ed25519.PrivateKey, version, workerVersion string) *fakeRelease {
	t.Helper()
	pkg := release.PackageName(version, runtime.GOOS, runtime.GOARCH)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string][]byte{
		pkg + "/ro-worker": fakeBinary("ro-worker", workerVersion),
		pkg + "/ro":        fakeBinary("ro", workerVersion),
	} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + pkg + ".tar.gz\n")
	return &fakeRelease{version: version, files: map[string][]byte{
		version + "/" + pkg + ".tar.gz":  buf.Bytes(),
		version + "/" + release.SumsFile: sums,
		version + "/" + release.SigFile:  []byte(release.Sign(key, version, sums) + "\n"),
	}}
}

func (r *fakeRelease) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, ok := r.files[strings.TrimPrefix(req.URL.Path, "/downloads/")]
		if !ok {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type fixture struct {
	dir, binary, ro, state string
	cfg                    Config
}

func newFixture(t *testing.T, srv *httptest.Server, pub ed25519.PublicKey, current string) *fixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script binaries")
	}
	f := &fixture{dir: t.TempDir(), state: t.TempDir()}
	f.binary = filepath.Join(f.dir, "ro-worker")
	f.ro = filepath.Join(f.dir, "ro")
	if err := os.WriteFile(f.binary, fakeBinary("ro-worker", current), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.ro, fakeBinary("ro", current), 0o755); err != nil {
		t.Fatal(err)
	}
	f.cfg = Config{
		Binary: f.binary, StateDir: f.state, DownloadBase: srv.URL + "/downloads",
		Current: current, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		Keys: []ed25519.PublicKey{pub}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return f
}

func keys(t *testing.T) (ed25519.PrivateKey, ed25519.PublicKey) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return priv, pub
}

func mustVersion(t *testing.T, path string) string {
	t.Helper()
	v, err := versionOf(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return v
}

// offerAndWait offers target and waits for ready or for the updater to go
// idle.
func offerAndWait(t *testing.T, u *Updater, target string, ready <-chan string) (string, bool) {
	t.Helper()
	u.Offer(target)
	deadline := time.After(10 * time.Second)
	for {
		select {
		case v := <-ready:
			return v, true
		case <-deadline:
			t.Fatal("updater did not finish")
		case <-time.After(10 * time.Millisecond):
			u.mu.Lock()
			idle, applied := !u.running, u.applied
			u.mu.Unlock()
			// An update in place is marked before ready is called: it is
			// coming, and this wait's deadline bounds it.
			if idle && !applied {
				select {
				case v := <-ready:
					return v, true
				default:
					return "", false
				}
			}
		}
	}
}

func TestUpdateSwapsBothBinariesAndRegisters(t *testing.T) {
	priv, pub := keys(t)
	rel := newRelease(t, priv, "v0.4.1", "v0.4.1")
	f := newFixture(t, rel.serve(t), pub, "v0.4.0")
	ready := make(chan string, 1)
	u := New(context.Background(), f.cfg, func(v string) { ready <- v })

	if v, ok := offerAndWait(t, u, "v0.4.1", ready); !ok || v != "v0.4.1" {
		t.Fatalf("ready = %q %v", v, ok)
	}
	if got := mustVersion(t, f.binary); got != "v0.4.1" {
		t.Errorf("ro-worker is %s", got)
	}
	if out, _ := os.ReadFile(f.ro); !bytes.Contains(out, []byte("v0.4.1")) {
		t.Errorf("ro not replaced: %s", out)
	}
	if got := mustVersion(t, prevPath(f.binary)); got != "v0.4.0" {
		t.Errorf("ro-worker.prev is %s", got)
	}
	s, _ := loadState(f.state)
	if s.Status != statusPending || s.From != "v0.4.0" || s.To != "v0.4.1" {
		t.Fatalf("state %+v", s)
	}
	// A second offer after the swap does nothing.
	u.Offer("v0.4.1")
	if leftovers, _ := filepath.Glob(filepath.Join(f.dir, ".*")); len(leftovers) != 0 {
		t.Errorf("staging files left: %v", leftovers)
	}

	// The new process starts, then registers.
	if rb, err := Startup(f.state, f.binary, "v0.4.1"); err != nil || rb {
		t.Fatalf("Startup = %v %v", rb, err)
	}
	if from, err := Registered(f.state, "v0.4.1"); err != nil || from != "v0.4.0" {
		t.Fatalf("Registered = %q %v", from, err)
	}
	if from, _ := Registered(f.state, "v0.4.1"); from != "" {
		t.Error("Registered reported the update twice")
	}
}

func TestUpdateRefusals(t *testing.T) {
	priv, pub := keys(t)
	otherPriv, _ := keys(t)
	for name, tc := range map[string]struct {
		current, target string
		release         func() *fakeRelease
		mutate          func(*fixture)
		wantSwap        bool
	}{
		"older server":    {current: "v0.4.1", target: "v0.4.0"},
		"same version":    {current: "v0.4.1", target: "v0.4.1"},
		"pre-release":     {current: "v0.4.0", target: "v0.4.1-rc1"},
		"dev server":      {current: "v0.4.0", target: "0.0.0-dev"},
		"dev worker":      {current: "0.0.0-dev", target: "v0.4.1"},
		"no keys":         {current: "v0.4.0", target: "v0.4.1", mutate: func(f *fixture) { f.cfg.Keys = nil }},
		"wrong signature": {current: "v0.4.0", target: "v0.4.1", release: func() *fakeRelease { return newRelease(t, otherPriv, "v0.4.1", "v0.4.1") }},
		"bad checksum": {current: "v0.4.0", target: "v0.4.1", release: func() *fakeRelease {
			r := newRelease(t, priv, "v0.4.1", "v0.4.1")
			for k, v := range r.files {
				if strings.HasSuffix(k, ".tar.gz") {
					r.files[k] = append(v, 0)
				}
			}
			return r
		}},
		"binary reports another version": {current: "v0.4.0", target: "v0.4.1", release: func() *fakeRelease { return newRelease(t, priv, "v0.4.1", "v0.4.0") }},
		"missing release":                {current: "v0.4.0", target: "v0.4.2"},
		"failed before": {current: "v0.4.0", target: "v0.4.1", mutate: func(f *fixture) {
			if err := saveState(f.state, State{Failed: []string{"v0.4.1"}}); err != nil {
				t.Fatal(err)
			}
		}},
		"plain http to another host": {current: "v0.4.0", target: "v0.4.1", mutate: func(f *fixture) {
			f.cfg.DownloadBase = "http://example.com/downloads"
		}},
		"busy": {current: "v0.4.0", target: "v0.4.1", mutate: func(f *fixture) { f.cfg.Busy = func() bool { return true } }},
	} {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, priv, "v0.4.1", "v0.4.1")
			if tc.release != nil {
				rel = tc.release()
			}
			f := newFixture(t, rel.serve(t), pub, tc.current)
			if tc.mutate != nil {
				tc.mutate(f)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ready := make(chan string, 1)
			u := New(ctx, f.cfg, func(v string) { ready <- v })
			if _, ok := offerAndWait(t, u, tc.target, ready); ok {
				t.Fatal("updated")
			}
			if got := mustVersion(t, f.binary); got != tc.current {
				t.Errorf("ro-worker changed to %s", got)
			}
			if leftovers, _ := filepath.Glob(filepath.Join(f.dir, ".*")); len(leftovers) != 0 {
				t.Errorf("staging files left: %v", leftovers)
			}
		})
	}
}

func TestUnwritableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	if err := os.Chmod(f.dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.dir, 0o755) })
	u := New(context.Background(), f.cfg, func(string) {})
	if _, err := u.Prepare(context.Background(), "v0.4.1"); !errors.Is(err, ErrNotWritable) {
		t.Fatalf("got %v, want ErrNotWritable", err)
	}
}

func TestRollbackAfterThreeFailedStarts(t *testing.T) {
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	ready := make(chan string, 1)
	u := New(context.Background(), f.cfg, func(v string) { ready <- v })
	if _, ok := offerAndWait(t, u, "v0.4.1", ready); !ok {
		t.Fatal("no update")
	}
	for i := 1; i <= maxAttempts; i++ {
		if rb, err := Startup(f.state, f.binary, "v0.4.1"); err != nil || rb {
			t.Fatalf("start %d: rolledBack=%v err=%v", i, rb, err)
		}
	}
	rb, err := Startup(f.state, f.binary, "v0.4.1")
	if err != nil || !rb {
		t.Fatalf("start %d: rolledBack=%v err=%v", maxAttempts+1, rb, err)
	}
	if got := mustVersion(t, f.binary); got != "v0.4.0" {
		t.Errorf("after rollback ro-worker is %s", got)
	}
	if out, _ := os.ReadFile(f.ro); !bytes.Contains(out, []byte("v0.4.0")) {
		t.Errorf("ro not rolled back: %s", out)
	}
	// The old binary starts cleanly and never tries v0.4.1 again.
	if rb, err := Startup(f.state, f.binary, "v0.4.0"); err != nil || rb {
		t.Fatalf("old start: %v %v", rb, err)
	}
	f.cfg.Current = "v0.4.0"
	u = New(context.Background(), f.cfg, func(v string) { ready <- v })
	if _, ok := offerAndWait(t, u, "v0.4.1", ready); ok {
		t.Fatal("retried a failed version")
	}
	s, _ := loadState(f.state)
	if !s.failed("v0.4.1") {
		t.Fatalf("v0.4.1 not marked failed: %+v", s)
	}
}

func TestSwapThatDidNotTakeIsMarkedFailed(t *testing.T) {
	state := t.TempDir()
	if err := saveState(state, State{Status: statusPending, From: "v0.4.0", To: "v0.4.1"}); err != nil {
		t.Fatal(err)
	}
	if rb, err := Startup(state, "/nonexistent/ro-worker", "v0.4.0"); err != nil || rb {
		t.Fatalf("Startup = %v %v", rb, err)
	}
	s, _ := loadState(state)
	if s.Status != "" || !s.failed("v0.4.1") {
		t.Fatalf("state %+v", s)
	}
}

func TestManualRollback(t *testing.T) {
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	if _, err := Rollback(f.state, f.binary, "v0.4.0"); err == nil {
		t.Fatal("rolled back with no previous binary")
	}
	ready := make(chan string, 1)
	u := New(context.Background(), f.cfg, func(v string) { ready <- v })
	if _, ok := offerAndWait(t, u, "v0.4.1", ready); !ok {
		t.Fatal("no update")
	}
	prev, err := Rollback(f.state, f.binary, "v0.4.1")
	if err != nil || prev != "v0.4.0" {
		t.Fatalf("Rollback = %q %v", prev, err)
	}
	if got := mustVersion(t, f.binary); got != "v0.4.0" {
		t.Errorf("ro-worker is %s", got)
	}
	if s, _ := loadState(f.state); !s.failed("v0.4.1") {
		t.Error("rolled-back version not marked failed")
	}
}
