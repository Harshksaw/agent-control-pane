//go:build unix

package executor

import (
	"errors"

	"golang.org/x/sys/unix"
)

// unlinkBeneath deletes name in the folder root/dirs..., following no link
// below root: a folder the agent swapped for a link is not entered, so
// nothing outside the run's own folder is deleted. A folder or file
// already gone is no error.
func unlinkBeneath(root string, dirs []string, name string) error {
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return notGone(err)
	}
	for _, d := range dirs {
		next, err := unix.Openat(fd, d, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if err != nil {
			return notGone(err)
		}
		fd = next
	}
	defer func() { _ = unix.Close(fd) }()
	return notGone(unix.Unlinkat(fd, name, 0))
}

func notGone(err error) error {
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	return err
}
