//go:build !unix

package runuser

import "io/fs"

// owner cannot tell who owns fi here; Setup then refuses.
func owner(fs.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }
