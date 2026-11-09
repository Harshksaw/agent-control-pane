package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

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
	return signInWith(args, stdin, term.IsTerminal(int(stdin.Fd())), out, func() (string, error) {
		cfg, err := daemon.LoadConfig(config.FromOS())
		return cfg.StateDir, err
	})
}

// signInWith is signIn with where the token comes from, whether that is
// a terminal, and the worker's state directory as the daemon resolves it.
func signInWith(args []string, in io.Reader, terminal bool, out io.Writer, stateDir func() (string, error)) error {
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
	if dir == "" {
		d, err := stateDir()
		if err != nil {
			return err
		}
		dir = d
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("the state directory %q must be an absolute path", dir)
	}
	if err := checkWorkerState(dir); err != nil {
		return err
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
		return fmt.Errorf("%s is not this worker's state directory: it holds no %s from `ro-worker join`; %s", dir, identity.CredentialFileName, asWorkerUser)
	}
	if !ownedByMe(di) || !ownedByMe(ci) {
		return fmt.Errorf("the worker's state directory %s belongs to another user, not the one running this; %s", dir, asWorkerUser)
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
