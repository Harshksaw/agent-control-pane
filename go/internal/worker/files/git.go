package files

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
)

// maxGitOutput bounds what is kept of one git command's output. More means
// the folder holds an enormous number of changes; the listing then goes
// without badges.
const maxGitOutput = 32 << 20

// maxGitStderr bounds what is kept of git's standard error. It is only
// matched against git's own messages, never logged or sent: it may name
// paths.
const maxGitStderr = 4 << 10

// waitDelay bounds how long a git command may hold its pipes open after it
// was killed. A command's own deadline is its budget's end minus this, so
// the kill and the wait end within the budget.
const waitDelay = time.Second

var (
	errGitFailed = errors.New("git failed")
	// errNotRepo means git found no repository for the folder: no
	// badges, and not an error.
	errNotRepo = errors.New("not a git repository")
)

// gitResult is what git says about a listed folder's entries. info is nil
// when the folder is in no repository. The maps are keyed by the entries'
// names as the file system has them, which is how git prints paths with -z.
type gitResult struct {
	info    *workerv1.GitInfo
	states  map[string]workerv1.DirectoryListing_GitState
	inside  map[string]bool
	ignored map[string]bool
}

// gitFor runs git for a listing of dir whose entries are names. Any git
// failure or timeout gives a listing without badges and git.unavailable.
//
// A repository's config can run commands as whoever runs git: an
// fsmonitor, hooks, and a clean filter that .gitattributes selects, which
// git status runs whatever flags it is given. So git runs only where the
// worker's user alone controls the config (spec §4.2, "Running git
// safely"; D-049 S8): never at or under the runs folder, and only after
// one rev-parse and the ownership check in trustRepo, both on every
// listing. Every command after rev-parse is pinned to the git dir and top
// level that were checked, so git cannot find another repository (a .git
// planted in a folder others may write) on its own.
func (s *Service) gitFor(ctx context.Context, log *slog.Logger, dir string, names []string) gitResult {
	if _, ok := nearestRepo(dir); !ok {
		return gitResult{}
	}
	// A supervised run's clone is the run user's to configure (D-049): the
	// worker never runs git inside it, not even rev-parse.
	if within(s.runsDir(), dir) {
		return gitResult{}
	}
	// One budget for every git command of this listing and the ownership
	// check, so a listing stays well inside the request's deadline. A stat
	// cannot be interrupted: one hung in the kernel falls to the request's
	// deadline, and its slot stays held.
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, s.cfg.GitTimeout)
	defer cancel()
	repo, err := s.repoFor(ctx, dir)
	if errors.Is(err, errNotRepo) {
		return gitResult{}
	}
	if err != nil {
		log.Info("git unavailable for a listing; sent without badges", slog.String("reason", reason(parent, err)))
		return gitResult{info: &workerv1.GitInfo{Unavailable: true}}
	}
	top := repo.top
	unavailable := gitResult{info: &workerv1.GitInfo{RepoRoot: top, Unavailable: true}}
	if why := s.trustRepo(repo); why != "" {
		log.Info("git unavailable for a listing; sent without badges", slog.String("reason", why))
		return unavailable
	}
	rel, err := filepath.Rel(top, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		log.Info("git unavailable for a listing; sent without badges", slog.String("reason", "outside its repository"))
		return unavailable
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		rel = ""
	}

	// The two commands are independent; together they take as long as the
	// slower one, which keeps a listing well inside the control plane's 10 s.
	var (
		st            status
		ignored       map[string]bool
		stErr, ignErr error
		wg            sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		st, stErr = s.status(ctx, repo, rel)
	}()
	go func() {
		defer wg.Done()
		ignored, ignErr = s.checkIgnore(ctx, repo, rel, names)
	}()
	wg.Wait()
	if err := errors.Join(stErr, ignErr); err != nil {
		log.Info("git unavailable for a listing; sent without badges", slog.String("reason", reason(parent, err)))
		return unavailable
	}
	states, inside := badges(st.changes, rel)
	return gitResult{
		info: &workerv1.GitInfo{
			RepoRoot: top, Branch: st.branch, Head: st.head,
			Ahead: st.ahead, Behind: st.behind, HasUpstream: st.upstream,
		},
		states: states, inside: inside, ignored: ignored,
	}
}

