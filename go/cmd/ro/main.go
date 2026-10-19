// Command ro is the Remote Orchestrator command-line client. It talks to the
// control plane's public REST API only; it never touches the database.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
)

type command struct {
	name    string
	summary string
	run     func(ctx context.Context, c *client, args []string) error // nil: planned
}

var commands = []command{
	{"version", "print the ro version", cmdVersion},
	{"status", "show control plane, context engine and worker status", cmdStatus},
	{"worker status", "show this machine's worker as the control plane sees it", cmdWorkerStatus},
	{"login", "sign in to a control plane (stores a token in cli.json)", cmdLogin},
	{"logout", "sign out and forget the token", cmdLogout},
	// Planned. Listed so the command surface is visible; not implemented.
	{"project", "manage projects", nil},
	{"objective", "create and inspect objectives", nil},
	{"workers", "list and manage workers", nil},
	{"logs", "stream execution logs", nil},
	{"approve", "respond to approval requests", nil},
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ro", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cpURL := fs.String("control-plane", "", "control plane base URL (env RO_CONTROL_PLANE_URL; default: the one you signed in to, else http://127.0.0.1:8080)")
	asJSON := fs.Bool("json", false, "print raw JSON")
	fs.Usage = func() { usage(fs, stderr) }
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		usage(fs, stderr)
		return 2
	}

	cmd, cmdArgs, ok := lookup(rest)
	if !ok {
		fmt.Fprintf(stderr, "ro: unknown command %q\n\n", strings.Join(rest, " "))
		usage(fs, stderr)
		return 2
	}
	if cmd.run == nil {
		fmt.Fprintf(stderr, "ro: %q is planned but not implemented yet\n", cmd.name)
		return 2
	}
	// No deadline on the whole command: login waits for a person to type.
	// Each request has its own (requestTimeout); Ctrl-C cancels.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	saved, err := loadCLIConfig()
	if errors.Is(err, errUnreadableConfig) {
		// Not fatal: login replaces the file, and other commands work signed out.
		fmt.Fprintf(stderr, "ro: ignoring %v; run ro login\n", err)
		saved, err = cliConfig{}, nil
	}
	if err != nil {
		fmt.Fprintln(stderr, "ro:", err)
		return 1
	}
	base := *cpURL
	for _, u := range []string{os.Getenv("RO_CONTROL_PLANE_URL"), saved.ServerURL, "http://127.0.0.1:8080"} {
		if base == "" {
			base = u
		}
	}
	c := &client{base: strings.TrimRight(base, "/"), json: *asJSON, out: stdout, saved: saved, http: &http.Client{
		Timeout: requestTimeout,
		// Never follow a redirect: Go would resend the Authorization header
		// to the same host on another scheme or port.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	// The token goes only to the server that issued it.
	if saved.Token != "" && c.base == strings.TrimRight(saved.ServerURL, "/") {
		c.token = saved.Token
	}
	if err := cmd.run(ctx, c, cmdArgs); err != nil {
		if ctx.Err() != nil {
			fmt.Fprintln(stderr, "ro: interrupted")
			return 130
		}
		fmt.Fprintln(stderr, "ro:", err)
		return 1
	}
	return 0
}

// lookup finds the longest command whose words prefix args.
func lookup(args []string) (command, []string, bool) {
	var best command
	bestLen := 0
	for _, c := range commands {
		words := strings.Fields(c.name)
		if len(words) > len(args) || len(words) <= bestLen {
			continue
		}
		match := true
		for i, w := range words {
			if args[i] != w {
				match = false
				break
			}
		}
		if match {
			best, bestLen = c, len(words)
		}
	}
	return best, args[bestLen:], bestLen > 0
}

func usage(fs *flag.FlagSet, w io.Writer) {
	fmt.Fprintln(w, "usage: ro [flags] <command>")
	fmt.Fprintln(w, "\ncommands:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range commands {
		suffix := ""
		if c.run == nil {
			suffix = "  (planned)"
		}
		fmt.Fprintf(tw, "  %s\t%s%s\n", c.name, c.summary, suffix)
	}
	_ = tw.Flush()
	fmt.Fprintln(w, "\nflags:")
	fs.PrintDefaults()
}

// requestTimeout bounds each request to the control plane.
var requestTimeout = 10 * time.Second

type client struct {
	base  string
	token string    // login session token for base, if signed in
	saved cliConfig // what cli.json holds, possibly for another server
	json  bool
	out   io.Writer
	http  *http.Client
}

var errNotFound = errors.New("not found")

// get fetches path and decodes it into v, echoing the body if --json is set.
func (c *client) get(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("control plane unreachable at %s: %w", c.base, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound {
		return errNotFound
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("not signed in to %s; run ro login", c.base)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if c.json {
		_, _ = c.out.Write(body)
	}
	return json.Unmarshal(body, v)
}

func cmdVersion(_ context.Context, c *client, _ []string) error {
	fmt.Fprintf(c.out, "ro %s (%s)\n", version.Version, version.Commit)
	return nil
}

type systemStatus struct {
	ControlPlane  struct{ Status, Version string } `json:"control_plane"`
	Database      struct{ Status string }          `json:"database"`
	ContextEngine struct{ Status string }          `json:"context_engine"`
	Workers       struct{ Total, Online int }      `json:"workers"`
}

func cmdStatus(ctx context.Context, c *client, _ []string) error {
	var s systemStatus
	if err := c.get(ctx, "/api/v1/system/status", &s); err != nil {
		return err
	}
	if c.json {
		return nil
	}
	tw := tabwriter.NewWriter(c.out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "control plane\t%s\t%s (%s)\n", s.ControlPlane.Status, c.base, s.ControlPlane.Version)
	fmt.Fprintf(tw, "database\t%s\n", s.Database.Status)
	fmt.Fprintf(tw, "context engine\t%s\n", s.ContextEngine.Status)
	fmt.Fprintf(tw, "workers\t%d online / %d registered\n", s.Workers.Online, s.Workers.Total)
	return tw.Flush()
}

type workerView struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"display_name"`
	HostName    string   `json:"host_name"` // absent from a control plane before D-032
	Tags        []string `json:"tags"`      // absent before D-034
	Notes       string   `json:"notes"`     // null when none, and absent before D-034
	Status      string   `json:"status"`
	OS          string   `json:"os"`
	Arch        string   `json:"architecture"`
	Version     string   `json:"worker_version"`
	Session     *struct {
		ID              string    `json:"id"`
		LastHeartbeatAt time.Time `json:"last_heartbeat_at"`
		EndReason       string    `json:"end_reason"`
	} `json:"session"`
}

// cmdWorkerStatus reports the worker whose identity lives on this machine.
func cmdWorkerStatus(ctx context.Context, c *client, _ []string) error {
	cfg, err := daemon.LoadConfig(config.FromOS())
	if err != nil {
		return err
	}
	id := cfg.WorkerID
	if id == "" {
		ident, err := loadIdentity(cfg.StateDir)
		if err != nil {
			return fmt.Errorf("no worker identity on this machine (has ro-worker run here?): %w", err)
		}
		id = ident
	}
	var w workerView
	err = c.get(ctx, "/api/v1/workers/"+url.PathEscape(id), &w)
	if errors.Is(err, errNotFound) {
		return fmt.Errorf("worker %s has never registered with %s", id, c.base)
	}
	if err != nil || c.json {
		return err
	}
	tw := tabwriter.NewWriter(c.out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "worker\t%s\n", w.ID)
	fmt.Fprintf(tw, "name\t%s\n", w.DisplayName)
	if w.HostName != "" && w.HostName != w.DisplayName {
		fmt.Fprintf(tw, "host name\t%s\n", w.HostName)
	}
	if len(w.Tags) > 0 {
		fmt.Fprintf(tw, "tags\t%s\n", strings.Join(w.Tags, ", "))
	}
	if w.Notes != "" {
		// The first line only; the dashboard shows the rest. A tab would
		// break the table's columns.
		first, _, more := strings.Cut(w.Notes, "\n")
		if more {
			first += " …"
		}
		fmt.Fprintf(tw, "notes\t%s\n", strings.ReplaceAll(first, "\t", " "))
	}
	fmt.Fprintf(tw, "status\t%s\n", w.Status)
	fmt.Fprintf(tw, "platform\t%s/%s\n", w.OS, w.Arch)
	fmt.Fprintf(tw, "version\t%s\n", w.Version)
	if w.Session != nil {
		fmt.Fprintf(tw, "session\t%s\n", w.Session.ID)
		fmt.Fprintf(tw, "last heartbeat\t%s\n", w.Session.LastHeartbeatAt.Local().Format(time.RFC3339))
		if w.Session.EndReason != "" {
			fmt.Fprintf(tw, "ended\t%s\n", w.Session.EndReason)
		}
	}
	return tw.Flush()
}
