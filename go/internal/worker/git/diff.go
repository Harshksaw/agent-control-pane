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
	"path/filepath"
	"strconv"
	"strings"
)

// Diffs (plan task A10, design §10). An execution's diff is its branch
// against its base commit, always computed in the worker's own repository
// (the source repository, which also holds a host execution's worktree):
// never in a run user's clone, whose config and attributes are the
// agent's (credential boundary S8). Both commits are fixed before git
// runs, so with the same git the same two commits give the same bytes,
// and their SHA-256, recorded in the end report, tells whether the branch
// moved since. Another git version may write other bytes (a changed
// rename heuristic, say): after a git upgrade a diff can show as changed.
//
// Git runs hardened (hardened):
//
//   - an environment built from an allowlist (hardenedEnv), never the
//     worker's: no GIT_ variable, credential or agent socket reaches it;
//   - no system or global config, and -c overrides for every key of the
//     repository's own config that could run a command (fsmonitor, hooks,
//     pager, external diff) or shape the output;
//   - the empty tree as the attribute source (--attr-source), so the
//     working tree's .gitattributes and core.attributesFile count for
//     nothing. $GIT_DIR/info/attributes is read by git whatever the
//     source, so a repository whose info/attributes holds anything is
//     refused (ErrRepoAttributes) rather than diffed under it;
//   - no replace refs (--no-replace-objects, GIT_NO_REPLACE_OBJECTS), so
//     refs/replace/ cannot make a commit show other content;
//   - files over 1 MiB shown as binary (core.bigFileThreshold), and on
//     Linux an address-space limit on the diff (limitMemory), so one large
//     file cannot make git take gigabytes;
//   - every option that shapes the output on the command line.
//
// What a diff holds: what the branch's commits hold. Work the agent did
// not commit does not come back; the agent is told so in its prompt.

// ErrNoBranch means the branch or the base commit is not in the repository.
var ErrNoBranch = errors.New("the branch or its base is not in the repository")

// ErrRepoAttributes means the repository's info/attributes is not empty:
// git reads it whatever the attribute source, and it could change the diff
// (a binary or -diff attribute, a driver's binary setting).
var ErrRepoAttributes = errors.New("the repository's info/attributes is not empty, so its diff would depend on it; empty it to see diffs")

// BigFileThreshold is the size over which a file shows as binary in a
// diff: git's whole-file diff of a large blob takes many times its size in
// memory.
const BigFileThreshold = 1 << 20

// memoryLimit bounds the address space of the git that writes a diff, on
// Linux. A variable for tests.
var memoryLimit uint64 = 2 << 30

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
	"core.safecrlf=false", "core.bigFileThreshold=" + strconv.Itoa(BigFileThreshold), "core.untrackedCache=false",
	"core.packedGitLimit=256m", "core.packedGitWindowSize=32m", "core.deltaBaseCacheLimit=64m",
	"diff.external=", "diff.renames=true", "diff.mnemonicPrefix=false", "diff.noprefix=false",
	"diff.suppressBlankEmpty=false", "diff.ignoreSubmodules=none", "diff.relative=false",
	"color.ui=false", "submodule.recurse=false", "protocol.allow=never",
}

// envAllowed are the worker's variables git gets, if set; everything else
// is fixed by hardenedEnv.
var envAllowed = []string{"PATH", "HOME", "TMPDIR"}

// hardenedEnv is git's whole environment: PATH (to find git's helpers),
// HOME and TMPDIR from the worker, and fixed values for the rest: no
// system or global config, no system attributes, no replace refs, no
// prompt, no pager, no optional locks, the C locale.
func hardenedEnv() []string {
	var env []string
	for _, k := range envAllowed {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1",
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "PAGER=cat", "LC_ALL=C",
		"GIT_OPTIONAL_LOCKS=0")
}

