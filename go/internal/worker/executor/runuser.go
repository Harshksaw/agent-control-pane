package executor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/git"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/runuser"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/supervisor"
)

// RunUser runs agents as the run user, ro-run (IsolationRunUser; D-049,
// credential boundary spec §5). The worker's user enters it through sudo,
// which the run user's sudoers line allows for ro-run only (runuser.Setup).
// Kernel permissions then keep the agent from the worker's home, state and
// secret, the owner's credentials, the worker's tmux server and user bus,
// and the worker's /proc/<pid>/environ.
//
// Each run has a folder under the runs root, <RunsDir>/<execution id>:
//
//   - repo/, the run user's own clone of the run's branch, made from a
//     seed holding that branch alone, so the agent never sees the source
//     repository's hooks, other branches or object store;
//   - home/ and tmp/, the agent's HOME and TMPDIR: no .ssh, no gh, no git
//     credentials;
//   - agent-config/, the agent's config directory (design §8).
//
// The worker never runs git inside the run's clone (S8). At the end it
// fetches the run's branch back with the clone's side run as the run user
// (S9), and removes the run's folder as the run user, since the agent can
// make its files unremovable to the worker (S10).
//
// The agent runs in the execution's systemd scope, which stays in the
// worker user's manager: a stop kills the whole cgroup whatever the uid
// (S2), and a process of another user cannot move itself out of it (S4),
// so the hole a same-user agent has (S3) is closed. Not protected: the
// network and the agent's own provider token, world-readable files, and
// the other runs of this worker, which share the run user.
type RunUser struct {
	// RunsDir is the runs root (RO_RUNS_DIR), as runuser.Setup made it.
	RunsDir string
	// Sudo and Env are sudo(8) and env(1), by absolute path. The defaults
	// are /usr/bin/sudo and /usr/bin/env: never the worker's PATH, which
	// may start with a folder an interactive agent can write.
	Sudo, Env string
	// Git is the git the run user runs, by absolute path. The default is
	// the worker's, found on its PATH; it must be where the run user can
	// run it.
	Git string
}

// runPath is the run user's PATH for the commands the worker runs as it,
// and the agent's when the worker has none.
const runPath = "/usr/local/bin:/usr/bin:/bin"

// collectTimeout bounds fetching a run's branch back and removing its
// folder.
const collectTimeout = 5 * time.Minute

func (r RunUser) withDefaults() (RunUser, error) {
	if !filepath.IsAbs(r.RunsDir) || filepath.Clean(r.RunsDir) != r.RunsDir {
		return r, fmt.Errorf("the runs folder must be a clean absolute path, got %q", r.RunsDir)
	}
	if r.Sudo == "" {
		r.Sudo = "/usr/bin/sudo"
	}
	if r.Env == "" {
		r.Env = "/usr/bin/env"
	}
	if r.Git == "" {
		p, err := exec.LookPath("git")
		if err != nil {
			return r, fmt.Errorf("no git for the run user: %w", err)
		}
		if r.Git, err = filepath.Abs(p); err != nil {
			return r, err
		}
	}
	for _, p := range []string{r.Sudo, r.Env, r.Git} {
		if !filepath.IsAbs(p) || strings.ContainsAny(p, "='\n") {
			return r, fmt.Errorf("the run user's programs need plain absolute paths, got %q", p)
		}
	}
	return r, nil
}

// ProbeRunUser is the worker's self-check for IsolationRunUser (spec
// §5.5). It returns the RunUser to set in Config if executions can run as
// the run user here, or why not. c is the containment's capability: the
// run user needs a systemd scope per execution, whose stops are verified,
// since the worker cannot signal the run user's processes one by one.
func ProbeRunUser(ctx context.Context, c supervisor.Capability, r RunUser) (*RunUser, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("the run user needs Linux")
	}
	if !c.ManagedRuns || !c.VerifiedStops || c.Containment != supervisor.KindSystemdScope {
		reason := c.Reason
		if reason == "" {
			reason = "no systemd scope"
		}
		return nil, fmt.Errorf("the run user needs a systemd scope per execution: %s", reason)
	}
	if !c.CgroupKill {
		return nil, errors.New("the run user needs cgroup.kill (Linux 5.14 or later): the worker cannot signal the run user's processes otherwise")
	}
	r, err := r.withDefaults()
	if err != nil {
		return nil, err
	}
	if err := runuser.Check(ctx, runuser.System(), r.RunsDir, r.Sudo); err != nil {
		return nil, err
	}
	return &r, nil
}