// reason names a git failure for the log, which never holds git's output.
// request is the request's context, which outlives the listing's git budget.
func reason(request context.Context, err error) string {
	switch {
	case request.Err() != nil:
		return "request ended"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "git failed"
}

// nearestRepo returns the nearest folder at or above dir that holds a .git
// entry, unless dir is inside a .git folder itself. It spares a git process
// for the many folders in no repository; git decides the rest.
func nearestRepo(dir string) (string, bool) {
	for _, el := range strings.Split(dir, string(filepath.Separator)) {
		if el == ".git" {
			return "", false
		}
	}
	for d := dir; ; {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d, true
		}
		up := filepath.Dir(d)
		if up == d {
			return "", false
		}
		d = up
	}
}

// runsDir is the runs folder, resolved when it exists.
func (s *Service) runsDir() string {
	if resolved, err := filepath.EvalSymlinks(s.cfg.RunsDir); err == nil {
		return resolved
	}
	return filepath.Clean(s.cfg.RunsDir)
}

// within reports whether path is base or lies under it. Both are clean.
func within(base, path string) bool {
	if base == string(filepath.Separator) {
		return true
	}
	return path == base || strings.HasPrefix(path, base+string(filepath.Separator))
}

// repo is a folder's repository as rev-parse found it: every path
// absolute and resolved.
type repo struct {
	top, gitDir, commonDir string
}