// hardened returns git run in dir with hardenedConfig, no replace refs and
// the empty tree as its attribute source, in hardenedEnv.
func hardened(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	empty, err := emptyTree(ctx, dir)
	if err != nil {
		return nil, err
	}
	full := []string{"--no-pager", "--no-replace-objects", "--attr-source=" + empty, "-C", dir}
	for _, c := range hardenedConfig {
		full = append(full, "-c", c)
	}
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Env = hardenedEnv()
	return cmd, nil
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

// checkAttributes refuses a repository whose info/attributes, in its git
// directory or its common one, holds anything but blank lines and
// comments.
func checkAttributes(ctx context.Context, repo string) error {
	out, err := runHardened(ctx, repo, "rev-parse", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return err
	}
	// --git-common-dir may be relative to repo.
	dirs := strings.Split(out, "\n")
	for i, d := range dirs {
		if !filepath.IsAbs(d) {
			dirs[i] = filepath.Join(repo, d)
		}
	}
	for _, d := range dirs {
		b, err := os.ReadFile(filepath.Join(d, "info", "attributes"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read info/attributes: %w", err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "#") {
				return ErrRepoAttributes
			}
		}
	}
	return nil
}

// Diff writes the canonical diff of head against base, two commits in
// repo, to w and returns its summary, counted from the same output in one
// git run. head and base are checked to be commits first: a missing one is
// ErrNoBranch. An error from w ends it.
func Diff(ctx context.Context, repo, base, head string, w io.Writer) (DiffSummary, error) {
	var s DiffSummary
	var err error
	if s.BaseCommit, err = commitOf(ctx, repo, base); err != nil {
		return DiffSummary{}, err
	}
	if s.HeadCommit, err = commitOf(ctx, repo, head); err != nil {
		return DiffSummary{}, err
	}
	if err := checkAttributes(ctx, repo); err != nil {
		return DiffSummary{}, err
	}
	cmd, err := hardened(ctx, repo, append(slicesClone(diffArgs), s.BaseCommit, s.HeadCommit, "--")...)
	if err != nil {
		return DiffSummary{}, err
	}
	sum := sha256.New()
	counts := &patchCounter{}
	var stderr bytes.Buffer
	out, err := cmd.StdoutPipe()
	if err != nil {
		return DiffSummary{}, err
	}
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return DiffSummary{}, err
	}
	limitMemory(cmd.Process.Pid, memoryLimit)
	_, cerr := io.Copy(io.MultiWriter(sum, counts, w), bufio.NewReaderSize(out, 64<<10))
	if cerr != nil {
		_, _ = io.Copy(io.Discard, out)
	}
	if err := cmd.Wait(); err != nil {
		return DiffSummary{}, gitError("git diff", err, &stderr)
	}
	if cerr != nil {
		return DiffSummary{}, cerr
	}
	s.FilesChanged, s.LinesAdded, s.LinesDeleted = counts.files, counts.added, counts.deleted
	s.Bytes, s.SHA256 = counts.bytes, hex.EncodeToString(sum.Sum(nil))
	return s, nil
}

// Summarize is Diff without the bytes: the summary of branch against base.
func Summarize(ctx context.Context, repo, base, branch string) (DiffSummary, error) {
	return Diff(ctx, repo, base, "refs/heads/"+branch, io.Discard)
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

// patchCounter counts a canonical diff as it streams: its bytes, its files
// (each "diff --git " header) and the lines its hunks add and delete, as
// git's --numstat does. Inside a hunk it counts down the lengths its
// header gives, so a content line that looks like a header ("+++ x",
// "+diff --git ...") is never taken for one. It keeps only the start of
// each line, so a long line costs nothing.
type patchCounter struct {
	bytes            int64
	files            int
	added, deleted   int64
	oldLeft, newLeft int64
	line             []byte // the start of the current line
}

const counterPrefix = 128

func (c *patchCounter) Write(p []byte) (int, error) {
	n := len(p)
	c.bytes += int64(n)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		if room := counterPrefix - len(c.line); room > 0 {
			c.line = append(c.line, chunk[:min(room, len(chunk))]...)
		}
		if i < 0 {
			break
		}
		c.endLine()
		p = p[i+1:]
	}
	return n, nil
}

func (c *patchCounter) endLine() {
	l := c.line
	switch {
	case c.oldLeft > 0 || c.newLeft > 0:
		if len(l) == 0 {
			break
		}
		switch l[0] {
		case '+':
			c.added++
			c.newLeft--
		case '-':
			c.deleted++
			c.oldLeft--
		case ' ':
			c.oldLeft--
			c.newLeft--
		}
	case bytes.HasPrefix(l, []byte("diff --git ")):
		c.files++
	case bytes.HasPrefix(l, []byte("@@ -")):
		c.oldLeft, c.newLeft = hunkLengths(string(l))
	}
	c.line = c.line[:0]
}

// hunkLengths reads the old and new lengths of a hunk header
// "@@ -a[,b] +c[,d] @@"; a missing length is 1.
func hunkLengths(h string) (int64, int64) {
	f := strings.Fields(h)
	if len(f) < 3 {
		return 0, 0
	}
	length := func(r string) int64 {
		_, n, ok := strings.Cut(r, ",")
		if !ok {
			return 1
		}
		v, err := strconv.ParseInt(n, 10, 64)
		if err != nil || v < 0 {
			return 0
		}
		return v
	}
	return length(strings.TrimPrefix(f[1], "-")), length(strings.TrimPrefix(f[2], "+"))
}
