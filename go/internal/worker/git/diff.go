package git

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Diffs (plan task A10, design §10). An execution's diff is its branch
// against its base commit, always computed in the worker's own repository
// (the source repository, which also holds a host execution's worktree):
// never in a run user's clone, whose config and attributes are the
// agent's (credential boundary S8). Both commits are fixed before git
// runs, so the diff of the same two commits is the same bytes every time,
// and its SHA-256, recorded in the end report, tells whether the branch
// moved since.
//
// Git runs hardened (hardened): no system or global config, no attributes
// but the empty tree's (so no diff, textconv or filter driver, and no
// binary or eol attribute of anyone's), no fsmonitor, no hooks, no pager,
// no external diff, the C locale, and every option that shapes the
// output given on the command line rather than taken from the repository's
// config, so the bytes do not depend on who configured what.
//
// What a diff holds: what the branch's commits hold. Untracked and
// uncommitted work counts only once it is committed, which the executor
// does at the end of an execution (Snapshot, and the run user's own commit
// in its clone). Files the branch's .gitignore ignores never count.

// ErrNoBranch means the branch or the base commit is not in the repository.
var ErrNoBranch = errors.New("the branch or its base is not in the repository")

// diffArgs fix every option that shapes the canonical diff's bytes. A
// binary file is marked ("Binary files a/x and b/y differ"), never sent
// (no --binary). Index lines carry full object names (--full-index), whose
// abbreviation would otherwise grow with the repository.
var diffArgs = []string{
	"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--full-index",
	"--find-renames=50%", "-l1000", "--diff-algorithm=myers", "--indent-heuristic",
	"-U3", "--inter-hunk-context=0", "--src-prefix=a/", "--dst-prefix=b/", "--no-relative",
	"--ignore-submodules=none", "--submodule=short", "-O/dev/null",
}

// hardenedConfig overrides the repository config that could run a command
// or change the output.
var hardenedConfig = []string{
	"core.fsmonitor=false", "core.hooksPath=/dev/null", "core.attributesFile=/dev/null",
	"core.excludesFile=/dev/null", "core.pager=cat", "core.quotePath=true", "core.autocrlf=false",
	"core.safecrlf=false", "core.bigFileThreshold=512m", "core.untrackedCache=false",
	"diff.external=", "diff.renames=true", "diff.mnemonicPrefix=false", "diff.noprefix=false",
	"diff.suppressBlankEmpty=false", "diff.ignoreSubmodules=none", "diff.relative=false",
	"color.ui=false", "commit.gpgSign=false", "submodule.recurse=false", "protocol.allow=never",
}

// hardened returns git run in dir with hardenedConfig and the empty tree as
// its only attributes, in an environment without the caller's GIT_
// variables.
func hardened(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	empty, err := emptyTree(ctx, dir)
	if err != nil {
		return nil, err
	}
	full := []string{"--no-pager", "--attr-source=" + empty, "-C", dir}
	for _, c := range hardenedConfig {
		full = append(full, "-c", c)
	}
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Env = hardenedEnv()
	return cmd, nil
}

// hardenedEnv is the worker's environment without GIT_ variables (a
// GIT_DIR, GIT_EXTERNAL_DIFF or GIT_DIFF_OPTS would change what runs or
// what comes out), with no system or global config, no system attributes,
// no prompt, no pager and the C locale.
func hardenedEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") || k == "PAGER" || k == "LC_ALL" || k == "LANG" || k == "LANGUAGE" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "PAGER=cat", "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0")
}

// emptyTree is the empty tree's object name in the repository at dir (it
// differs between SHA-1 and SHA-256 repositories). Git knows the object
// without storing it.
func emptyTree(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "hash-object", "-t", "tree", "--stdin")
	cmd.Env = hardenedEnv()
	cmd.Stdin = strings.NewReader("")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", gitError("find the empty tree", err, &stderr)
	}
	return strings.TrimSpace(out.String()), nil
}

