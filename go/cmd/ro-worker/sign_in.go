package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/daemon"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/signin"
)

// ownedByMe reports whether a file is this user's own; a test changes it.
var ownedByMe = signin.OwnedByCurrentUser

const signInUsage = "usage: ro-worker sign-in claude-code [--remove] [--state-dir DIR]  (reads the token from standard input)"

// signIn stores the token `claude setup-token` printed for supervised
// Claude Code runs (D-077), in the worker's state directory, or with
// --remove deletes it. The token is read from standard input, without
// echo when that is a terminal, and never printed. The running worker
// reads it at each dispatch, so it needs no restart.
func signIn(args []string, stdin *os.File, out io.Writer) error {
	return signInWith(args, stdin, term.IsTerminal(int(stdin.Fd())), out, func() ([]string, error) {
		cfg, err := daemon.LoadConfig(config.FromOS())
		if err != nil {
			return nil, err
		}
		dirs := []string{cfg.StateDir}
		// Not set here, the daemon's default is the OS's config folder,
		// but install.sh points the worker at ~/.config on every OS through
		// worker.env, which an interactive shell does not read: on macOS
		// that is not ~/Library/Application Support.
		if os.Getenv("RO_WORKER_STATE_DIR") == "" {
			if d, ok := installStateDir(); ok && d != cfg.StateDir {
				dirs = append(dirs, d)
			}
		}
		return dirs, nil
	})
}

// installDir is the folder scripts/install.sh keeps the worker's files in
// on every OS: ${XDG_CONFIG_HOME:-$HOME/.config}/remote-orchestrator.
func installDir() (string, bool) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "remote-orchestrator"), true
}

// installStateDir is the worker's state directory as scripts/install.sh
// writes it into worker.env: installDir's worker.
func installStateDir() (string, bool) {
	d, ok := installDir()
	return filepath.Join(d, "worker"), ok
}

// installEnvFile is the env file scripts/install.sh writes and the worker's
// service reads (its EnvironmentFile): installDir's worker.env.
func installEnvFile() (string, bool) {
	d, ok := installDir()
	return filepath.Join(d, "worker.env"), ok
}

// signInWith is signIn with where the token comes from, whether that is
// a terminal, and where the worker's state directory may be: the first
// that is the worker's is used.
func signInWith(args []string, in io.Reader, terminal bool, out io.Writer, stateDirs func() ([]string, error)) error {
	if len(args) == 0 || args[0] != signin.ClaudeCode {
		return errors.New(signInUsage)
	}
	fl := flag.NewFlagSet("sign-in", flag.ContinueOnError)
	fl.SetOutput(io.Discard)
	remove := fl.Bool("remove", false, "delete the stored token")
	dirFlag := fl.String("state-dir", "", "the worker's state directory (RO_WORKER_STATE_DIR)")
	if err := fl.Parse(args[1:]); err != nil || fl.NArg() > 0 {
		return errors.New(signInUsage)
	}
	dir := *dirFlag
	if dir != "" {
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("the state directory %q must be an absolute path", dir)
		}
		if err := checkWorkerState(dir); err != nil {
			return err
		}
	} else {
		dirs, err := stateDirs()
		if err != nil {
			return err
		}
		if dir, err = findWorkerState(dirs); err != nil {
			return err
		}
	}
	if *remove {
		removed, err := signin.RemoveSetupToken(dir)
		if err != nil {
			return err
		}
		if removed {
			fmt.Fprintln(out, "Removed the Claude Code token: supervised runs fall back to the worker's own sign-in.")
		} else {
			fmt.Fprintln(out, "No Claude Code token was stored.")
		}
		return nil
	}
	token, err := readToken(in, terminal, out)
	if err != nil {
		return err
	}
	if err := signin.StoreSetupToken(dir, token); err != nil {
		return err
	}
	fmt.Fprintf(out, "Stored. Supervised Claude Code runs on this worker sign in with it (%s, readable by you only).\n", signin.SetupTokenPath(dir))
	return nil
}

// asWorkerUser says how to run the command where the worker reads its
// token. install.sh's worker user is ro-agent unless RO_AGENT_USER named
// another.
const asWorkerUser = "run it as the worker's user, where `ro-worker join` stored its credential (from root, for an install as ro-agent: `su - ro-agent -c 'ro-worker sign-in claude-code'`)"

// findWorkerState returns the one of dirs that is this worker's state
// directory. If two are, it refuses and asks for --state-dir; if none is,
// it says why for the one that holds a credential (another user's), or
// else lists where it looked.
func findWorkerState(dirs []string) (string, error) {
	var first error
	var found []string
	for _, d := range dirs {
		if !filepath.IsAbs(d) {
			continue
		}
		err := checkWorkerState(d)
		if err == nil {
			found = append(found, d)
			continue
		}
		if errors.Is(err, errOtherUser) {
			return "", err
		}
		if first == nil {
			first = err
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
	default:
		// Two joined workers' folders: only the owner knows which one the
		// running worker reads (its worker.env says).
		return "", fmt.Errorf("more than one worker state directory holds a %s (%s): pass --state-dir with the RO_WORKER_STATE_DIR in the running worker's worker.env", identity.CredentialFileName, strings.Join(found, " and "))
	}
	if len(dirs) <= 1 && first != nil {
		return "", first
	}
	return "", fmt.Errorf("no worker state directory with a %s from `ro-worker join` in %s; %s, or pass --state-dir with the RO_WORKER_STATE_DIR in the worker's worker.env", identity.CredentialFileName, strings.Join(dirs, " or "), asWorkerUser)
}

// errOtherUser marks a state directory that is another user's.
var errOtherUser = errors.New("belongs to another user")

// checkWorkerState refuses a state directory the worker would not read
// the token from: one without the worker's credential (written by
// `ro-worker join`), such as the default of another user run as, or one
// that is not this user's own. A token stored there would never be used,
// and a folder made in it as root would block the worker's user later.
func checkWorkerState(dir string) error {
	cred := filepath.Join(dir, identity.CredentialFileName)
	di, err := os.Stat(dir)
	ci, cerr := os.Lstat(cred)
	if err != nil || cerr != nil || !di.IsDir() || !ci.Mode().IsRegular() {
		return fmt.Errorf("%s is not this worker's state directory: it holds no %s from `ro-worker join`; %s, or pass --state-dir with the RO_WORKER_STATE_DIR in the worker's worker.env", dir, identity.CredentialFileName, asWorkerUser)
	}
	if !ownedByMe(di) || !ownedByMe(ci) {
		return fmt.Errorf("the worker's state directory %s %w, not the one running this; %s", dir, errOtherUser, asWorkerUser)
	}
	return nil
}

// readToken reads the token: one line, without echo, from a terminal; else
// everything piped in, up to a bound.
func readToken(in io.Reader, terminal bool, out io.Writer) (string, error) {
	if terminal {
		if f, ok := in.(*os.File); ok {
			_, _ = fmt.Fprint(out, "Paste the token `claude setup-token` printed, then press Enter: ")
			b, err := term.ReadPassword(int(f.Fd()))
			fmt.Fprintln(out)
			if err != nil {
				return "", fmt.Errorf("read the token: %w", err)
			}
			return string(b), nil
		}
	}
	b, err := io.ReadAll(io.LimitReader(in, 64<<10))
	if err != nil {
		return "", fmt.Errorf("read the token: %w", err)
	}
	return string(b), nil
}
