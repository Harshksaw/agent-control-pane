// Command ro-worker is the Remote Orchestrator worker daemon. It runs one
// agent inside tmux (RO_AGENT, RO_TMUX_SESSION, RO_WORKSPACE_DIR), dials the
// control plane, registers, heartbeats, and streams the agent's terminal.
//
// Usage:
//
//	ro-worker           run (default)
//	ro-worker version
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "ro-worker:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		if args[0] == "version" {
			fmt.Printf("ro-worker %s (%s)\n", version.Version, version.Commit)
			return nil
		}
		return fmt.Errorf("unknown command %q; usage: ro-worker [version]", args[0])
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