func gitError(what string, err error, stderr *bytes.Buffer) error {
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return fmt.Errorf("%s: %w: %s", what, err, msg)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// runHardened runs hardened git and returns its stdout, trimmed.
func runHardened(ctx context.Context, dir string, args ...string) (string, error) {
	cmd, err := hardened(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", gitError("git "+args[0], err, &stderr)
	}
	return strings.TrimSpace(out.String()), nil
}

// DiffSummary describes a canonical diff.
type DiffSummary struct {
	BaseCommit   string
	HeadCommit   string
	FilesChanged int
	LinesAdded   int64
	LinesDeleted int64
	// Bytes and SHA256 (lowercase hex) are those of the whole canonical
	// diff.
	Bytes  int64
	SHA256 string
}

// Head returns the commit branch points at in repo, or ErrNoBranch.
func Head(ctx context.Context, repo, branch string) (string, error) {
	return commitOf(ctx, repo, "refs/heads/"+branch)
}

func commitOf(ctx context.Context, repo, rev string) (string, error) {
	if err := CheckRepository(repo); err != nil {
		return "", err
	}
	if strings.HasPrefix(rev, "-") || rev == "" {
		return "", fmt.Errorf("invalid revision %q", rev)
	}
	c, err := runHardened(ctx, repo, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		// rev-parse --verify --quiet exits 1 without a word when there is no
		// such commit.
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", fmt.Errorf("%w: %s", ErrNoBranch, rev)
		}
		return "", err
	}
	return c, nil
}

// Diff writes the canonical diff of head against base, two commits in
// repo, to w and returns its summary. head and base are checked to be
// commits first: a missing one is ErrNoBranch. An error from w ends it.
func Diff(ctx context.Context, repo, base, head string, w io.Writer) (DiffSummary, error) {
	var s DiffSummary
	var err error
	if s.BaseCommit, err = commitOf(ctx, repo, base); err != nil {
		return DiffSummary{}, err
	}
	if s.HeadCommit, err = commitOf(ctx, repo, head); err != nil {
		return DiffSummary{}, err
	}
	if s.FilesChanged, s.LinesAdded, s.LinesDeleted, err = numstat(ctx, repo, s.BaseCommit, s.HeadCommit); err != nil {
		return DiffSummary{}, err
	}
	cmd, err := hardened(ctx, repo, append(slicesClone(diffArgs), s.BaseCommit, s.HeadCommit, "--")...)
	if err != nil {
		return DiffSummary{}, err
	}
	sum := sha256.New()
	counted := &counter{}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.MultiWriter(sum, counted, w), &stderr
	if err := cmd.Run(); err != nil {
		return DiffSummary{}, gitError("git diff", err, &stderr)
	}
	s.Bytes, s.SHA256 = counted.n, hex.EncodeToString(sum.Sum(nil))
	return s, nil
}

