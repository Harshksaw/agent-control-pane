package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/files"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/runuser"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/signin"
)

// `ro-worker runs on|off|status` is the owner's switch for supervised runs
// on this worker (D-080, Run UI design §6). The worker decides what it
// offers (D-062): on and off set RO_MANAGED_RUNS in the env file its
// service reads, and restart the service so it reads it; status says what
// the file asks for and what a run needs here, the run user and a
// provider sign-in. Nothing here prints a line of the env file, a value
// from it, or a token: only which source a sign-in would come from.

const runsUsage = "usage: ro-worker runs on|off|status [--env-file FILE]"

// managedRunsKey is the variable the worker reads at start (D-062).
const managedRunsKey = "RO_MANAGED_RUNS"

// restartCommand restarts the worker install.sh set up as a user service.
const restartCommand = "systemctl --user restart ro-worker"

// runsSudo is the sudo the executor enters the run user through: the
// self-check's.
const runsSudo = "/usr/bin/sudo"

// maxEnvFile bounds what is read of the env file: a few hundred bytes from
// install.sh, more with the owner's keys, never this.
const maxEnvFile = 1 << 20

// runsHost is what `ro-worker runs` does outside its env file; tests
// replace it.
type runsHost struct {
	// restart restarts the running worker service. restarted is false,
	// with no error, when no ro-worker service is running here.
	restart func() (restarted bool, err error)
	// runUser is nil when supervised agents can run as the run user with
	// the runs folder runsDir, else why not.
	runUser func(runsDir string) error
}

// systemRunsHost is the machine's: the user's systemd and the worker's
// own run-user self-check.
func systemRunsHost() runsHost {
	return runsHost{restart: restartWorkerService, runUser: checkRunUser}
}

func runsCmd(args []string, out io.Writer) error {
	return runsWith(args, out, systemRunsHost())
}

func runsWith(args []string, out io.Writer, h runsHost) error {
	if len(args) == 0 {
		return errors.New(runsUsage)
	}
	fl := flag.NewFlagSet("runs", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	envFlag := fl.String("env-file", "", "the env file the worker's service reads (default: the one install.sh writes)")
	if err := fl.Parse(args[1:]); err != nil || fl.NArg() > 0 {
		return errors.New(runsUsage)
	}
	path := *envFlag
	if path == "" {
		p, ok := installEnvFile()
		if !ok {
			return errors.New("no home folder to find worker.env in: pass --env-file")
		}
		path = p
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("the env file %q must be an absolute path", path)
	}
	switch args[0] {
	case "on", "off":
		return switchRuns(path, args[0], out, h)
	case "status":
		vals, err := readEnvValues(path)
		if err != nil {
			return err
		}
		if vals[managedRunsKey] == "on" {
			fmt.Fprintf(out, "supervised runs: on (%s=on in %s)\n", managedRunsKey, path)
		} else {
			fmt.Fprintf(out, "supervised runs: off (%s is not on in %s; turn them on with `ro-worker runs on`)\n", managedRunsKey, path)
		}
		needs(out, vals, h)
		return nil
	}
	return errors.New(runsUsage)
}

// switchRuns sets RO_MANAGED_RUNS to value in the env file and restarts
// the worker so it reads it. A file that already asks for value is left
// alone and the worker is not restarted: a restart stops the runs in
// progress.
func switchRuns(path, value string, out io.Writer, h runsHost) error {
	target, fi, data, err := openEnvFile(path)
	if err != nil {
		return err
	}
	vals := envValues(data)
	changed := vals[managedRunsKey] != value
	if changed {
		if err := writeFileAtomic(target, setEnvLine(data, managedRunsKey, value), fi.Mode().Perm()); err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}
		fmt.Fprintf(out, "supervised runs: %s (%s=%s written to %s)\n", value, managedRunsKey, value, path)
	} else {
		fmt.Fprintf(out, "supervised runs: %s (%s was already %s in %s)\n", value, managedRunsKey, value, path)
	}
	var failed error
	switch {
	case !changed:
		fmt.Fprintf(out, "worker: not restarted; if the running worker does not show it yet, restart it: %s\n", restartCommand)
	default:
		restarted, err := h.restart()
		switch {
		case err != nil:
			fmt.Fprintf(out, "worker: not restarted (%v); restart it yourself: %s\n", err, restartCommand)
			failed = exitStatus(1)
		case restarted:
			fmt.Fprintf(out, "worker: restarted (%s)\n", restartCommand)
		default:
			fmt.Fprintf(out, "worker: not restarted: no ro-worker user service is running here; restart the worker so it reads %s: %s, or stop and start a worker you run by hand\n", filepath.Base(path), restartCommand)
		}
	}
	if value == "on" {
		vals[managedRunsKey] = value
		needs(out, vals, h)
	}
	return failed
}

// needs prints what a supervised run needs on this worker, one line each:
// the run user, and a sign-in per agent that needs one, as the worker's
// service would find it with the env file's values.
func needs(out io.Writer, vals map[string]string, h runsHost) {
	runsDir := vals["RO_RUNS_DIR"]
	if runsDir == "" {
		runsDir = files.DefaultRunsDir
	}
	if err := h.runUser(runsDir); err != nil {
		fmt.Fprintf(out, "run user: not ready: %v (only the mock agent runs without it)\n", err)
	} else {
		fmt.Fprintf(out, "run user: ready (%s, runs folder %s)\n", runuser.User, runsDir)
	}
	stateDir := vals["RO_WORKER_STATE_DIR"]
	if !filepath.IsAbs(stateDir) {
		stateDir, _ = installStateDir()
	}
	// The service's environment is the env file's: a variable exported in
	// this shell does not reach it.
	src := signin.Sources{StateDir: stateDir, Getenv: func(k string) string { return vals[k] }}
	for _, agent := range []string{signin.ClaudeCode, signin.Codex} {
		si, err := src.SignIn(agent, 0)
		if err != nil {
			fmt.Fprintf(out, "sign-in %s: none: %s\n", agent, strings.TrimPrefix(err.Error(), agent+": "))
			continue
		}
		fmt.Fprintf(out, "sign-in %s: %s\n", agent, describeSource(si.Source))
	}
}

