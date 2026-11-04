package daemon_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session/sessiontest"
)

// With a usable workspace the worker lists file_browser, and once the
// welcome lists it too, a file request is answered on the connection
// (D-047).
func TestWorkerAnswersFileRequests(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "projects", "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	cp := newFakeControlPlane(t, workerws.FeatureFileBrowser)
	cfg := runConfig(t)
	cfg.Session.WorkspaceDir, cfg.ProjectsDir = ws, filepath.Join(base, "projects")
	saveCredential(t, cfg.StateDir, cp.URL)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- daemon.RunWithBackend(ctx, cfg, quietLog(), sessiontest.NewBackend(nil)) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("worker did not stop")
		}
	})

	select {
	case h := <-cp.hellos:
		if !slices.Contains(h.GetCapabilities().GetFeatures(), workerws.FeatureFileBrowser) {
			t.Fatalf("features = %v, want file_browser", h.GetCapabilities().GetFeatures())
		}
		if !slices.Contains(h.GetCapabilities().GetFeatures(), workerws.FeatureContextSlot) {
			t.Fatalf("features = %v, want context_slot with the file browser's folders", h.GetCapabilities().GetFeatures())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no hello")
	}
	select {
	case <-cp.conns:
	case <-time.After(5 * time.Second):
		t.Fatal("no connection")
	}
	cp.toWorker(&workerv1.ControlPlaneMessage{Body: &workerv1.ControlPlaneMessage_FilesRequest{FilesRequest: &workerv1.FilesRequest{
		RequestId: "req_1", Kind: &workerv1.FilesRequest_Read{Read: &workerv1.ReadFile{Path: filepath.Join(ws, "README.md")}},
	}}})
	r := cp.next(t, func(m *workerv1.WorkerMessage) bool { return m.GetFilesReply().GetRequestId() == "req_1" }).GetFilesReply()
	if !r.GetLast() || string(r.GetContent().GetData()) != "hello" {
		t.Fatalf("reply = %v, want README.md's bytes", r)
	}
}
