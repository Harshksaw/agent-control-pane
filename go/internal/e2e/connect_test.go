package e2e

import (
	"bytes"
	"context"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/app"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/session"
)

// syncBuffer is a bytes.Buffer safe to read while ro-worker writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// D-029 end to end: a stranger signs up on the website, runs
// `ro-worker join` with no code, opens the link it prints, approves the
// machine, and the worker comes online in their account.
func TestSignUpAndConnectFromTheBrowser(t *testing.T) {
	cp := startControlPlane(t, func(c *app.Config) { c.OpenSignup = true })
	if tok := cp.stack.Accounts.SetupToken(); tok != "" {
		t.Fatal("a setup token exists although sign-up is open")
	}
	u := &user{t: t, cp: cp}
	u.token = u.signIn("/api/v1/auth/signup", map[string]string{"email": ownerEmail, "password": password})

	dir := t.TempDir()
	cfg := daemon.Config{
		StateDir: dir, DisplayName: "e2e laptop", MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
		Session: session.Config{Agent: "claude-code", TmuxSession: "ro-main", WorkspaceDir: dir},
	}
	out := &syncBuffer{}
	joined := make(chan error, 1)
	go func() { joined <- daemon.Connect(context.Background(), cfg, cp.URL, false, out, quiet) }()

	// The person reads the link off the terminal.
	link := regexp.MustCompile(`/connect\?code=([0-9A-Z]{4}-[0-9A-Z]{4})`)
	var code string
	for deadline := time.Now().Add(5 * time.Second); code == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if m := link.FindStringSubmatch(out.String()); m != nil {
			code = m[1]
		}
	}
	if code == "" {
		t.Fatalf("ro-worker printed no link: %q", out.String())
	}

	var info struct {
		DisplayName string `json:"display_name"`
		UserCode    string `json:"user_code"`
	}
	if got := u.call(http.MethodGet, "/api/v1/connect-requests/"+code, nil, &info); got != http.StatusOK ||
		info.DisplayName != "e2e laptop" || info.UserCode != code {
		t.Fatalf("approval page data = %d %+v", got, info)
	}
	if got := u.call(http.MethodPost, "/api/v1/connect-requests/"+code+"/approve", nil, nil); got != http.StatusNoContent {
		t.Fatalf("approve = %d, want 204", got)
	}
	select {
	case err := <-joined:
		if err != nil {
			t.Fatalf("ro-worker join: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("ro-worker join did not finish after approval")
	}

	w := startWorker(t, cfg)
	sess := u.waitForSession(w.ID)
	var list struct{ Workers []struct{ ID string } }
	if got := u.call(http.MethodGet, "/api/v1/workers", nil, &list); got != http.StatusOK ||
		!slices.ContainsFunc(list.Workers, func(x struct{ ID string }) bool { return x.ID == w.ID }) {
		t.Fatalf("workers = %d %+v, want %s", got, list, w.ID)
	}
	tb := u.openStream(sess.ID, 100, 30)
	if got := tb.ReadSnapshot(); got != scrollback {
		t.Fatalf("snapshot = %q, want the worker's scrollback", got)
	}
}