// runDirs is one run's folder and what it holds.
type runDirs struct {
	dir, repo, home, tmp, config, seed, seedConfig string
}

func runDirsAt(dir string) runDirs {
	return runDirs{
		dir:        dir,
		repo:       filepath.Join(dir, "repo"),
		home:       filepath.Join(dir, "home"),
		tmp:        filepath.Join(dir, "tmp"),
		config:     filepath.Join(dir, "agent-config"),
		seed:       filepath.Join(dir, "seed.git"),
		seedConfig: filepath.Join(dir, "seed.gitconfig"),
	}
}

// sudoArgs are sudo's arguments to run cmd as the run user and its group,
// passing on the variables named in preserve from sudo's own environment.
// Values never go on the command line, which every user on the host can
// read in /proc.
func sudoArgs(preserve []string, cmd ...string) []string {
	args := []string{"-n", "-u", runuser.User, "-g", runuser.Group}
	if len(preserve) > 0 {
		args = append(args, "--preserve-env="+strings.Join(preserve, ","))
	}
	return append(append(args, "--"), cmd...)
}

// as runs cmd as the run user, through env(1) with the run PATH and, if
// home is set, that HOME; cmd may start with more assignments for env(1).
// It always names a program. sudo gets no environment of the worker's.
func (r *RunUser) as(ctx context.Context, home string, cmd ...string) error {
	full := []string{r.Env, "PATH=" + runPath}
	if home != "" {
		full = append(full, "HOME="+home)
	}
	c := exec.CommandContext(ctx, r.Sudo, sudoArgs(nil, append(full, cmd...)...)...)
	c.Env = []string{}
	if out, err := c.CombinedOutput(); err != nil {
		// Named by the program, after any assignments to env(1).
		name := cmd[slices.IndexFunc(cmd, func(s string) bool { return !strings.Contains(s, "=") })]
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%s as %s: %w: %s", filepath.Base(name), runuser.User, err, msg)
		}
		return fmt.Errorf("%s as %s: %w", filepath.Base(name), runuser.User, err)
	}
	return nil
}

// uploadPack is the command git runs, through a shell, for the clone's
// side of the fetch back: the run user's git upload-pack.
func (r *RunUser) uploadPack() string {
	return strings.Join(append([]string{quote(r.Sudo)}, quoteAll(sudoArgs(nil, r.Env, "PATH="+runPath, r.Git, "upload-pack"))...), " ")
}

// quote quotes s for a POSIX shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func quoteAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = quote(s)
	}
	return out
}

// prepare makes the run's folder and the run user's clone of the run's
// branch, created in the source repository at the base. It records the
// branch and then the folder as soon as each exists, so a restarted worker
// can collect them. It returns the base commit, and on a failure
// removes what it made of the folder; a branch it created stays, at the
// base.
func (r *RunUser) prepare(ctx context.Context, x *execution, d Dispatch) (runDirs, string, error) {
	dirs := runDirsAt(filepath.Join(r.RunsDir, x.id))
	branch := git.BranchName(x.id)
	base, err := git.CreateBranch(ctx, d.Workspace.RepoPath, branch, d.Workspace.BaseRef)
	if err != nil {
		return dirs, "", err
	}
	if err := x.update(func(rec *Record) { rec.Branch, rec.BaseCommit = branch, base }); err != nil {
		return dirs, base, err
	}
	// A run's folder is new: one that exists is never reused, nor
	// collected, since its contents may be an agent's. It is recorded
	// once it is this run's.
	if err := os.Mkdir(dirs.dir, 0o700); err != nil {
		return dirs, base, fmt.Errorf("create the run's folder: %w", err)
	}
	if err := x.update(func(rec *Record) { rec.RunDir = dirs.dir }); err != nil {
		_ = os.Remove(dirs.dir)
		return dirs, base, err
	}
	ok := false
	defer func() {
		if !ok {
			if err := r.remove(context.WithoutCancel(ctx), dirs); err != nil {
				x.e.log.Warn("cannot remove a run's folder after a failed start", "execution_id", x.id, "err", err)
			}
		}
	}()
	// The worker's user owns them and the run group shares them: the
	// runs root's setgid gives them the group, and 2770 lets the agent
	// write in them whatever the worker's umask.
	for _, d := range []string{dirs.dir, dirs.home, dirs.tmp, dirs.config} {
		if d != dirs.dir {
			if err := os.Mkdir(d, 0o700); err != nil {
				return dirs, base, err
			}
		}
		if err := os.Chmod(d, fs.ModeSetgid|0o770); err != nil {
			return dirs, base, err
		}
	}
	if err := git.Seed(ctx, d.Workspace.RepoPath, branch, dirs.seed); err != nil {
		return dirs, base, err
	}
	if err := groupReadable(dirs.seed); err != nil {
		return dirs, base, fmt.Errorf("share the seed with %s: %w", runuser.Group, err)
	}
	// The seed is the worker's, so the run user's git takes it only as a
	// safe.directory. Not from the command line: git drops -c, and
	// GIT_CONFIG_COUNT, for the upload-pack it starts in the seed. A global
	// config file of the seed's own is kept.
	if err := os.WriteFile(dirs.seedConfig, []byte("[safe]\n\tdirectory = "+dirs.seed+"\n"), 0o640); err != nil {
		return dirs, base, err
	}
	if err := os.Chmod(dirs.seedConfig, 0o640); err != nil {
		return dirs, base, err
	}
	if err := r.as(ctx, dirs.home, "GIT_CONFIG_GLOBAL="+dirs.seedConfig, r.Git,
		"clone", "--quiet", "--no-local", "--no-tags", "--", dirs.seed, dirs.repo); err != nil {
		return dirs, base, fmt.Errorf("clone the run's branch: %w", err)
	}
	if err := r.as(ctx, dirs.home, r.Git, "-C", dirs.repo, "remote", "remove", "origin"); err != nil {
		return dirs, base, err
	}
	if err := errors.Join(os.RemoveAll(dirs.seed), os.Remove(dirs.seedConfig)); err != nil {
		return dirs, base, err
	}
	ok = true
	return dirs, base, nil
}

