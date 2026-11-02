// Package runuser sets up the run user that supervised agents run as
// (D-049, spec docs/superpowers/specs/2026-10-25-credential-boundary-design.md
// §5.1): the user ro-run, its group ro-runs, the runs root, and the one
// sudoers line that lets the worker's user act as ro-run, never as root.
//
// Setup runs as root, once: from install.sh when it is run as root, or by
// hand as `sudo ro-worker setup-run-user`. It is safe to run again. Check
// runs in the worker, as its user, and says whether supervised agents can
// run as the run user here.
package runuser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	// User is the run user, and Group its primary group. The worker's user
	// is a member of Group too, so that the runs root's setgid holds (S6).
	User  = "ro-run"
	Group = "ro-runs"
	// SudoersDir holds the sudoers file, named for the worker's user.
	SudoersDir = "/etc/sudoers.d"
)

// privileged are groups that would give the run user the host: it must be
// in none of them.
var privileged = []string{"root", "sudo", "wheel", "admin", "adm", "docker", "lxd", "libvirt", "disk", "shadow", "systemd-journal"}

// Config is what Setup sets up.
type Config struct {
	// WorkerUser runs ro-worker: the user that may act as the run user.
	WorkerUser string
	// RunsDir is the runs root (RO_RUNS_DIR): owned by WorkerUser, group
	// Group, mode 2770.
	RunsDir string
	// SudoersDir is where the sudoers file goes; empty is SudoersDir.
	SudoersDir string
}

// Host is what Setup does to the machine. System is the real one; tests
// replace it.
type Host struct {
	LookupUser  func(name string) (*user.User, error)
	LookupGroup func(name string) (*user.Group, error)
	GroupIDs    func(u *user.User) ([]string, error)
	// Run runs a command and returns its combined output.
	Run   func(ctx context.Context, name string, args ...string) ([]byte, error)
	Chown func(path string, uid, gid int) error
	// UID and Groups are this process's user and groups, for Check: the
	// groups it runs with, not those /etc/group lists, which a running
	// process only gets in a new session.
	UID    func() int
	Groups func() ([]int, error)
	// RootUID owns the folders above the runs root: 0, but for tests.
	RootUID int
	// top, for tests, is a folder whose own path is not checked: the
	// checks start below it.
	top string
}

// System is the machine Setup runs on.
func System() Host {
	return Host{
		LookupUser:  user.Lookup,
		LookupGroup: user.LookupGroup,
		GroupIDs:    (*user.User).GroupIds,
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		},
		Chown:  os.Chown,
		UID:    os.Getuid,
		Groups: processGroups,
	}
}

// processGroups returns this process's primary and supplementary groups.
func processGroups() ([]int, error) {
	ids, err := os.Getgroups()
	if err != nil {
		return nil, err
	}
	return append(ids, os.Getgid()), nil
}

// Report is what Setup did and what is left to do.
type Report struct {
	// Done lists each change, in order; empty when everything was in place.
	Done []string
	// GroupAdded means the worker's user joined Group just now. Its running
	// processes do not have the group until its session starts again.
	GroupAdded bool
}

