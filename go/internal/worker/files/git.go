package files

import (
	"bytes"
	"context"
	"errors"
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

// waitDelay bounds how long a git command may hold its pipes open after it
// was killed.
const waitDelay = time.Second

var (
	errGitFailed = errors.New("git failed")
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
func (s *Service) gitFor(ctx context.Context, log *slog.Logger, dir string, names []string) gitResult {
	near, ok := nearestRepo(dir)
	if !ok {
		return gitResult{}
	}
	// git reads a repository's own config, and some of it names programs to
	// run (a filter, a pager, an fsmonitor). In a repository another user
	// owns, such as a supervised run's clone (D-049), they would run as the
	// worker; git's safe.directory check refuses that too, and this does not
	// depend on git's version.
	if !s.owned(near) || !s.owned(filepath.Join(near, ".git")) {
		log.Info("git unavailable for a listing; sent without badges", slog.String("reason", "repository owned by another user"))
		return gitResult{info: &workerv1.GitInfo{Unavailable: true}}
	}
	// One budget for every git command of this listing, a cache miss
	// included, so a listing stays well inside the request's deadline.
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, s.cfg.GitTimeout)
	defer cancel()
	top, err := s.repoRoot(ctx, dir)
	if err != nil {
		log.Info("git unavailable for a listing; sent without badges", slog.String("reason", reason(parent, err)))
		return gitResult{info: &workerv1.GitInfo{Unavailable: true}}
	}
	unavailable := gitResult{info: &workerv1.GitInfo{RepoRoot: top, Unavailable: true}}
	if top != near && (!s.owned(top) || !s.owned(filepath.Join(top, ".git"))) {
		log.Info("git unavailable for a listing; sent without badges", slog.String("reason", "repository owned by another user"))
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
		st, stErr = s.status(ctx, top, rel)
	}()
	go func() {
		defer wg.Done()
		ignored, ignErr = s.checkIgnore(ctx, top, rel, names)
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
// entry, unless dir is inside a .git folder itself. git decides the rest;
// this spares a git process for the many folders in no repository, and
// tells "no repository" (no badges, no git info) from "git failed"
// (unavailable).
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

// repoRoot returns the root of the repository holding dir, from the cache
// when git told it less than RepoCacheFor ago.
func (s *Service) repoRoot(ctx context.Context, dir string) (string, error) {
	if top, ok := s.repos.get(dir, s.cfg.Now()); ok {
		return top, nil
	}
	out, err := s.git(ctx, dir, nil, 0, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	top := strings.TrimSuffix(string(out), "\n")
	if !filepath.IsAbs(top) {
		return "", errGitFailed
	}
	if resolved, err := filepath.EvalSymlinks(top); err == nil {
		top = resolved
	}
	s.repos.put(dir, top, s.cfg.Now())
	return top, nil
}

// status runs git status on the folder rel of the repository at top.
func (s *Service) status(ctx context.Context, top, rel string) (status, error) {
	// --literal-pathspecs keeps a folder named ":x" or "*" from being read
	// as pathspec magic.
	args := []string{"--literal-pathspecs", "status", "--porcelain=v2", "-z", "--branch", "--untracked-files=all"}
	if rel != "" {
		args = append(args, "--", rel)
	}
	out, err := s.git(ctx, top, nil, 0, args...)
	if err != nil {
		return status{}, err
	}
	return parseStatus(out)
}

// checkIgnore asks git which of the listed names its ignore rules match.
// Tracked files are never reported, as git status would not call them
// ignored either.
func (s *Service) checkIgnore(ctx context.Context, top, rel string, names []string) (map[string]bool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	// "./" keeps a name such as ":x" or ":!x" from being read as pathspec
	// magic, which check-ignore refuses to take literally
	// (--literal-pathspecs is an error here). git prints each path as given.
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
	out, err := s.git(ctx, top, in.Bytes(), 1, "check-ignore", "--stdin", "-z")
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

// git runs the git program in dir, feeding it stdin, and returns its
// standard output. Exit status 0, and okExit when it is not 0, count as
// success. git's standard error is discarded: it may name paths.
//
// Read-only: --no-optional-locks keeps git status from refreshing the
// index, and core.fsmonitor is off, so no monitor daemon starts and no hook
// runs.
func (s *Service) git(ctx context.Context, dir string, stdin []byte, okExit int, args ...string) ([]byte, error) {
	full := append([]string{
		"--no-optional-locks", "-C", dir,
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
	}, args...)
	cmd := exec.CommandContext(ctx, s.cfg.Git, full...)
	cmd.Env = append(gitEnv(os.Environ()), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out := &capped{max: maxGitOutput}
	cmd.Stdout = out
	killGroup(cmd)
	cmd.WaitDelay = waitDelay
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if okExit == 0 || !errors.As(err, &exit) || exit.ExitCode() != okExit {
			return nil, errGitFailed
		}
	}
	if out.over {
		return nil, errGitFailed
	}
	return out.Bytes(), nil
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

// repoCache remembers each folder's repository root for RepoCacheFor, so a
// tree opened folder by folder runs git rev-parse once a minute per folder,
// not on every listing. Only roots found are kept: a git that failed is
// asked again next time.
type repoCache struct {
	mu sync.Mutex
	m  map[string]cachedRoot
}

type cachedRoot struct {
	top   string
	until time.Time
}

// maxCachedRoots bounds the cache. Past it, expired roots are dropped, and
// if that is not enough, all of them.
const maxCachedRoots = 1024

func (c *repoCache) get(dir string, now time.Time) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.m[dir]
	if !ok || !now.Before(r.until) {
		return "", false
	}
	return r.top, true
}

func (c *repoCache) put(dir, top string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]cachedRoot{}
	}
	if len(c.m) >= maxCachedRoots {
		for k, r := range c.m {
			if !now.Before(r.until) {
				delete(c.m, k)
			}
		}
		if len(c.m) >= maxCachedRoots {
			clear(c.m)
		}
	}
	c.m[dir] = cachedRoot{top: top, until: now.Add(RepoCacheFor)}
}
