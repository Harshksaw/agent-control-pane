package runuser

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Check is the worker's self-check (spec §5.5): it says whether this
// process, as it runs now, can run supervised agents as the run user with
// the runs root runsDir, entering it through sudo at the path sudo. It
// changes nothing. The error says what is missing and how to fix it.
//
// It checks, in order: the run user and its group, as Setup leaves them
// (not root, not this process's user, in no privileged group); that this
// process has the group (S6), which a running worker gets only in a new
// session; that the runs root is a real folder of this user's, group
// Group, mode 2770, below folders only root can write; and that sudo lets
// it act as the run user without a password.
func Check(ctx context.Context, h Host, runsDir, sudo string) error {
	const fix = "run `sudo ro-worker setup-run-user`"
	if !filepath.IsAbs(runsDir) || filepath.Clean(runsDir) != runsDir || runsDir == "/" {
		return fmt.Errorf("the runs folder must be a clean absolute path, got %q", runsDir)
	}
	group, err := h.LookupGroup(Group)
	if err != nil {
		return fmt.Errorf("the group %s: %w (%s)", Group, err, fix)
	}
	run, err := h.LookupUser(User)
	if err != nil {
		return fmt.Errorf("the user %s: %w (%s)", User, err, fix)
	}
	uid := h.UID()
	switch {
	case group.Gid == "0":
		return fmt.Errorf("the group %s is root's group", Group)
	case run.Uid == "0":
		return fmt.Errorf("the user %s is root", User)
	case run.Uid == strconv.Itoa(uid):
		return fmt.Errorf("the user %s is the worker's own user", User)
	case run.Gid != group.Gid:
		return fmt.Errorf("the user %s's primary group is not %s", User, Group)
	}
	if bad, err := h.privilegedGroups(run); err != nil {
		return err
	} else if len(bad) > 0 {
		return fmt.Errorf("the user %s is in %s, which would give it the machine", User, strings.Join(bad, ", "))
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return fmt.Errorf("the group %s has gid %q", Group, group.Gid)
	}
	ids, err := h.Groups()
	if err != nil {
		return fmt.Errorf("this process's groups: %w", err)
	}
	if !slices.Contains(ids, gid) {
		return fmt.Errorf("the worker is not in the group %s yet: it joined after this session started; restart the worker's session (reboot, or `sudo systemctl restart user@%d`)", Group, uid)
	}

	if err := h.checkAbove(runsDir, false); err != nil {
		return err
	}
	fi, err := os.Lstat(runsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the runs folder %s does not exist (%s)", runsDir, fix)
	}
	if err != nil {
		return err
	}
	const mode = fs.ModeSetgid | 0o770
	owner, g, ok := owner(fi)
	switch {
	case !fi.IsDir():
		return fmt.Errorf("the runs folder %s is not a folder", runsDir)
	case !ok || owner != uid || g != gid:
		return fmt.Errorf("the runs folder %s must belong to the worker's user and the group %s (%s)", runsDir, Group, fix)
	case fi.Mode()&(fs.ModeSetgid|fs.ModeSticky|fs.ModePerm) != mode:
		return fmt.Errorf("the runs folder %s must have mode 2770, has %s (%s)", runsDir, fi.Mode(), fix)
	}

	if out, err := h.Run(ctx, sudo, "-n", "-u", User, "-g", Group, "--", "true"); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("sudo does not let the worker act as %s: %s (%s)", User, msg, fix)
	}
	return nil
}
