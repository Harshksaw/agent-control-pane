//go:build unix

package files

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// killGroup runs cmd in its own process group and kills the whole group
// when its context ends, so helpers git started (a submodule's status, a
// filter) cannot keep the request waiting on pipes they hold open.
func killGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

// openNoBlock opens a file for reading without waiting and without
// following a symlink: a fifo swapped in after the path was resolved must
// not hang the request, and a link swapped in must not lead out of the
// root (ELOOP).
func openNoBlock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}

// openDir opens a folder for reading its entries, refusing anything that
// is not a folder (ENOTDIR) and a symlink swapped in after the path was
// resolved (ELOOP).
func openDir(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
}

// statMeta stats path for the repository ownership check: with stat,
// following symlinks as git does, when follow is set, else with lstat.
func statMeta(path string, follow bool) (fileMeta, error) {
	stat := os.Lstat
	if follow {
		stat = os.Stat
	}
	fi, err := stat(path)
	if err != nil {
		return fileMeta{}, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileMeta{}, errors.New("no owner")
	}
	return fileMeta{
		mode:     fi.Mode(),
		mine:     int(st.Uid) == os.Getuid(),
		ownGroup: int(st.Gid) == os.Getgid(),
	}, nil
}
