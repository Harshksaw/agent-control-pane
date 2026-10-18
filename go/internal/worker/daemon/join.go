package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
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
	server, err := checkServer(server, allowHTTP)
	if err != nil {
		return err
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
	return exchange(ctx, cfg, server, workerID, code, log)
}

// checkServer returns the server URL without a trailing slash, or why it
// cannot be used.
func checkServer(server string, allowHTTP bool) (string, error) {
	server = strings.TrimRight(server, "/")
	u, err := url.Parse(server)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("--server must be the control plane's URL, e.g. https://ro.example.com (got %q)", server)
	}
	if u.Scheme == "http" && !allowHTTP && !loopbackHost(u.Hostname()) {
		return "", fmt.Errorf("--server %s is plain http to another machine, which would send the secret in clear; use https, or pass --allow-http on a network you trust", server)
	}
	return server, nil
}

// exchange trades a join code for the worker's secret and saves it. The
// caller holds the state dir's lock.
func exchange(ctx context.Context, cfg Config, server, workerID, code string, log *slog.Logger) error {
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

// Connecting from the browser (D-029): without a code, the worker opens a
// connect request, shows its link, and waits until a signed-in person
// approves it. The control plane then joins this worker itself and the
// poll that learns of the approval carries the worker's secret.

// connectWait bounds the wait for approval. The server's request lives 15
// minutes; this only guards against a server that never answers it.
const connectWait = 20 * time.Minute

// pollEvery turns the server's interval into the wait between polls. Tests
// shorten it.
var pollEvery = func(seconds int) time.Duration {
	if seconds < 1 {
		seconds = 3
	}
	return time.Duration(seconds) * time.Second
}

// openBrowser tries to open link in a browser on this machine, if it has
// one. Failure is silent: the link is printed anyway. Tests replace it.
var openBrowser = func(link string) {
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "darwin":
		cmd = exec.Command("open", link)
	case runtime.GOOS == "linux" && (os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""):
		cmd = exec.Command("xdg-open", link)
	default:
		return
	}
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}

type connectStarted struct {
	UserCode  string `json:"user_code"`
	PollToken string `json:"poll_token"`
	Interval  int    `json:"interval"`
}

// errConnectGone means the server no longer knows the request.
var errConnectGone = errors.New("the request expired, or the server restarted; run the command again")

// Connect joins this worker by browser approval. It prints the approval link
// and the code to out, opens the link if it can, and waits. A denied or
// expired request, or ctx ending, returns an error and writes nothing.
func Connect(ctx context.Context, cfg Config, server string, allowHTTP bool, out io.Writer, log *slog.Logger) error {
	server, err := checkServer(server, allowHTTP)
	if err != nil {
		return err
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

	var started connectStarted
	status, err := postJSON(ctx, server+"/api/v1/workers/connect", map[string]string{
		"worker_id": workerID, "display_name": cfg.DisplayName, "os": runtime.GOOS, "architecture": runtime.GOARCH,
	}, &started)
	switch {
	case err != nil:
		return fmt.Errorf("connect %s: %w", server, err)
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("too many connect requests from this address; wait 15 minutes, or use a code from Add worker")
	case status == http.StatusNotFound:
		return fmt.Errorf("%s does not support connecting from the browser; use a code from Add worker (--code)", server)
	case status != http.StatusCreated || started.UserCode == "" || started.PollToken == "":
		return fmt.Errorf("connect %s: HTTP %d", server, status)
	}

	link := server + "/connect?code=" + started.UserCode
	fmt.Fprintf(out, "\nTo connect this machine, open this link and sign in:\n\n    %s\n\n"+
		"Check that the page shows the code %s, then approve. Waiting (the link works for 15 minutes)...\n",
		link, started.UserCode)
	openBrowser(link)

	secret, err := waitForApproval(ctx, server, workerID, started)
	if err != nil {
		return err
	}
	if err := identity.SaveCredential(cfg.StateDir, identity.Credential{ServerURL: server, Secret: secret}); err != nil {
		return fmt.Errorf("save credential: %w", err)
	}
	log.Info("worker joined", slog.String(logging.WorkerID, workerID), slog.String("server", server),
		slog.String("state_dir", cfg.StateDir))
	fmt.Fprintln(out, "Approved.")
	return nil
}

// waitForApproval polls until the request is decided and returns the
// worker's secret. Network trouble and 5xx answers are retried until the wait
// runs out; anything else unexpected ends it at once.
func waitForApproval(ctx context.Context, server, workerID string, s connectStarted) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, connectWait)
	defer cancel()
	every := pollEvery(s.Interval)
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", errConnectGone
			}
			return "", ctx.Err()
		case <-time.After(every):
		}
		var p struct {
			Status   string `json:"status"`
			WorkerID string `json:"worker_id"`
			Secret   string `json:"secret"`
		}
		status, err := postJSON(ctx, server+"/api/v1/workers/connect/poll", map[string]string{"poll_token": s.PollToken}, &p)
		switch {
		case err != nil && status/100 == 2:
			return "", fmt.Errorf("connect %s: %w", server, err)
		case err != nil || status >= 500:
			continue // try again at the next interval
		case status == http.StatusNotFound:
			return "", errConnectGone
		case status == http.StatusForbidden:
			return "", fmt.Errorf("worker %s belongs to another account", workerID)
		case status == http.StatusTooManyRequests:
			return "", fmt.Errorf("too many failed join attempts from this address; wait 15 minutes")
		case status != http.StatusOK:
			return "", fmt.Errorf("connect %s: HTTP %d while waiting", server, status)
		}
		switch p.Status {
		case "approved":
			if p.Secret == "" || p.WorkerID != workerID {
				return "", fmt.Errorf("connect %s: approved, but the answer is for worker %q, not %s, or has no secret", server, p.WorkerID, workerID)
			}
			return p.Secret, nil
		case "denied":
			return "", errors.New("the request was denied in the browser")
		}
	}
}

// postJSON sends body and decodes a 2xx answer into into. It returns the
// status; a non-2xx body is discarded. Each request gets its own timeout.
func postJSON(ctx context.Context, endpoint string, body, into any) (int, error) {
	b, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := joinClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(into); err != nil {
			return resp.StatusCode, fmt.Errorf("unexpected response: %w", err)
		}
	}
	return resp.StatusCode, nil
}
