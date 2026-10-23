package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/release"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/update"
)

// TestWorkerUpdatesItselfToTheControlPlanesVersion: a v0.0.1 worker connects
// to a control plane (a dev build of main, D-040) that offers v0.0.2, fetches the signed v0.0.2
// release, puts it in place and asks to be restarted. Started again as
// v0.0.2, it records the update and reconnects, and its terminal session is
// the same one (D-033).
func TestWorkerUpdatesItselfToTheControlPlanesVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script binaries")
	}
	// The control plane is a dev build of main (D-040) that carries the
	// published v0.0.2 and offers it; the worker's version comes from its
	// config. Not parallel: it changes package variables.
	prevVersion, prevRelease := version.Version, version.WorkerRelease
	version.Version, version.WorkerRelease = "0.0.0-dev+0123456789ab", "v0.0.2"
	t.Cleanup(func() { version.Version, version.WorkerRelease = prevVersion, prevRelease })

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	downloads := serveRelease(t, priv, "v0.0.2")

	cp := startControlPlane(t)
	owner := cp.setUp(t, ownerEmail)
	cfg := joinWorker(t, cp, owner.joinCode())
	binDir := t.TempDir()
	cfg.Binary = filepath.Join(binDir, "ro-worker")
	if err := os.WriteFile(cfg.Binary, scriptBinary("v0.0.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.Version, cfg.ReleaseKeys = "v0.0.1", []ed25519.PublicKey{pub}
	cfg.AutoUpdate, cfg.DownloadURL = true, downloads+"/downloads"

	w := startWorker(t, cfg)
	before := owner.waitForSession(w.ID)
	if err := w.exit(t); !errors.Is(err, daemon.ErrRestartForUpdate) {
		t.Fatalf("worker exited with %v, want ErrRestartForUpdate", err)
	}
	out, err := os.ReadFile(cfg.Binary)
	if err != nil || !bytes.Contains(out, []byte("v0.0.2")) {
		t.Fatalf("binary not replaced: %s %v", out, err)
	}

	// What main's re-exec does: the same config, now running v0.0.2.
	cfg.Version = "v0.0.2"
	w = startWorker(t, cfg)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if s := readUpdateState(t, cfg.StateDir); s.Status == "done" && s.From == "v0.0.1" && s.To == "v0.0.2" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("update not recorded: %+v", readUpdateState(t, cfg.StateDir))
		}
		time.Sleep(20 * time.Millisecond)
	}
	var got struct {
		WorkerVersion string `json:"worker_version"`
	}
	if code := owner.call(http.MethodGet, "/api/v1/workers/"+w.ID, nil, &got); code != http.StatusOK || got.WorkerVersion != "v0.0.2" {
		t.Fatalf("GET worker = %d %+v, want worker_version v0.0.2", code, got)
	}
	if after := owner.waitForSession(w.ID); after.ID != before.ID {
		t.Errorf("terminal session changed across the update: %s -> %s", before.ID, after.ID)
	}
}

func scriptBinary(v string) []byte {
	return []byte(fmt.Sprintf("#!/bin/sh\necho \"ro-worker %s (e2e)\"\n", v))
}

func readUpdateState(t *testing.T, dir string) update.State {
	t.Helper()
	var s update.State
	b, err := os.ReadFile(filepath.Join(dir, update.StateFile))
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// serveRelease serves a signed release of v for this platform, as the
// download server would, and returns its base URL.
func serveRelease(t *testing.T, key ed25519.PrivateKey, v string) string {
	t.Helper()
	pkg := release.PackageName(v, runtime.GOOS, runtime.GOARCH)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := scriptBinary(v)
	if err := tw.WriteHeader(&tar.Header{Name: pkg + "/ro-worker", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + pkg + ".tar.gz\n")
	files := map[string][]byte{
		v + "/" + pkg + ".tar.gz":  buf.Bytes(),
		v + "/" + release.SumsFile: sums,
		v + "/" + release.SigFile:  []byte(release.Sign(key, v, sums)),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[strings.TrimPrefix(r.URL.Path, "/downloads/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