// groupReadable lets the group read everything under dir, whatever the
// umask it was made with. Symlinks are left alone.
func groupReadable(dir string) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		add := fs.FileMode(0o040)
		if d.IsDir() {
			add = 0o050
		}
		if fi.Mode().Perm()&add == add {
			return nil
		}
		return os.Chmod(path, fi.Mode()&(fs.ModePerm|fs.ModeSetgid)|add)
	})
}

// command is how the containment starts the agent as the run user:
//
//	sudo -n -u ro-run -g ro-runs --preserve-env=<names> -- \
//	  env HOME=… TMPDIR=… PATH=… <config dir>=… RO_EXECUTION_ID=… <agent> <args>
//
// It returns the agent's program, by absolute path, and sudo's arguments
// and environment. The
// environment holds what the agent inherits (inherited, and the adapter's
// AgentSpec.Env); sudo passes on exactly the names listed, and they never
// appear on a command line. What the run sets for itself is not secret and
// goes to env(1): sudo would reset HOME, and glibc drops TMPDIR on the way
// through a setuid program.
func (r *RunUser) command(base []string, spec AgentSpec, dirs runDirs, executionID string) (prog string, args, env []string, err error) {
	prog = spec.Path
	if !filepath.IsAbs(prog) {
		p, err := exec.LookPath(prog)
		if err != nil {
			return "", nil, nil, fmt.Errorf("find the agent's program: %w", err)
		}
		if prog, err = filepath.Abs(p); err != nil {
			return "", nil, nil, err
		}
	}
	// env(1) takes an operand with '=' as a variable.
	if strings.Contains(prog, "=") {
		return "", nil, nil, fmt.Errorf("agent path %q contains '='", prog)
	}
	path := runPath
	own := []string{"HOME", "TMPDIR", "PATH", supervisor.EnvExecutionID}
	if spec.ConfigDirEnv != "" {
		own = append(own, spec.ConfigDirEnv)
	}
	mine := func(k string) bool {
		return slices.Contains(own, k) || strings.HasPrefix(k, "RO_") || strings.Contains(k, ",")
	}
	var names []string
	add := func(kv string) {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" || mine(k) {
			return
		}
		if i := slices.Index(names, k); i >= 0 {
			env[i] = kv // a later value wins, as in an environment
			return
		}
		env, names = append(env, kv), append(names, k)
	}
	for _, kv := range base {
		k, v, _ := strings.Cut(kv, "=")
		if k == "PATH" && v != "" {
			path = v
		}
		if inherited(k) {
			add(kv)
		}
	}
	for _, kv := range spec.Env {
		add(kv)
	}
	set := []string{"HOME=" + dirs.home, "TMPDIR=" + dirs.tmp, "PATH=" + path, supervisor.EnvExecutionID + "=" + executionID}
	if spec.ConfigDirEnv != "" {
		set = append(set, spec.ConfigDirEnv+"="+dirs.config)
	}
	cmd := append(append([]string{r.Env}, set...), prog)
	return prog, sudoArgs(names, append(cmd, spec.Args...)...), env, nil
}