// Summarize is Diff without the bytes: the summary of branch against base.
func Summarize(ctx context.Context, repo, base, branch string) (DiffSummary, error) {
	return Diff(ctx, repo, base, "refs/heads/"+branch, io.Discard)
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

// numstat counts the files the canonical diff changes and its lines added
// and deleted, from git's --numstat -z: a binary file counts as a file
// with no lines, a rename as one file.
func numstat(ctx context.Context, repo, base, head string) (files int, added, deleted int64, err error) {
	// -U and --inter-hunk-context would add the patch itself.
	var args []string
	for _, a := range diffArgs {
		if !strings.HasPrefix(a, "-U") && !strings.HasPrefix(a, "--inter-hunk-context") {
			args = append(args, a)
		}
	}
	cmd, err := hardened(ctx, repo, append(args, "--numstat", "-z", base, head, "--")...)
	if err != nil {
		return 0, 0, 0, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, 0, 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, 0, 0, err
	}
	r := bufio.NewReader(out)
	var perr error
	for perr == nil {
		var rec string
		rec, perr = r.ReadString(0)
		if perr != nil {
			if errors.Is(perr, io.EOF) && rec == "" {
				perr = nil
				break
			}
			break
		}
		// "added\tdeleted\tpath\0", or for a rename "added\tdeleted\t\0src\0dst\0".
		a, rest, ok1 := strings.Cut(strings.TrimSuffix(rec, "\x00"), "\t")
		d, path, ok2 := strings.Cut(rest, "\t")
		if !ok1 || !ok2 {
			perr = fmt.Errorf("unexpected numstat record %q", rec)
			break
		}
		if path == "" {
			for range 2 {
				if _, perr = r.ReadString(0); perr != nil {
					perr = fmt.Errorf("a rename's paths: %w", perr)
					break
				}
			}
			if perr != nil {
				break
			}
		}
		files++
		if a != "-" {
			n, err := strconv.ParseInt(a, 10, 64)
			if err != nil {
				perr = err
				break
			}
			added += n
		}
		if d != "-" {
			n, err := strconv.ParseInt(d, 10, 64)
			if err != nil {
				perr = err
				break
			}
			deleted += n
		}
	}
	if perr != nil {
		_, _ = io.Copy(io.Discard, out)
	}
	if err := cmd.Wait(); err != nil {
		return 0, 0, 0, gitError("git diff --numstat", err, &stderr)
	}
	if perr != nil {
		return 0, 0, 0, perr
	}
	return files, added, deleted, nil
}

// SnapshotIdentity is the author and committer of a snapshot commit.
const (
	SnapshotName  = "Remote Orchestrator"
	SnapshotEmail = "ro-worker@localhost.invalid"
)

// SnapshotMessage is a snapshot commit's message.
func SnapshotMessage(executionID string) string {
	return "ro: work left uncommitted at the end of " + executionID
}

// SnapshotArgs are the git arguments, after "-C <dir>", of the three steps
// of a snapshot: stage everything (untracked files included, ignored ones
// not), say whether anything is staged (exit status 1: yes), and commit
// it. The run user runs them in its own clone; Snapshot runs them in a
// host execution's worktree.
func SnapshotArgs(executionID string) (add, staged, commit []string) {
	var cfg []string
	for _, c := range append(slicesClone(hardenedConfig), "user.name="+SnapshotName, "user.email="+SnapshotEmail, "user.useConfigOnly=false") {
		cfg = append(cfg, "-c", c)
	}
	add = append(slicesClone(cfg), "add", "--all", "--", ":/")
	staged = append(slicesClone(cfg), "diff", "--cached", "--quiet", "--no-ext-diff", "--no-textconv")
	commit = append(slicesClone(cfg), "commit", "--quiet", "--no-verify", "--no-gpg-sign", "--allow-empty-message",
		"-m", SnapshotMessage(executionID))
	return add, staged, commit
}

// Snapshot commits what the worktree at dir holds beyond its HEAD, which
// must be branch, onto branch: untracked files included, ignored ones not.
// Git runs hardened, and with the empty tree's attributes, so no filter
// runs and every file is committed as its bytes. It reports whether it
// committed anything; a worktree on another branch, or detached, is left
// alone (false, nil), so a snapshot never lands on someone else's branch.
func Snapshot(ctx context.Context, dir, branch, executionID string) (bool, error) {
	head, err := runHardened(ctx, dir, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || head != "refs/heads/"+branch {
		return false, nil
	}
	add, staged, commit := SnapshotArgs(executionID)
	if _, err := runPlain(ctx, dir, add...); err != nil {
		return false, err
	}
	_, err = runPlain(ctx, dir, staged...)
	var ee *exec.ExitError
	switch {
	case err == nil:
		return false, nil // nothing staged
	case !errors.As(err, &ee) || ee.ExitCode() != 1:
		return false, err
	}
	if _, err := runPlain(ctx, dir, commit...); err != nil {
		return false, err
	}
	return true, nil
}

// runPlain runs hardened git in dir with args that carry their own -c
// options (SnapshotArgs).
func runPlain(ctx context.Context, dir string, args ...string) (string, error) {
	empty, err := emptyTree(ctx, dir)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "--attr-source=" + empty, "-C", dir}, args...)...)
	cmd.Env = hardenedEnv()
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", gitError("git snapshot", err, &stderr)
	}
	return strings.TrimSpace(out.String()), nil
}
