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
	out, err := s.git(ctx, dir, nil, nil, 0, "--literal-pathspecs", "rev-parse", "--show-toplevel", "--absolute-git-dir", "--git-common-dir")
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

// trustRepo is the ownership check (spec §4.2, "Running git safely";
// D-050): it returns why git must not run in the repository, or "" when it
// may.
//
//   - None of the top level, the git dir, the common dir and the files git
//     reads from them lies at or under the runs folder.
//   - The worker's user owns the top level, and its .git entry itself
//     (lstat: a folder, a gitfile or a symlink).
//   - The worker's user owns the git dir and the common dir, and config
//     and, where present, config.worktree in each of them, and commondir
//     in the git dir. Includes are not followed: they are the owner's
//     choice.
//   - No one else can write any of those paths, or any folder from / down
//     to them (pathCheck).
//
// The pinned calls name the git dir and top level by path, so the checks
// hold only while no other user can rename anything on those paths: a
// .git swapped for a planted git dir between the checks and the calls
// would have git run its config. git follows a symlinked config or
// commondir on every call, so each link on the way is checked too
// (pathCheck.file).
func (s *Service) trustRepo(r repo) string {
	// The runs folder: gitFor refuses a listed folder under it, and so a
	// top level under it; file refuses every config file under it, and so
	// a git dir or common dir under it.
	c := pathCheck{s: s, runs: s.runsDir(), seen: map[string]fileMeta{}}
	if m, why := c.path(r.top); why != "" {
		return why
	} else if !m.mode.IsDir() || !m.mine {
		return "top level not owned by the worker's user"
	}
	// No .git at the top level (a core.worktree pointing elsewhere) fails
	// here too.
	if m, err := s.meta(filepath.Join(r.top, ".git")); err != nil || !m.mine {
		return ".git missing, or not owned by the worker's user"
	}
	for i, d := range []string{r.gitDir, r.commonDir} {
		// A git dir that is not a folder fails in file, which wants every
		// folder above config to be a folder.
		if m, why := c.path(d); why != "" {
			return why
		} else if !m.mine {
			return "git dir not owned by the worker's user"
		}
		names := []string{"config", "config.worktree"}
		if i == 0 {
			// git reads commondir from the git dir alone, on every call.
			names = append(names, "commondir")
		}
		for _, name := range names {
			if why := c.file(filepath.Join(d, name)); why != "" {
				return why
			}
		}
	}
	return ""
}

// maxLinks bounds the symlinks followed from one file, as the kernel does.
const maxLinks = 40

// fileMeta is what the repository checks need to know about a path, from
// lstat.
type fileMeta struct {
	mode fs.FileMode
	// mine is set when the worker's user owns the path, root when root does.
	mine, root bool
	gid        int
	// acl is set when the path has a POSIX access ACL.
	acl bool
}

// pathCheck checks paths for one listing (D-050). Every folder from / down
// to a path, and the path itself, is lstat'ed. No folder above may be a
// symlink: the paths were resolved, so a link there was swapped in since.
// Each must be owned by the worker's user or root, and none may be
// writable by others (writableByOthers). A folder above with the sticky
// bit (/tmp) may be writable by anyone: others cannot rename or remove the
// worker's entries in it. The paths themselves get no such exception, as
// others could still add entries git reads (commondir). seen shares the
// lstat results between the paths of one listing; nothing is kept across
// listings.
type pathCheck struct {
	s    *Service
	runs string
	seen map[string]fileMeta
}

// path returns path's own lstat once it and every folder above it pass,
// else why not. The caller checks the path's own kind, folder or file,
// which a symlink fails.
func (c *pathCheck) path(path string) (fileMeta, string) {
	if why := c.above(path); why != "" {
		return fileMeta{}, why
	}
	m, err := c.lstat(path)
	if err != nil {
		return fileMeta{}, "a repository path cannot be read"
	}
	return m, c.self(m)
}

// above checks the folders from / down to path's parent.
func (c *pathCheck) above(path string) string {
	for _, d := range above(path) {
		m, err := c.lstat(d)
		switch {
		case err != nil:
			return "a folder above the repository's paths cannot be read"
		case !m.mode.IsDir():
			return "a symlink on the repository's paths"
		case !m.mine && !m.root:
			return "a folder above the repository's paths is owned by another user"
		case m.mode&fs.ModeSticky == 0 && c.s.writableByOthers(m):
			return "a folder above the repository's paths is writable by others"
		}
	}
	return ""
}

// self checks a path's own lstat. A symlink's own mode means nothing:
// who may replace it is decided by its folder, checked by above.
func (c *pathCheck) self(m fileMeta) string {
	switch {
	case !m.mine && !m.root:
		return "a repository path is owned by another user"
	case m.mode&fs.ModeSymlink == 0 && c.s.writableByOthers(m):
		return "a repository path is writable by others"
	}
	return ""
}

