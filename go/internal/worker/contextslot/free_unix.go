//go:build unix

package contextslot

import "syscall"

// freeBytes is the disk free to the worker's user where path is.
func freeBytes(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return uint64(st.Bavail) * uint64(st.Bsize), true //nolint:gosec,unconvert // the fields' types differ by platform
}
