package agents

import (
	"os"
	"path/filepath"
)

// Shell is the adapter name of a plain shell (D-075): a
// terminal session that runs the machine user's login shell and no agent. It
// is on unless the worker sets RO_SHELL=off, and is reported by the worker
// itself, so it is never part of Installed.
const Shell = "shell"

// shell runs the login shell of the user the worker runs as. It is started
// as a login shell so profile files set PATH as they do over ssh. Any
// privilege beyond that user's is the machine's: `sudo` asks its own
// password in the terminal, or does not ask where sudoers says so. Nothing
// here stores, forwards or caches it.
type shell struct{}

func (shell) Name() string { return Shell }

func (shell) AgentCommand() (string, []string) {
	return shellProgram(os.Getenv("SHELL")), []string{"-l"}
}

// shellProgram is the absolute path in $SHELL when it names a program, else
// bash, else sh, which every machine the worker supports has.
func shellProgram(env string) string {
	if filepath.IsAbs(env) {
		if st, err := os.Stat(env); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return env
		}
	}
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	return "/bin/sh"
}
