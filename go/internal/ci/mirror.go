package ci

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Mirror is ro-ci's bare mirror of the repository. ro-ci-check clones a
// commit from it locally, so the user that runs the commit's code needs no
// credentials; the mirror is group-readable for that user.
type Mirror struct {
	Dir       string // e.g. /var/lib/ro-ci/repo.git
	URL       string // https://github.com/owner/name.git
	TokenFile string // read by git's credential helper, never put in an argument
}

// Fetch creates the mirror, or brings every ref up to date, pull requests'
// included (a mirror fetches refs/pull/*).
func (m Mirror) Fetch(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(m.Dir, "HEAD")); errors.Is(err, os.ErrNotExist) {
		return m.git(ctx, "", "clone", "--quiet", "--mirror", "--config", "core.sharedRepository=group", m.URL, m.Dir)
	} else if err != nil {
		return err
	}
	return m.git(ctx, m.Dir, "fetch", "--quiet", "--prune", "origin")
}

func (m Mirror) git(ctx context.Context, dir string, args ...string) error {
	out, err := m.command(ctx, dir, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// command is git with the token's credential helper. The helper prints the
// token from its file only when git asks for it ("get"); its path is all
// that appears in the process list.
func (m Mirror) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	helper := fmt.Sprintf(`!f() { test "$1" = get || exit 0; echo username=x-access-token; printf password=; cat %q; }; f`, m.TokenFile)
	full := append([]string{"-c", "credential.helper=", "-c", "credential.helper=" + helper}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd
}
