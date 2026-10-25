package projects

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Errors from ResolvePath. Their messages hold no path: the file browser
// never logs one (D-047).
var (
	// ErrBadPath means a path is neither absolute nor starts with "~/", or
	// holds a NUL byte.
	ErrBadPath = errors.New("the path must be absolute or start with ~/")
	// ErrNotFound means nothing is at a path: it is missing, a file stands
	// where a folder should be, or a symlink on the way is broken or loops.
	ErrNotFound = errors.New("no such file or folder")
	// ErrOutsideRoot means a path resolves outside the projects root and the
	// workspace.
	ErrOutsideRoot = errors.New("outside the projects root and the workspace")
	// ErrInvalidName means a path resolves to a name that is not valid UTF-8,
	// which no protocol string can carry, or that holds a control character.
	// The file browser lists such names mangled and flagged; none can be
	// opened.
	ErrInvalidName = errors.New("the path resolves to a name that is not valid UTF-8 or holds a control character")
)

// ResolvePath checks a path the file browser asked for (D-047) and returns
// it resolved: absolute, clean, with every symlink followed. It is Resolve
// without the directory requirement, and it allows anything inside the
// workspace as well as inside the root. path is absolute or starts with
// "~/", which means the home directory of the user running the worker.
//
// The error is ErrBadPath, ErrNotFound, ErrOutsideRoot, ErrInvalidName, or
// fs.ErrPermission when the worker's user may not look inside a folder on
// the way. A path that resolves outside is ErrOutsideRoot before its name is
// looked at, so nothing about it is told.
func (r Roots) ResolvePath(path string) (string, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return "", ErrBadPath
	}
	expanded, err := expandHome(path)
	if err != nil || !filepath.IsAbs(expanded) {
		return "", ErrBadPath
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(expanded))
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "", fs.ErrPermission
	case err != nil:
		return "", ErrNotFound
	case !r.contains(resolved):
		return "", ErrOutsideRoot
	case !utf8.ValidString(resolved) || strings.ContainsFunc(resolved, unicode.IsControl):
		return "", ErrInvalidName
	}
	return resolved, nil
}

// Parent returns the folder above resolved, a path ResolvePath returned,
// while that folder is still inside the root or the workspace. At the top
// it returns "": for the root, for the workspace when it lies outside the
// root, and for "/".
func (r Roots) Parent(resolved string) string {
	up := filepath.Dir(resolved)
	if up == resolved || !r.contains(up) {
		return ""
	}
	return up
}

// contains reports whether resolved is inside the root or the workspace, or
// is one of them.
func (r Roots) contains(resolved string) bool {
	return within(r.root, resolved) || r.workspace != "" && within(r.workspace, resolved)
}

// expandHome turns "~" and "~/..." into a path in the home directory of the
// user running the worker, and returns any other path unchanged. "~user/..."
// is not expanded, so it is not absolute.
func expandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, strings.TrimPrefix(path[1:], "/")), nil
}
