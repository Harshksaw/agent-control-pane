package files

import (
	"errors"

	"golang.org/x/sys/unix"
)

// lgetxattr reads an extended attribute without following a symlink. A
// test replaces it, to see an error no file system gives on demand.
var lgetxattr = unix.Lgetxattr

// hasACL reports whether path, not followed if a symlink, has a POSIX
// access ACL (D-050). With one, the mode's group bits are the ACL's mask,
// so a group-write bit may stand for a named user's write. No such
// attribute, or a file system without them, is no ACL; any other error is
// returned, and the path is then refused.
func hasACL(path string) (bool, error) {
	_, err := lgetxattr(path, "system.posix_acl_access", nil)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, unix.ENODATA), errors.Is(err, unix.ENOTSUP), errors.Is(err, unix.EOPNOTSUPP):
		return false, nil
	}
	return false, err
}