// Setup creates what is missing and checks what exists. It refuses, and
// changes nothing more, when something in place would weaken the boundary:
// a run user that is root, the worker's user, or in a privileged group; a
// runs root owned by another user, or under a folder others may write.
func Setup(ctx context.Context, h Host, cfg Config) (Report, error) {
	var r Report
	if cfg.SudoersDir == "" {
		cfg.SudoersDir = SudoersDir
	}
	if !plainName(cfg.WorkerUser) || cfg.WorkerUser == User {
		return r, fmt.Errorf("the worker's user must be a plain user name other than %s, got %q", User, cfg.WorkerUser)
	}
	if !filepath.IsAbs(cfg.RunsDir) || filepath.Clean(cfg.RunsDir) != cfg.RunsDir || cfg.RunsDir == "/" {
		return r, fmt.Errorf("the runs folder must be a clean absolute path, got %q", cfg.RunsDir)
	}
	worker, err := h.LookupUser(cfg.WorkerUser)
	if err != nil {
		return r, fmt.Errorf("the worker's user %s: %w", cfg.WorkerUser, err)
	}
	if worker.Uid == "0" {
		return r, fmt.Errorf("the worker's user %s is root; the worker never runs as root", cfg.WorkerUser)
	}

	group, err := h.LookupGroup(Group)
	if errors.As(err, new(user.UnknownGroupError)) {
		if err := h.run(ctx, "groupadd", "--system", Group); err != nil {
			return r, err
		}
		r.Done = append(r.Done, "created the group "+Group)
		group, err = h.LookupGroup(Group)
	}
	if err != nil {
		return r, fmt.Errorf("the group %s: %w", Group, err)
	}
	if group.Gid == "0" {
		return r, fmt.Errorf("the group %s is root's group", Group)
	}

	run, err := h.LookupUser(User)
	if errors.As(err, new(user.UnknownUserError)) {
		// No home and no login shell: sudo runs the agent with the run's own
		// HOME, and nobody logs in as ro-run.
		if err := h.run(ctx, "useradd", "--system", "--gid", Group, "--no-create-home",
			"--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin",
			"--comment", "Run Control supervised runs", User); err != nil {
			return r, err
		}
		r.Done = append(r.Done, "created the user "+User+" (no sudo, no login)")
		run, err = h.LookupUser(User)
	}
	if err != nil {
		return r, fmt.Errorf("the user %s: %w", User, err)
	}
	switch {
	case run.Uid == "0":
		return r, fmt.Errorf("the user %s is root", User)
	case run.Uid == worker.Uid:
		return r, fmt.Errorf("the user %s is the worker's user", User)
	case run.Gid != group.Gid:
		return r, fmt.Errorf("the user %s's primary group is not %s", User, Group)
	}
	if bad, err := h.privilegedGroups(run); err != nil {
		return r, err
	} else if len(bad) > 0 {
		return r, fmt.Errorf("the user %s is in %s, which would give it the machine; remove it from them (e.g. gpasswd -d %s %s) and run this again",
			User, strings.Join(bad, ", "), User, bad[0])
	}

	// The runs folder first: it is the step that refuses a second worker
	// user on this machine, before that user's groups change.
	wuid, _ := strconv.Atoi(worker.Uid)
	gid, _ := strconv.Atoi(group.Gid)
	made, err := h.runsDir(cfg.RunsDir, wuid, gid)
	if err != nil {
		return r, err
	}
	if made != "" {
		r.Done = append(r.Done, made)
	}

	ids, err := h.GroupIDs(worker)
	if err != nil {
		return r, fmt.Errorf("the groups of %s: %w", cfg.WorkerUser, err)
	}
	if !slices.Contains(ids, group.Gid) {
		if err := h.run(ctx, "usermod", "--append", "--groups", Group, cfg.WorkerUser); err != nil {
			return r, err
		}
		r.Done = append(r.Done, "added "+cfg.WorkerUser+" to the group "+Group)
		r.GroupAdded = true
	}

	wrote, err := h.sudoers(ctx, cfg)
	if err != nil {
		return r, err
	}
	if wrote {
		r.Done = append(r.Done, "allowed "+cfg.WorkerUser+" to run commands as "+User+", never as root ("+sudoersPath(cfg)+")")
	}

	// The whole path, as the worker will take it.
	if err := h.run(ctx, "runuser", "-u", cfg.WorkerUser, "--", "sudo", "-n", "-u", User, "-g", Group, "--", "true"); err != nil {
		return r, fmt.Errorf("%s cannot run commands as %s: %w", cfg.WorkerUser, User, err)
	}
	return r, nil
}

