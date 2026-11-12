// Command ro-worker is the Remote Orchestrator worker daemon. It runs one
// agent inside tmux (RO_AGENT, RO_TMUX_SESSION, RO_WORKSPACE_DIR), dials the
// control plane, registers, heartbeats, and streams the agent's terminal.
//
// Usage:
//
//	ro-worker                                          run (default)
//	ro-worker join --server https://<host> [--code XXXX-XXXX] [--allow-http]
//	ro-worker version
//	ro-worker rollback                                 go back to the version before the last update
//	ro-worker mcp --state-dir <dir>                    the Home agent's tools, over stdio (D-046)
//	sudo ro-worker setup-run-user [--worker-user NAME]  the user supervised agents run as (D-049)
//	ro-worker sign-in claude-code [--remove] [--state-dir DIR]  store a `claude setup-token` token for supervised runs (D-077)
//	ro-worker runs on|off|status [--env-file FILE]     turn supervised runs on or off here, or say what they need (D-080)
//	ro-worker ui check|choose|confirm ...              install.sh's menus (ui.go)
//
// mcp is the MCP server the Home agent starts (D-046): the worker's Home
// tab runs its agent with it configured, so the owner never runs it.
//
// setup-run-user, as root on Linux, creates the user ro-run that supervised
// agents run as, its group, the runs folder and one sudoers line letting
// the worker's user act as ro-run, never as root (D-049). install.sh runs
// it when it is run as root; it is safe to run again.
//
// sign-in claude-code reads the token `claude setup-token` printed from
// standard input and stores it, 0600, in the worker's state directory:
// supervised Claude Code runs then sign in with it instead of a copy of the
// worker user's own sign-in, which expires within hours (D-077). --remove
// deletes it from the worker; it does not revoke it. It must run as the
// worker's user: it refuses a state directory that does not hold the
// worker's credential.json or is not that user's own.
//
// runs on and runs off set RO_MANAGED_RUNS in the worker's env file
// (install.sh's worker.env, or --env-file), changing that line only, and
// restart the worker's user service so it reads it; status says whether
// the file turns runs on, whether the run user is ready, and which
// sign-in each agent would use. None of them prints the file's other
// lines or a token (D-080, runs.go).
//
// join without --code prints a link to approve this machine in the browser
// and waits for it (D-029). With --code it exchanges a code from the
// dashboard's "Add worker". Either way it stores this worker's secret in
// credential.json; run needs it. When the control
// plane refuses the secret (revoked), or the hello as unauthorized, run
// exits with status 3 so a service manager can stop restarting it.
// --allow-http permits a plain http:// server on another machine.
//
// run updates itself to the control plane's version when that is a newer
// signed release (D-033): it swaps its binary and execs it again, in the
// same process, so a service manager keeps tracking it. RO_AUTO_UPDATE=off
// turns that off.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/hometools"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/update"
)

// exitCredentialRefused is the exit status when the control plane refuses
// the worker's secret. Retrying cannot help; the worker must join again.
const exitCredentialRefused = 3

func main() {
	if err := run(os.Args[1:]); err != nil {
		var status exitStatus
		if errors.As(err, &status) {
			os.Exit(int(status))
		}
		fmt.Fprintln(os.Stderr, "ro-worker:", err)
		os.Exit(exitCode(err))
	}
}

func exitCode(err error) int {
	if errors.Is(err, connection.ErrCredentialRefused) {
		return exitCredentialRefused
	}
	return 1
}