// file checks a file git reads from a git dir: config, config.worktree or
// commondir. git follows a symlink there on every call, so it is followed
// here link by link: each link, and the file it ends at, must pass, with
// the folders above each, and none may lie under the runs folder. A
// relative link is resolved against its own folder. A file that does not
// exist, at the start or at the end of the links, is fine when no one else
// can create it: the folders above it pass, and its own folder is writable
// by no one else, sticky or not.
func (c *pathCheck) file(path string) string {
	for links := 0; ; links++ {
		if within(c.runs, path) {
			return "config under the runs folder"
		}
		if why := c.above(path); why != "" {
			return why
		}
		m, err := c.lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			// Anyone may add an entry to a sticky folder, so here its
			// folder itself must be writable by no one else.
			if pm, err := c.lstat(filepath.Dir(path)); err != nil || c.s.writableByOthers(pm) {
				return "a missing config's folder is writable by others"
			}
			return ""
		}
		if err != nil {
			return "a repository path cannot be read"
		}
		if why := c.self(m); why != "" {
			return why
		}
		if m.mode&fs.ModeSymlink == 0 {
			if !m.mode.IsRegular() || !m.mine {
				return "config not owned by the worker's user"
			}
			return ""
		}
		if links == maxLinks {
			return "too many symlinks"
		}
		target, err := os.Readlink(path)
		if err != nil || climbsBack(target) {
			return "a config symlink that cannot be followed"
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = filepath.Clean(target)
	}
}

// climbsBack reports whether a link's target has a ".." after a name, as
// in "d/../config". Cleaning it drops the d, which the kernel would look up
// (and follow, if it is a link); a ".." at the start climbs through
// folders that above has checked.
func climbsBack(target string) bool {
	named := false
	for _, el := range strings.Split(target, string(filepath.Separator)) {
		switch el {
		case "", ".":
		case "..":
			if named {
				return true
			}
		default:
			named = true
		}
	}
	return false
}

func (c *pathCheck) lstat(path string) (fileMeta, error) {
	if m, ok := c.seen[path]; ok {
		return m, nil
	}
	m, err := c.s.meta(path)
	if err == nil {
		c.seen[path] = m
	}
	return m, err
}

// above returns the folders from / down to the parent of path, which is
// absolute and clean.
func above(path string) []string {
	var out []string
	for d := filepath.Dir(path); ; d = filepath.Dir(d) {
		out = append(out, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	slices.Reverse(out)
	return out
}

// writableByOthers reports whether anyone but the worker's user may write
// to a path: other users, or a group that is not the worker's private
// group (D-050). A group the worker shares, its primary group included,
// would let every member edit the config. With a POSIX ACL the group bits
// are the ACL's mask, and a named user may hold the write, so group-write
// on a path with an ACL counts as others', whatever its group.
func (s *Service) writableByOthers(m fileMeta) bool {
	perm := m.mode.Perm()
	return perm&0o002 != 0 || perm&0o020 != 0 && (m.acl || s.group < 0 || m.gid != s.group)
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
	out, err := s.git(ctx, r.top, pinnedEnv(r), nil, 0, pinned(r, args...)...)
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
	out, err := s.git(ctx, r.top, pinnedEnv(r), in.Bytes(), 1, pinned(r, "check-ignore", "--stdin", "-z")...)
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

// pinnedEnv pins the common dir that trustRepo checked. Without it git
// reads the git dir's commondir file again on every call and opens the
// path written in it, which may lead through a link that someone else
// could repoint after the checks. In a repository without linked
// worktrees it is the git dir, as git would find it.
func pinnedEnv(r repo) []string {
	return []string{"GIT_COMMON_DIR=" + r.commonDir}
}

// git runs the git program in dir, with env added to its environment,
// feeding it stdin, and returns its standard output. Exit status 0, and okExit when it is not 0, count as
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
func (s *Service) git(ctx context.Context, dir string, env []string, stdin []byte, okExit int, args ...string) ([]byte, error) {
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
	// env is added after the inherited GIT_* variables are dropped.
	cmd.Env = append(gitEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	cmd.Env = append(cmd.Env, env...)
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
	// records counts the changed paths: a rename is one.
	records int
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
			st.records++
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
			st.records++
		case strings.HasPrefix(r, "u "):
			// u XY sub m1 m2 m3 mW h1 h2 h3 path
			f := strings.SplitN(r, " ", 11)
			if len(f) != 11 {
				return status{}, errMalformed
			}
			st.changes = append(st.changes, change{f[10], workerv1.DirectoryListing_GIT_STATE_CONFLICTED})
			st.records++
		case strings.HasPrefix(r, "? "):
			st.changes = append(st.changes, change{r[2:], workerv1.DirectoryListing_GIT_STATE_UNTRACKED})
			st.records++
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