func (h Host) run(ctx context.Context, name string, args ...string) error {
	out, err := h.Run(ctx, name, args...)
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%s: %w: %s", name, err, msg)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// privilegedGroups lists the privileged groups u is in.
func (h Host) privilegedGroups(u *user.User) ([]string, error) {
	ids, err := h.GroupIDs(u)
	if err != nil {
		return nil, fmt.Errorf("the groups of %s: %w", u.Username, err)
	}
	var bad []string
	for _, name := range privileged {
		g, err := h.LookupGroup(name)
		if err != nil {
			continue // the machine has no such group
		}
		if slices.Contains(ids, g.Gid) {
			bad = append(bad, name)
		}
	}
	return bad, nil
}

// runsDir creates the runs root, or checks the one in place, and gives it
// to the worker's user and the run group, mode 2770. Root changes the
// owner of this path, so it must not lead anywhere else: every folder above
// it must be root's and writable by no one else, and the root itself a real
// folder of root's or the worker's. It returns what it changed, if
// anything.
func (h Host) runsDir(dir string, wuid, gid int) (string, error) {
	if err := h.checkAbove(dir, true); err != nil {
		return "", err
	}
	const mode = fs.ModeSetgid | 0o770
	fi, err := os.Lstat(dir)
	made := false
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(dir, 0o700); err != nil {
			return "", fmt.Errorf("create %s: %w", dir, err)
		}
		made = true
	case err != nil:
		return "", err
	case !fi.IsDir():
		return "", fmt.Errorf("the runs folder %s is not a folder", dir)
	default:
		uid, g, ok := owner(fi)
		if !ok || (uid != h.RootUID && uid != wuid) {
			return "", fmt.Errorf("the runs folder %s belongs to another user; choose another with --runs-dir", dir)
		}
		if uid == wuid && g == gid && fi.Mode()&(fs.ModeSetgid|fs.ModePerm) == mode {
			return "", nil
		}
	}
	if err := h.Chown(dir, wuid, gid); err != nil {
		return "", fmt.Errorf("give %s to the worker's user: %w", dir, err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		return "", fmt.Errorf("chmod %s: %w", dir, err)
	}
	if made {
		return "created the runs folder " + dir + " (2770, group " + Group + ")", nil
	}
	return "set the runs folder " + dir + " to the worker's user, group " + Group + ", 2770", nil
}

// checkAbove checks that every folder above dir is root's and writable by no
// one else, so that dir cannot be swapped for another path. With create, a
// missing folder is made, 0755 whatever the umask.
func (h Host) checkAbove(dir string, create bool) error {
	for _, d := range above(dir) {
		if h.top != "" && !strings.HasPrefix(d, h.top+string(filepath.Separator)) {
			continue
		}
		fi, err := os.Lstat(d)
		if create && errors.Is(err, fs.ErrNotExist) {
			// The worker's user goes through it.
			err := os.Mkdir(d, 0o755)
			if err == nil {
				err = os.Chmod(d, 0o755)
			}
			if err != nil {
				return fmt.Errorf("create %s: %w", d, err)
			}
			continue
		}
		if err != nil {
			return err
		}
		uid, _, ok := owner(fi)
		if !fi.IsDir() || !ok || uid != h.RootUID || fi.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("the runs folder %s must sit in folders only root can write; %s is not one (choose another with --runs-dir)", dir, d)
		}
	}
	return nil
}

// above returns the folders from / down to dir's parent.
func above(dir string) []string {
	var out []string
	for d := filepath.Dir(dir); ; d = filepath.Dir(d) {
		out = append(out, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	slices.Reverse(out)
	return out
}

func sudoersPath(cfg Config) string {
	// sudo skips files in sudoers.d whose names hold a "." or end in "~".
	return filepath.Join(cfg.SudoersDir, User+"-"+cfg.WorkerUser)
}

// sudoersRule is the whole sudoers file: the worker's user may run any
// command as the run user and its group, and nothing as anyone else.
func sudoersRule(workerUser string) []byte {
	return []byte("# Run Control (D-049): " + workerUser + " runs supervised agents as " + User + ".\n" +
		"# It may act as " + User + " only, never as root.\n" +
		workerUser + " ALL=(" + User + ":" + Group + ") NOPASSWD: ALL\n")
}

// sudoers writes the sudoers file unless it is already right, checked by
// visudo before it takes effect. It reports whether it wrote.
func (h Host) sudoers(ctx context.Context, cfg Config) (bool, error) {
	path := sudoersPath(cfg)
	want := sudoersRule(cfg.WorkerUser)
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm() == 0o440 {
		if got, err := os.ReadFile(path); err == nil && bytes.Equal(got, want) {
			return false, nil
		}
	}
	tmp := filepath.Join(cfg.SudoersDir, "."+User+"-"+cfg.WorkerUser+".new")
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o440)
	if err != nil {
		return false, fmt.Errorf("write the sudoers file: %w", err)
	}
	_, err = f.Write(want)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = h.run(ctx, "visudo", "-c", "-q", "-f", tmp)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("the sudoers file %s: %w", path, err)
	}
	return true, nil
}

// plainName reports whether s is a user name that needs no quoting in
// sudoers or a shell: lower-case letters, digits, "_" and "-", not leading
// with "-".
func plainName(s string) bool {
	if s == "" || len(s) > 32 || s[0] == '-' || s == "root" {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}