// repoFor returns the repository holding dir, from one rev-parse.
// errNotRepo means dir is in no repository. rev-parse reads the
// repository's config but runs nothing from it.
func (s *Service) repoFor(ctx context.Context, dir string) (repo, error) {
	out, err := s.git(ctx, dir, nil, 0, "--literal-pathspecs", "rev-parse", "--show-toplevel", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return repo{}, err
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != 3 {
		return repo{}, errGitFailed
	}
	r := repo{top: lines[0], gitDir: lines[1], commonDir: lines[2]}
	if !filepath.IsAbs(r.commonDir) {
		r.commonDir = filepath.Join(dir, r.commonDir)
	}
	for _, p := range []*string{&r.top, &r.gitDir, &r.commonDir} {
		if !filepath.IsAbs(*p) {
			return repo{}, errGitFailed
		}
		resolved, err := filepath.EvalSymlinks(*p)
		if err != nil {
			return repo{}, errGitFailed
		}
		*p = resolved
	}
	return r, nil
}

// trustRepo is the ownership check (spec §4.2, "Running git safely"): it
// returns why git must not run in the repository, or "" when it may.
//
//   - The worker's user owns the top level, and its .git entry itself
//     (lstat: a folder, a gitfile or a symlink).
//   - The worker's user owns the git dir and the common dir, and neither
//     is writable by others.
//   - The same for config and, where present, config.worktree in each of
//     those two. Includes are not followed: they are the owner's choice.
//   - None lies at or under the runs folder.
//
// The git dir, the common dir and their config files are checked with
// stat, following symlinks as git does. "Writable by others" means by
// other users, or by a group that is not the worker's primary group: a
// user's own group is how most Linux systems set up users (Ubuntu's umask
// 002 makes every repository group-writable), and it holds only that
// user. A run's clone is group-writable by ro-runs (D-049), not the
// worker's primary group, so it is refused here too, besides lying under
// the runs folder.
func (s *Service) trustRepo(r repo) string {
	runs := s.runsDir()
	for _, p := range []string{r.top, r.gitDir, r.commonDir} {
		if within(runs, p) {
			return "repository under the runs folder"
		}
	}
	if m, err := s.meta(r.top, true); err != nil || !m.mode.IsDir() || !m.mine {
		return "top level not owned by the worker's user"
	}
	// No .git at the top level (a core.worktree pointing elsewhere) fails
	// here too.
	if m, err := s.meta(filepath.Join(r.top, ".git"), false); err != nil || !m.mine {
		return ".git missing, or not owned by the worker's user"
	}
	for _, d := range []string{r.gitDir, r.commonDir} {
		m, err := s.meta(d, true)
		if err != nil || !m.mode.IsDir() || !m.mine || writableByOthers(m) {
			return "git dir not owned by the worker's user, or writable by others"
		}
		for _, name := range []string{"config", "config.worktree"} {
			config := filepath.Join(d, name)
			m, err = s.meta(config, true)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil || !m.mode.IsRegular() || !m.mine || writableByOthers(m) {
				return "config not owned by the worker's user, or writable by others"
			}
			if resolved, err := filepath.EvalSymlinks(config); err != nil || within(runs, resolved) {
				return "config under the runs folder"
			}
		}
	}
	return ""
}

// fileMeta is what the ownership check needs to know about a path.
type fileMeta struct {
	mode fs.FileMode
	// mine is set when the worker's user owns the path; ownGroup when its
	// group is the worker's primary group.
	mine, ownGroup bool
}

// writableByOthers reports whether anyone but the worker's user may write
// to a path: other users, or a group that is not the worker's own.
func writableByOthers(m fileMeta) bool {
	return m.mode.Perm()&0o002 != 0 || m.mode.Perm()&0o020 != 0 && !m.ownGroup
}

// status runs git status on the folder rel of the repository r.
func (s *Service) status(ctx context.Context, r repo, rel string) (status, error) {
	// --literal-pathspecs keeps a folder named "*" or ":(exclude)x" from
	// being read as a pattern. --ignore-submodules=all keeps git from
	// running in a submodule, whose config trustRepo has not checked. The
	// top level is the pathspec ".": an empty one is an error.
	if rel == "" {
		rel = "."
	}
	args := []string{"--literal-pathspecs", "status", "--porcelain=v2", "-z", "--branch", "--untracked-files=all", "--ignore-submodules=all", "--", rel}
	out, err := s.git(ctx, r.top, nil, 0, pinned(r, args...)...)
	if err != nil {
		return status{}, err
	}
	return parseStatus(out)
}

// checkIgnore asks git which of the listed names its ignore rules match.
// Tracked files are never reported, as git status would not call them
// ignored either.
func (s *Service) checkIgnore(ctx context.Context, r repo, rel string, names []string) (map[string]bool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	// "./" keeps a name such as ":x" or ":!x" from being read as pathspec
	// magic. check-ignore cannot take --literal-pathspecs: git refuses it
	// ("pathspec magic not supported by this command: 'literal'"); it
	// matches each path as a path, not a glob. git echoes each path as it
	// was fed, so its output is matched in that form.
	prefix := "./"
	if rel != "" {
		prefix += rel + "/"
	}
	var in bytes.Buffer
	for _, n := range names {
		in.WriteString(prefix)
		in.WriteString(n)
		in.WriteByte(0)
	}
	// Exit status 1 means none of the names is ignored.
	out, err := s.git(ctx, r.top, in.Bytes(), 1, pinned(r, "check-ignore", "--stdin", "-z")...)
	if err != nil {
		return nil, err
	}
	ignored := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if name, ok := strings.CutPrefix(p, prefix); ok && name != "" && !strings.Contains(name, "/") {
			ignored[name] = true
		}
	}
	return ignored, nil
}

// pinned prefixes args with the git dir and top level that trustRepo
// checked, so git uses them and finds no other repository on its own.
func pinned(r repo, args ...string) []string {
	return append([]string{"--git-dir=" + r.gitDir, "--work-tree=" + r.top}, args...)
}