const joinUsage = "usage: ro-worker join --server https://<host> [--code XXXX-XXXX] [--allow-http]"

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "version":
			fmt.Printf("ro-worker %s (%s)\n", version.Version, version.Commit)
			return nil
		case "join":
			// It holds the worker's secret while it writes it.
			if err := notDumpable(); err != nil {
				return fmt.Errorf("make the worker's memory private: %w", err)
			}
			return join(args[1:])
		case "ui":
			return ui(args[1:], os.Stdout)
		case "rollback":
			return rollback()
		case "mcp":
			return serveMCP(args[1:])
		case "setup-run-user":
			return setupRunUser(args[1:], os.Stdout)
		case "sign-in":
			return signIn(args[1:], os.Stdin, os.Stderr)
		case "runs":
			return runsCmd(args[1:], os.Stdout)
		}
		return fmt.Errorf("unknown command %q; usage: ro-worker [join|version|rollback|mcp|setup-run-user|sign-in|runs|ui]", args[0])
	}
	// Before the secret is read: no agent of this user may read it from
	// the worker's environment or memory.
	if err := notDumpable(); err != nil {
		return fmt.Errorf("make the worker's memory private: %w", err)
	}
	cfg, err := daemon.LoadConfig(config.FromOS())
	if err != nil {
		return err
	}
	cfg.Binary = selfPath()
	log, err := logging.New(os.Stderr, logging.Options{Service: "ro-worker", Level: cfg.LogLevel, Format: cfg.LogFormat})
	if err != nil {
		return err
	}
	// SIGTERM is what systemd and launchd send; os.Interrupt covers Ctrl-C
	// and is what Go delivers for Windows console/service stop events.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = daemon.Run(ctx, cfg, log)
	// An update and the owner's Restart worker (D-057) both run the binary
	// on disk again, in this process.
	if errors.Is(err, daemon.ErrRestartForUpdate) || errors.Is(err, daemon.ErrRestart) {
		stop()
		return reexec(cfg.Binary)
	}
	return err
}

// selfPath is the running binary's real path, or "" (self-update off) when
// it cannot be found.
func selfPath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

const mcpUsage = "usage: ro-worker mcp --state-dir <dir>"

// serveMCP serves the Home agent's tools on stdin and stdout until the agent
// closes them. Standard output carries the protocol, so nothing else may
// write there.
func serveMCP(args []string) error {
	fl := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	stateDir := fl.String("state-dir", "", "the worker's state directory, where the Home socket is")
	if err := fl.Parse(args); err != nil || !filepath.IsAbs(*stateDir) || fl.NArg() > 0 {
		return errors.New(mcpUsage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := hometools.NewMCPServer(*stateDir, version.Version).Run(ctx, &mcp.StdioTransport{})
	if ctx.Err() != nil || errors.Is(err, io.EOF) {
		return nil // the agent ended
	}
	return err
}

func rollback() error {
	cfg, err := daemon.LoadConfig(config.FromOS())
	if err != nil {
		return err
	}
	bin := selfPath()
	if bin == "" {
		return errors.New("cannot find this binary's path")
	}
	prev, err := update.Rollback(cfg.StateDir, bin, version.Version)
	if err != nil {
		return err
	}
	fmt.Printf("Rolled back from %s to %s; %s will not be installed automatically again.\n", version.Version, prev, version.Version)
	fmt.Println("Restart the worker: systemctl --user restart ro-worker")
	return nil
}

func join(args []string) error {
	fl := flag.NewFlagSet("join", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	server := fl.String("server", "", "the control plane's URL, e.g. https://ro.example.com")
	code := fl.String("code", "", "the join code from Add worker; without it, approve this machine in the browser")
	allowHTTP := fl.Bool("allow-http", false, "allow a plain http:// server on another machine")
	if err := fl.Parse(args); err != nil || *server == "" || fl.NArg() > 0 {
		return errors.New(joinUsage)
	}
	cfg, err := daemon.LoadConfig(config.FromOS())
	if err != nil {
		return err
	}
	log, err := logging.New(os.Stderr, logging.Options{Service: "ro-worker", Level: cfg.LogLevel, Format: cfg.LogFormat})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *code == "" {
		err = daemon.Connect(ctx, cfg, *server, *allowHTTP, os.Stdout, log)
	} else {
		err = daemon.Join(ctx, cfg, *server, *code, *allowHTTP, log)
	}
	if err != nil {
		return err
	}
	fmt.Println("Joined. Start the worker with: ro-worker")
	return nil
}
