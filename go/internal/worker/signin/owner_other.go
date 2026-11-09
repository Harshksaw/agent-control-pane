//go:build !unix

package signin

import "io/fs"

// fileOwner is not known here: files have no uid.
func fileOwner(fs.FileInfo) (uid int, ok bool) { return 0, false }