// canRun checks that the run user can run the agent's program: one
// installed in the worker's home cannot be.
func (r *RunUser) canRun(ctx context.Context, prog string) error {
	if err := r.as(ctx, "", "test", "-x", prog); err != nil {
		return fmt.Errorf("%s cannot run the agent's program %s: install it where every user can run it, not in the worker's home (%w)", runuser.User, prog, err)
	}
	return nil
}

// collect fetches the run's branch back into the source repository and
// removes the run's folder, as the run user. If the fetch fails, the clone
// is kept, and named in the end report, while the rest of the folder (the
// agent's home, its temporary files and its config) is removed. A folder
// already gone is left at that.
func (e *Executor) collect(ctx context.Context, x *execution, end *EndReport) {
	rec := x.record()
	if rec.RunDir == "" {
		return
	}
	dirs := runDirsAt(rec.RunDir)
	if _, err := os.Lstat(dirs.dir); errors.Is(err, fs.ErrNotExist) {
		return
	}
	r := e.cfg.RunUser
	if r == nil {
		e.log.Warn("a run's folder is left: the run user is not set up on this worker", "execution_id", x.id, "run_dir", dirs.dir)
		end.Worktree = dirs.repo
		return
	}
	ctx, cancel := context.WithTimeout(ctx, collectTimeout)
	defer cancel()
	if _, err := os.Lstat(dirs.repo); err == nil && rec.Branch != "" {
		if err := r.snapshot(ctx, dirs, x.id); err != nil {
			e.log.Warn("cannot commit the work left in the run's clone", "execution_id", x.id, "err", err)
		}
		if _, err := git.FetchBack(ctx, rec.Dispatch.Workspace.RepoPath, dirs.repo, rec.Branch, r.uploadPack()); err != nil {
			e.log.Warn("cannot fetch the run's branch back: keeping its clone", "execution_id", x.id, "clone", dirs.repo, "err", err)
			if err := r.as(ctx, "", "rm", "-rf", "--", dirs.home, dirs.tmp, dirs.config); err != nil {
				e.log.Warn("cannot remove the run's home and config", "execution_id", x.id, "err", err)
			}
			end.Worktree = dirs.repo
			return
		}
	}
	if err := r.remove(ctx, dirs); err != nil {
		e.log.Warn("cannot remove a run's folder", "execution_id", x.id, "run_dir", dirs.dir, "err", err)
	}
}

// snapshot commits what the agent left uncommitted in its clone, untracked
// files included and ignored ones not, as the run user (plan task A10):
// only commits come back with the fetch. git runs there with the agent's
// own rights, so whatever the agent configured in its clone runs with
// those only (S9). The commit lands on whatever the clone's HEAD is; only
// the run's branch is fetched back, so leftovers on another branch, or a
// detached HEAD, do not come back.
func (r *RunUser) snapshot(ctx context.Context, dirs runDirs, executionID string) error {
	add, staged, commit := git.SnapshotArgs(executionID)
	run := func(args []string) error {
		return r.as(ctx, dirs.home, append([]string{r.Git, "-C", dirs.repo}, args...)...)
	}
	if err := run(add); err != nil {
		return err
	}
	err := run(staged)
	var ee *exec.ExitError
	switch {
	case err == nil:
		return nil // nothing left uncommitted
	case !errors.As(err, &ee) || ee.ExitCode() != 1:
		return err
	}
	return run(commit)
}

// remove deletes the run's folder: as the run user, whose files the agent
// may have made unremovable to the worker, then as the worker, whose seed
// the run user cannot remove.
func (r *RunUser) remove(ctx context.Context, dirs runDirs) error {
	err := r.as(ctx, "", "rm", "-rf", "--", dirs.dir)
	if _, serr := os.Lstat(dirs.dir); errors.Is(serr, fs.ErrNotExist) {
		return nil
	}
	if rerr := os.RemoveAll(dirs.dir); rerr != nil {
		return errors.Join(err, rerr)
	}
	return nil
}