// git runs the git program in dir, feeding it stdin, and returns its
// standard output. Exit status 0, and okExit when it is not 0, count as
// success. git's standard error is never logged or returned: it may name
// paths. It is only matched for "no repository here" (errNotRepo).
//
// Every call runs with --no-optional-locks, so git status neither refreshes
// the index nor takes index.lock in the owner's repository, and so fires no
// post-index-change hook; with core.fsmonitor off, so no monitor runs; and
// with hooks pointed at /dev/null. These are defence in depth: a clean
// filter still runs, which is why trustRepo decides where git runs at all.
// safe.directory is reset to empty, so a safe.directory=* in the owner's
// global config cannot turn off git's own ownership check, which stays as
// a second layer; the worker never sets it otherwise.
func (s *Service) git(ctx context.Context, dir string, stdin []byte, okExit int, args ...string) ([]byte, error) {
	// The command's deadline is the budget's end minus the time its pipes
	// may stay open after the kill, so both end within the budget.
	delay := waitDelay
	if end, ok := ctx.Deadline(); ok {
		delay = min(waitDelay, time.Until(end)/4)
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, end.Add(-delay))
		defer cancel()
	}
	full := append([]string{
		"--no-optional-locks", "-C", dir,
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
		"-c", "safe.directory=",
	}, args...)
	cmd := exec.CommandContext(ctx, s.cfg.Git, full...)
	// LC_ALL=C keeps the messages matched below in English.
	cmd.Env = append(gitEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out := &capped{max: maxGitOutput}
	errOut := &capped{max: maxGitStderr}
	cmd.Stdout, cmd.Stderr = out, errOut
	killGroup(cmd)
	cmd.WaitDelay = max(delay, 0)
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, errGitFailed
		}
		if exit.ExitCode() == 128 && notARepository(errOut.Bytes()) {
			return nil, errNotRepo
		}
		if okExit == 0 || exit.ExitCode() != okExit {
			return nil, errGitFailed
		}
	}
	if out.over {
		return nil, errGitFailed
	}
	return out.Bytes(), nil
}

// notARepository reports whether git's standard error says the folder is
// in no repository: none found, or a .git file that is not a valid gitfile
// (a stray or empty one), which git treats as no repository either.
func notARepository(stderr []byte) bool {
	return bytes.Contains(stderr, []byte("fatal: not a git repository")) ||
		bytes.Contains(stderr, []byte("fatal: invalid gitfile format"))
}

// gitEnv is env without git's own variables: a GIT_DIR, GIT_WORK_TREE or
// GIT_INDEX_FILE inherited by the worker would point every command at
// another repository.
func gitEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
}

// capped keeps the first max bytes written to it and discards the rest,
// so a huge output neither grows without bound nor blocks git on a full
// pipe.
type capped struct {
	bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.over || c.Len()+len(p) > c.max {
		c.over = true
		return len(p), nil
	}
	return c.Buffer.Write(p)
}

// status is what git status says about a folder.
type status struct {
	branch        string // empty when HEAD is detached
	head          string // short hash; empty before the first commit
	ahead, behind int32
	upstream      bool // the branch has an upstream: ahead and behind mean something
	changes       []change
}

// change is one changed path, relative to the repository root, as git
// printed it. Its state is GIT_STATE_UNSPECIFIED for a path that no longer
// exists in the work tree (a deletion, or a rename's old path): it only
// marks the folders above it.
type change struct {
	path  string
	state workerv1.DirectoryListing_GitState
}

var errMalformed = errors.New("malformed git status output")

// parseStatus reads `git status --porcelain=v2 -z --branch`. Records are
// NUL-terminated; a rename's record is followed by its old path.
func parseStatus(out []byte) (status, error) {
	var st status
	// Every record ends with a NUL; without the last one, a rename cut
	// short has no old path to find.
	recs := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		switch {
		case strings.HasPrefix(r, "# "):
			st.header(r[2:])
		case strings.HasPrefix(r, "1 "):
			// 1 XY sub mH mI mW hH hI path
			f := strings.SplitN(r, " ", 9)
			if len(f) != 9 || len(f[1]) != 2 {
				return status{}, errMalformed
			}
			st.changes = append(st.changes, change{f[8], ordinary(f[1])})
		case strings.HasPrefix(r, "2 "):
			// 2 XY sub mH mI mW hH hI Xscore path, then the old path
			f := strings.SplitN(r, " ", 10)
			if len(f) != 10 || len(f[1]) != 2 || i+1 >= len(recs) {
				return status{}, errMalformed
			}
			i++
			st.changes = append(st.changes,
				change{f[9], renamed(f[1])},
				change{recs[i], workerv1.DirectoryListing_GIT_STATE_UNSPECIFIED})
		case strings.HasPrefix(r, "u "):
			// u XY sub m1 m2 m3 mW h1 h2 h3 path
			f := strings.SplitN(r, " ", 11)
			if len(f) != 11 {
				return status{}, errMalformed
			}
			st.changes = append(st.changes, change{f[10], workerv1.DirectoryListing_GIT_STATE_CONFLICTED})
		case strings.HasPrefix(r, "? "):
			st.changes = append(st.changes, change{r[2:], workerv1.DirectoryListing_GIT_STATE_UNTRACKED})
		}
		// "! " (ignored) comes only with --ignored, and a record from a
		// newer git carries nothing this needs.
	}
	return st, nil
}

