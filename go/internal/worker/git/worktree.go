package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// BranchPrefix starts every branch the worker creates for an execution.
const BranchPrefix = "ro/"

// BranchName is the branch an execution works on. It is derived from the
// execution id, not the run id, so a retry (a new execution) gets a new
// branch and never reuses an earlier attempt's.
func BranchName(executionID string) string {
	return BranchPrefix + executionID
}

// Worktree is a prepared execution workspace.
type Worktree struct {
	Dir        string // absolute path of the worktree
	Branch     string
	BaseCommit string // the commit the base ref resolved to
}

// ErrNotRepository means the path is not a git working tree.
var ErrNotRepository = errors.New("not a git repository")

// CheckRepository reports whether repo looks like a git working tree without
// starting any process: it must be an absolute directory with a .git entry.
func CheckRepository(repo string) error {
	if !filepath.IsAbs(repo) {
		return fmt.Errorf("repository path %q is not absolute", repo)
	}
	fi, err := os.Stat(repo)
	if err != nil {
		return fmt.Errorf("repository %q: %w", repo, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("repository %q is not a directory", repo)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		return fmt.Errorf("%w: %s", ErrNotRepository, repo)
	}
	return nil
}

// AddWorktree creates dir as a new worktree of repo, on a new branch at the
// commit base resolves to. If dir already is a worktree on that branch (the
// worker died after creating it), it is reused as it is: partial work
// survives. An existing branch with no worktree at dir is an error; it is
// never reset or moved.
//
// The repository's hooks are not run: the worker creates the worktree, and a
// post-checkout hook would run as the worker.
func AddWorktree(ctx context.Context, repo, dir, branch, base string) (Worktree, error) {
	if err := CheckRepository(repo); err != nil {
		return Worktree{}, err
	}
	if !filepath.IsAbs(dir) {
		return Worktree{}, fmt.Errorf("worktree path %q is not absolute", dir)
	}
	if strings.HasPrefix(base, "-") || base == "" {
		return Worktree{}, fmt.Errorf("invalid base ref %q", base)
	}
	if wt, ok, err := existing(ctx, dir, branch); err != nil || ok {
		return wt, err
	}
	commit, err := resolve(ctx, repo, base)
	if err != nil {
		return Worktree{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return Worktree{}, err
	}
	if _, err := run(ctx, repo, "worktree", "add", "--quiet", "--no-track", "-b", branch, dir, commit); err != nil {
		return Worktree{}, fmt.Errorf("add worktree: %w", err)
	}
	return Worktree{Dir: dir, Branch: branch, BaseCommit: commit}, nil
}

// resolve returns the commit base resolves to in repo.
func resolve(ctx context.Context, repo, base string) (string, error) {
	if strings.HasPrefix(base, "-") || base == "" {
		return "", fmt.Errorf("invalid base ref %q", base)
	}
	commit, err := run(ctx, repo, "rev-parse", "--verify", "--quiet", "--end-of-options", base+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("resolve base ref %q: %w", base, err)
	}
	return commit, nil
}

// existing returns the worktree at dir if it is already on branch.
func existing(ctx context.Context, dir, branch string) (Worktree, bool, error) {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return Worktree{}, false, nil
	} else if err != nil {
		return Worktree{}, false, err
	}
	head, err := run(ctx, dir, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || head != "refs/heads/"+branch {
		return Worktree{}, false, fmt.Errorf("%s exists and is not a worktree on %s", dir, branch)
	}
	// The oldest entry of the branch's reflog is the commit it was created
	// at. Without a reflog the base is unknown and left empty.
	base := ""
	if log, err := run(ctx, dir, "reflog", "show", "--format=%H", "refs/heads/"+branch); err == nil && log != "" {
		lines := strings.Split(log, "\n")
		base = lines[len(lines)-1]
	}
	return Worktree{Dir: dir, Branch: branch, BaseCommit: base}, true, nil
}

// run runs git in dir and returns its trimmed stdout. Hooks are disabled and
// git never prompts.
func run(ctx context.Context, dir string, args ...string) (string, error) {
	full := append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return "", err
		}
		return "", fmt.Errorf("%w: %s", err, msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// TreeHas resolves base to a commit and returns it with which of paths,
// each from the repository's root, that commit holds (a file, a directory
// or a link), in the order git lists them. Nothing is checked out and no
// hook runs.
func TreeHas(ctx context.Context, repo, base string, paths []string) (commit string, found []string, err error) {
	if err := CheckRepository(repo); err != nil {
		return "", nil, err
	}
	if commit, err = resolve(ctx, repo, base); err != nil {
		return "", nil, err
	}
	if len(paths) == 0 {
		return commit, nil, nil
	}
	args := append([]string{"ls-tree", "--name-only", "--full-tree", commit, "--"}, paths...)
	out, err := run(ctx, repo, args...)
	if err != nil {
		return "", nil, fmt.Errorf("list %s: %w", base, err)
	}
	if out == "" {
		return commit, nil, nil
	}
	return commit, strings.Split(out, "\n"), nil
}
