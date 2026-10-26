//go:build !unix

package files

import (
	"os"
	"os/exec"
)

// killGroup leaves cmd as it is: its context kills git alone, and
// exec.Cmd.WaitDelay bounds the wait for any helper's pipes.
func killGroup(*exec.Cmd) {}

// openNoBlock opens path for reading.
func openNoBlock(path string) (*os.File, error) { return os.Open(path) }

// openDir opens a folder for reading.
func openDir(path string) (*os.File, error) { return os.Open(path) }

// statMeta has no owner to compare here; git's own safe.directory check
// is all there is.
func statMeta(path string, follow bool) (fileMeta, error) {
	stat := os.Lstat
	if follow {
		stat = os.Stat
	}
	fi, err := stat(path)
	if err != nil {
		return fileMeta{}, err
	}
	return fileMeta{mode: fi.Mode().Type() | fi.Mode().Perm()&0o755, mine: true, ownGroup: true}, nil
}
