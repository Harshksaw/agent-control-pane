package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
)

// joinTimeout bounds the whole exchange.
const joinTimeout = 30 * time.Second

// joinClient never follows a redirect. A 307 or 308 would resend the join
// code in the body to wherever it points, plain http included, past the
// --allow-http check made on --server.
var joinClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Join exchanges a join code for this worker's secret and stores it, with
// the server URL, in credential.json (design §4.3). The worker's identity is
// created first if this machine has none. Joining again replaces the
// credential: the control plane revokes the old secret. Plain http:// is
// refused for a server that is not on this machine, since the code and then
// the secret would cross the network in clear, unless allowHTTP.
func Join(ctx context.Context, cfg Config, server, code string, allowHTTP bool, log *slog.Logger) error {
	server = strings.TrimRight(server, "/")
	u, err := url.Parse(server)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("--server must be the control plane's URL, e.g. https://ro.example.com (got %q)", server)
	}
	if u.Scheme == "http" && !allowHTTP && !loopbackHost(u.Hostname()) {
		return fmt.Errorf("--server %s is plain http to another machine, which would send the secret in clear; use https, or pass --allow-http on a network you trust", server)
	}
	release, err := identity.LockStateDir(cfg.StateDir)
	if err != nil {
		return err
	}
	defer release()
	workerID, err := ResolveWorkerID(cfg, log)
	if err != nil {
		return err
	}

	body, _ := json.Marshal(map[string]string{
		"code": code, "worker_id": workerID, "display_name": cfg.DisplayName,
		"os": runtime.GOOS, "architecture": runtime.GOARCH,
	})
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server+"/api/v1/workers/join", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := joinClient.Do(req)
	if err != nil {
		return fmt.Errorf("join %s: %w", server, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return fmt.Errorf("join code is unknown, used or expired; create a new one on the dashboard")
	case http.StatusForbidden:
		return fmt.Errorf("worker %s belongs to another account", workerID)
	case http.StatusTooManyRequests:
		return fmt.Errorf("too many failed join attempts from this address; wait 15 minutes")
	default:
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("join %s: HTTP %d: %s", server, resp.StatusCode, bytes.TrimSpace(detail))
	}
	var joined struct {
		WorkerID string `json:"worker_id"`
		Secret   string `json:"secret"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&joined); err != nil || joined.Secret == "" {
		return fmt.Errorf("join %s: unexpected response", server)
	}
	if joined.WorkerID != workerID {
		return fmt.Errorf("join %s: the server answered for worker %s, not %s", server, joined.WorkerID, workerID)
	}
	if err := identity.SaveCredential(cfg.StateDir, identity.Credential{ServerURL: server, Secret: joined.Secret}); err != nil {
		return fmt.Errorf("save credential: %w", err)
	}
	log.Info("worker joined", slog.String(logging.WorkerID, workerID), slog.String("server", server),
		slog.String("state_dir", cfg.StateDir))
	return nil
}

// loopbackHost reports whether host names this machine.
func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
