package files

import (
	"encoding/binary"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// grantNobody gives the user nobody (65534) rwx on path through a POSIX
// access ACL: with setfacl when it is installed, else by writing the
// attribute as the kernel stores it. It skips the test where the file
// system has no ACLs.
func grantNobody(t *testing.T, path string) {
	t.Helper()
	if setfacl, err := exec.LookPath("setfacl"); err == nil {
		if out, err := exec.Command(setfacl, "-m", "u:65534:rwx", path).CombinedOutput(); err != nil {
			t.Skipf("setfacl: %v %s", err, out)
		}
		return
	}
	// struct posix_acl_xattr_header, then one entry per tag in order:
	// user::rwx, user:65534:rwx, group::r-x, mask::rwx, other::r-x.
	const undefined = 0xffffffff
	b := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range []struct {
		tag, perm uint16
		id        uint32
	}{{0x01, 7, undefined}, {0x02, 7, 65534}, {0x04, 5, undefined}, {0x10, 7, undefined}, {0x20, 5, undefined}} {
		b = binary.LittleEndian.AppendUint16(b, e.tag)
		b = binary.LittleEndian.AppendUint16(b, e.perm)
		b = binary.LittleEndian.AppendUint32(b, e.id)
	}
	if err := unix.Lsetxattr(path, "system.posix_acl_access", b, 0); err != nil {
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) {
			t.Skip("this file system has no POSIX ACLs")
		}
		t.Fatal(err)
	}
}

// A real ACL on a folder above: its mode reads 0775 under the worker's
// private group, which the group rule alone would accept, but a named
// user holds the write. git is unavailable.
func TestGitRefusesAFolderAboveWithARealACL(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "acl", "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	chmod(t, filepath.Dir(repo), 0o755)
	grantNobody(t, filepath.Dir(repo))
	if m, err := statMeta(filepath.Dir(repo)); err != nil || m.mode.Perm() != 0o775 || !m.acl {
		t.Fatalf("after the ACL: %v %v; want mode 0775 with an ACL", m, err)
	}
	git, calls := gitLogger(t)
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
	markers := hostile(t, repo)
	refused(t, s, p, calls, markers, repo)
}

// An error reading a path's ACL, other than "no ACL" or "no ACLs on this
// file system", refuses the path: git is unavailable.
func TestGitRefusesAPathWhoseACLCannotBeRead(t *testing.T) {
	root, workspace := testTree(t)
	repo := filepath.Join(root, "eio", "repo")
	newRepo(t, repo, map[string]string{"a": "a\n"})
	real := lgetxattr
	t.Cleanup(func() { lgetxattr = real })
	lgetxattr = func(path, attr string, dest []byte) (int, error) {
		if path == filepath.Dir(repo) {
			return 0, unix.EIO
		}
		return real(path, attr, dest)
	}
	git, calls := gitLogger(t)
	s, p := newService(t, Config{Roots: roots(t, root, workspace), Git: git})
	markers := hostile(t, repo)
	refused(t, s, p, calls, markers, repo)
}
