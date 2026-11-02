package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"runtime"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/runuser"
)

const setupRunUserUsage = "usage: sudo ro-worker setup-run-user [--worker-user NAME] [--runs-dir DIR]"

// setupRunUser creates the run user that supervised agents run as (D-049):
// install.sh runs it as root, or the owner later with sudo. The worker's
// user defaults to the one that ran sudo.
func setupRunUser(args []string, out io.Writer) error {
	fl := flag.NewFlagSet("setup-run-user", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	workerUser := fl.String("worker-user", os.Getenv("SUDO_USER"), "the user that runs ro-worker")
	runsDir := fl.String("runs-dir", files.DefaultRunsDir, "where supervised runs keep their clones (RO_RUNS_DIR)")
	if err := fl.Parse(args); err != nil || fl.NArg() > 0 {
		return errors.New(setupRunUserUsage)
	}
	if runtime.GOOS != "linux" {
		return errors.New("the run user is for Linux; on this machine supervised runs are not offered")
	}
	if os.Geteuid() != 0 {
		return errors.New("run it as root: " + setupRunUserUsage)
	}
	if *workerUser == "" || *workerUser == "root" {
		return errors.New("say which user runs ro-worker: " + setupRunUserUsage)
	}
	r, err := runuser.Setup(context.Background(), runuser.System(), runuser.Config{WorkerUser: *workerUser, RunsDir: *runsDir})
	for _, d := range r.Done {
		fmt.Fprintln(out, "  "+d)
	}
	if err != nil {
		return err
	}
	if len(r.Done) == 0 {
		fmt.Fprintf(out, "  %s is set up: %s may run supervised agents as it\n", runuser.User, *workerUser)
	}
	if u, err := user.Lookup(*workerUser); err == nil && r.GroupAdded && sessionRunning(u.Uid) {
		// The user's service manager, and so the running worker, keeps the
		// groups it started with.
		fmt.Fprintf(out, "  %s's running worker joins %s when its session starts again: reboot, or\n"+
			"    sudo systemctl restart user@%s.service   (this ends the agents in its tabs)\n", *workerUser, runuser.Group, u.Uid)
	}
	return nil
}

// sessionRunning reports whether the user with uid has a session, and so a
// service manager that started before it joined the run group.
func sessionRunning(uid string) bool {
	_, err := os.Stat("/run/user/" + uid)
	return err == nil
}
