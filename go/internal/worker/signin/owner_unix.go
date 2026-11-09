//go:build unix

package signin

import (
	"io/fs"
	"syscall"
)

// fileOwner is the uid that owns fi's file; ok is false where that is not
// known.
func fileOwner(fi fs.FileInfo) (uid int, ok bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