// describeSource says where a sign-in comes from, by its source name only.
func describeSource(source string) string {
	switch source {
	case signin.SourceEnv:
		return "env (a key or token in the worker's environment)"
	case signin.SourceSetupToken:
		return "setup_token (stored with `ro-worker sign-in claude-code`)"
	case signin.SourceCopy:
		return "copy (of the worker user's own sign-in, which cannot refresh: a run must end before it expires)"
	}
	return source
}

// openEnvFile reads the env file: a regular file of this user's, through
// any symlink. target is the file itself, which a write replaces.
func openEnvFile(path string) (target string, fi fs.FileInfo, data []byte, err error) {
	const asWorker = "run it as the worker's user (from root, for an install as ro-agent: `su - ro-agent -c 'ro-worker runs status'`), or pass --env-file with the EnvironmentFile of the worker's service"
	target, err = filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, nil, fmt.Errorf("no worker env file at %s: %s", path, asWorker)
	}
	if err != nil {
		return "", nil, nil, err
	}
	if fi, err = os.Stat(target); err != nil {
		return "", nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		return "", nil, nil, fmt.Errorf("the worker env file %s is not a regular file", path)
	}
	if !ownedByMe(fi) {
		return "", nil, nil, fmt.Errorf("the worker env file %s belongs to another user: %s", path, asWorker)
	}
	if fi.Size() > maxEnvFile {
		return "", nil, nil, fmt.Errorf("the worker env file %s is over %d bytes", path, maxEnvFile)
	}
	if data, err = os.ReadFile(target); err != nil {
		return "", nil, nil, err
	}
	return target, fi, data, nil
}

func readEnvValues(path string) (map[string]string, error) {
	_, _, data, err := openEnvFile(path)
	if err != nil {
		return nil, err
	}
	return envValues(data), nil
}

// envAssignment is the variable a line of an env file sets, and its value
// as systemd's EnvironmentFile and sh read it: blank lines and comments
// set nothing, "export " is allowed, and quotes around the value are
// taken off.
func envAssignment(line string) (key, value string, ok bool) {
	line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if line == "" || line[0] == '#' || line[0] == ';' {
		return "", "", false
	}
	if rest, found := strings.CutPrefix(line, "export"); found && rest != "" && (rest[0] == ' ' || rest[0] == '\t') {
		line = strings.TrimSpace(rest)
	}
	key, value, ok = strings.Cut(line, "=")
	key, value = strings.TrimSpace(key), strings.TrimSpace(value)
	if !ok || key == "" {
		return "", "", false
	}
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		value = value[1 : len(value)-1]
	}
	return key, value, true
}

// envValues is what the env file sets; a later line wins.
func envValues(data []byte) map[string]string {
	vals := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := envAssignment(line); ok {
			vals[k] = v
		}
	}
	return vals
}

// setEnvLine sets key to value in an env file's data: each line that
// assigns key becomes key=value, and every other line is kept as it is;
// with no such line, key=value is appended.
func setEnvLine(data []byte, key, value string) []byte {
	lines := strings.SplitAfter(string(data), "\n")
	var b strings.Builder
	found := false
	for _, line := range lines {
		if k, _, ok := envAssignment(line); ok && k == key {
			found = true
			b.WriteString(key + "=" + value)
			switch {
			case strings.HasSuffix(line, "\r\n"):
				b.WriteString("\r\n")
			case strings.HasSuffix(line, "\n"):
				b.WriteString("\n")
			}
			continue
		}
		b.WriteString(line)
	}
	if !found {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteString("\n")
		}
		b.WriteString(key + "=" + value + "\n")
	}
	return []byte(b.String())
}

// writeFileAtomic replaces path with data, mode perm: written to a new file
// next to it, then renamed over it, so a reader sees the old file or the
// new one, never part of either.
func writeFileAtomic(path string, data []byte, perm fs.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if err = tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err = io.Copy(tmp, bytes.NewReader(data)); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// restartWorkerService restarts the ro-worker user service install.sh
// sets up, if it is running: one stopped on purpose stays stopped.
func restartWorkerService() (bool, error) {
	if runtime.GOOS != "linux" {
		return false, nil
	}
	systemctl, err := exec.LookPath("systemctl")
	if err != nil {
		return false, nil
	}
	// The worker stops its runs before it exits, which may take a while.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if exec.CommandContext(ctx, systemctl, "--user", "is-active", "--quiet", "ro-worker.service").Run() != nil {
		return false, nil
	}
	if out, err := exec.CommandContext(ctx, systemctl, "--user", "restart", "ro-worker.service").CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return false, fmt.Errorf("systemctl --user restart ro-worker: %s", msg)
	}
	return true, nil
}

// checkRunUser is the worker's own run-user self-check (D-049), as this
// user runs it now.
func checkRunUser(runsDir string) error {
	if runtime.GOOS != "linux" {
		return errors.New("the run user is for Linux; on this machine supervised runs use the host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return runuser.Check(ctx, runuser.System(), runsDir, runsSudo)
}