func (st *status) header(h string) {
	key, val, _ := strings.Cut(h, " ")
	switch key {
	case "branch.oid":
		if val != "(initial)" {
			st.head = val[:min(7, len(val))]
		}
	case "branch.head":
		if val != "(detached)" {
			st.branch = val
		}
	case "branch.ab":
		a, b, _ := strings.Cut(val, " ")
		ahead, aErr := strconv.ParseInt(strings.TrimPrefix(a, "+"), 10, 32)
		behind, bErr := strconv.ParseInt(strings.TrimPrefix(b, "-"), 10, 32)
		if aErr == nil && bErr == nil {
			st.ahead, st.behind, st.upstream = int32(ahead), int32(behind), true
		}
	}
}

// ordinary is the state of a changed tracked path (record 1) from its XY
// letters: X for the index, Y for the work tree.
func ordinary(xy string) workerv1.DirectoryListing_GitState {
	x, y := xy[0], xy[1]
	switch {
	case x == 'D' || y == 'D':
		return workerv1.DirectoryListing_GIT_STATE_UNSPECIFIED // gone from the work tree or the index
	case x == 'A':
		return workerv1.DirectoryListing_GIT_STATE_ADDED
	}
	return workerv1.DirectoryListing_GIT_STATE_MODIFIED
}

// renamed is the state of a renamed or copied path (record 2).
func renamed(xy string) workerv1.DirectoryListing_GitState {
	x, y := xy[0], xy[1]
	switch {
	case y == 'D':
		return workerv1.DirectoryListing_GIT_STATE_UNSPECIFIED // then deleted from the work tree
	case x == 'C' || y == 'C':
		return workerv1.DirectoryListing_GIT_STATE_ADDED // a copy is a new file
	}
	return workerv1.DirectoryListing_GIT_STATE_RENAMED
}

// badges maps changed paths onto the entries of the folder rel ("" for the
// repository root): an entry gets the state of its own path, and a folder is
// marked when any changed path, deletions included, lies under it.
func badges(changes []change, rel string) (map[string]workerv1.DirectoryListing_GitState, map[string]bool) {
	states := map[string]workerv1.DirectoryListing_GitState{}
	inside := map[string]bool{}
	prefix := ""
	if rel != "" {
		prefix = rel + "/"
	}
	for _, c := range changes {
		rest, ok := strings.CutPrefix(c.path, prefix)
		// An untracked repository inside this one is printed as "dir/".
		rest = strings.TrimSuffix(rest, "/")
		if !ok || rest == "" {
			continue
		}
		if name, _, nested := strings.Cut(rest, "/"); nested {
			inside[name] = true
			continue
		}
		if rank(c.state) > rank(states[rest]) {
			states[rest] = c.state
		}
	}
	return states, inside
}

// rank orders states when one path has several: a conflict matters most.
func rank(s workerv1.DirectoryListing_GitState) int {
	switch s {
	case workerv1.DirectoryListing_GIT_STATE_UNTRACKED:
		return 1
	case workerv1.DirectoryListing_GIT_STATE_MODIFIED:
		return 2
	case workerv1.DirectoryListing_GIT_STATE_ADDED:
		return 3
	case workerv1.DirectoryListing_GIT_STATE_RENAMED:
		return 4
	case workerv1.DirectoryListing_GIT_STATE_CONFLICTED:
		return 5
	}
	return 0
}
