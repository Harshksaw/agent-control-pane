// Command control-plane is the Remote Orchestrator control plane: the
// authoritative owner of project state.
//
// Usage:
//
//	control-plane                 serve (default)
//	control-plane migrate up      apply database migrations
//	control-plane migrate status  list migrations
//	control-plane version
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/app"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/logging"
	"github.com/Harshksaw/agent-control-pane/go/internal/platform/version"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "control-plane:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "version" {
		fmt.Printf("control-plane %s (%s)\n", version.Version, version.Commit)
		return nil
	}
	cfg, err := app.LoadConfig(config.FromOS())
	if err != nil {
		return err
	}
	log, err := logging.New(os.Stderr, logging.Options{Service: "control-plane", Level: cfg.LogLevel, Format: cfg.LogFormat})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch {
	case len(args) == 0 || args[0] == "serve":
		return app.Serve(ctx, cfg, log)
	case args[0] == "migrate" && len(args) == 2:
		return app.Migrate(ctx, cfg, log, args[1])
	default:
		return fmt.Errorf("unknown command %q; usage: control-plane [serve | migrate up|status | version]", args)
	}
}
