// Command ro-worker is the Remote Orchestrator worker daemon. It runs one
// agent inside tmux (RO_AGENT, RO_TMUX_SESSION, RO_WORKSPACE_DIR), dials the
// control plane, registers, heartbeats, and streams the agent's terminal.
//
// Usage:
//
//	ro-worker                                          run (default)
//	ro-worker join --server https://<host> [--code XXXX-XXXX] [--allow-http]
//	ro-worker version
//	ro-worker ui check|choose|confirm ...              install.sh's menus (ui.go)
//
// join without --code prints a link to approve this machine in the browser
// and waits for it (D-029). With --code it exchanges a code from the
// dashboard's "Add worker". Either way it stores this worker's secret in
// credential.json; run needs it. When the control
// plane refuses the secret (revoked), or the hello as unauthorized, run
// exits with status 3 so a service manager can stop restarting it.
// --allow-http permits a plain http:// server on another machine.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/connection"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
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
			return join(args[1:])
		case "ui":
			return ui(args[1:], os.Stdout)
		}
		return fmt.Errorf("unknown command %q; usage: ro-worker [join|version|ui]", args[0])
	}
	cfg, err := daemon.LoadConfig(config.FromOS())
	if err != nil {
		return err
	}
	log, err := logging.New(os.Stderr, logging.Options{Service: "ro-worker", Level: cfg.LogLevel, Format: cfg.LogFormat})
	if err != nil {
		return err
	}
	// SIGTERM is what systemd and launchd send; os.Interrupt covers Ctrl-C
	// and is what Go delivers for Windows console/service stop events.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return daemon.Run(ctx, cfg, log)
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
