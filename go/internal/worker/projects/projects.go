// Package projects decides which folders an agent may be started in from the
// browser, and lists them (D-035). A folder must be inside the projects root
// (RO_PROJECTS_DIR) or be the workspace (RO_WORKSPACE_DIR). The root guards
// against a mistyped path such as "/" or "/etc", not against the agent, which
// can read anything its user can.
//
// Every path is compared after resolving symlinks, so a link cannot make one
// folder look like two.
package projects

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrBadDirectory means a folder is missing, not a directory, malformed, or
// outside the root.
var ErrBadDirectory = errors.New("not a folder agents may run in")

// Errors from ResolvePath. Their messages hold no path: the file browser
// never logs one (D-047).
var (
	// ErrBadPath means a path is neither absolute nor starts with "~/".
	ErrBadPath = errors.New("the path must be absolute or start with ~/")
	// ErrNotFound means nothing is at a path: it is missing, or a symlink on
	// the way is broken or loops.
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

// MaxListed bounds the project list sent to the browser.
const MaxListed = 200

// listDepth is how far below the root List looks: ~/projects/shop-api is two
// levels below the home directory.
const listDepth = 2

// Roots holds the resolved root and workspace.
type Roots struct {
	root      string
	workspace string
}

// New resolves root and workspace. root must be an existing directory;
// workspace may be empty.
func New(root, workspace string) (Roots, error) {
	r, err := resolveDir(root)
	if err != nil {
		return Roots{}, fmt.Errorf("projects root: %w", err)
	}
	out := Roots{root: r}
	if workspace != "" {
		if out.workspace, err = resolveDir(workspace); err != nil {
			return Roots{}, fmt.Errorf("workspace: %w", err)
		}
	}
	return out, nil
}

// Root returns the resolved projects root.
func (r Roots) Root() string { return r.root }

// Resolve checks dir and returns its resolved absolute path. dir is absolute
// or starts with "~/", which means the home directory of the user running
// the worker.
func (r Roots) Resolve(dir string) (string, error) {
	if dir == "" || strings.ContainsFunc(dir, isControl) {
		return "", fmt.Errorf("%w: %q", ErrBadDirectory, dir)
	}
	expanded, err := expandHome(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %q: no home directory: %w", ErrBadDirectory, dir, err)
	}
	dir = expanded
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%w: %q is not absolute and does not start with ~/", ErrBadDirectory, dir)
	}
	resolved, err := resolveDir(dir)
	if err != nil {
		return "", err
	}
	if resolved == r.workspace || within(r.root, resolved) {
		return resolved, nil
	}
	return "", fmt.Errorf("%w: %s is outside %s", ErrBadDirectory, resolved, r.root)
}

// ResolvePath checks a path the file browser asked for (D-047) and returns
// it resolved: absolute, clean, with every symlink followed. It is Resolve
// without the directory requirement, and it allows anything inside the
// workspace as well as inside the root. path is absolute or starts with
// "~/".
//
// It refuses a resolved path that is not valid UTF-8, which no protocol
// string can carry, or that holds a control character (ErrInvalidName): the
// file browser lists such names mangled and flagged, and none can be opened.
//
// The error is ErrBadPath, ErrNotFound, ErrOutsideRoot, ErrInvalidName, or
// fs.ErrPermission when the worker's user may not look inside a folder on
// the way.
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
// user running the worker, and returns any other path unchanged.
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

// Overlaps reports whether two resolved folders are the same, or one is
// inside the other: two agents in them would edit the same files.
func Overlaps(a, b string) bool {
	return within(a, b) || within(b, a)
}

// Project is one folder the browser may offer.
type Project struct {
	Path string // resolved, absolute
	Git  bool   // the folder is a git repository
}

// List returns the folders below the root, to listDepth levels, and the
// workspace. Hidden folders, node_modules and symlinks are skipped, and a git
// repository is listed but not descended into. Git repositories come first.
// truncated reports that more than MaxListed were found. Unreadable folders
// are skipped.
func (r Roots) List() (list []Project, truncated bool) {
	seen := map[string]bool{}
	add := func(p Project) {
		if !seen[p.Path] {
			seen[p.Path] = true
			list = append(list, p)
		}
	}
	if r.workspace != "" {
		add(Project{Path: r.workspace, Git: isRepo(r.workspace)})
	}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" {
				continue // e.IsDir is false for a symlink
			}
			path := filepath.Join(dir, name)
			git := isRepo(path)
			add(Project{Path: path, Git: git})
			if !git && depth < listDepth {
				walk(path, depth+1)
			}
		}
	}
	walk(r.root, 1)
	head := 0
	if r.workspace != "" {
		head = 1 // the workspace stays first
	}
	slices.SortStableFunc(list[head:], func(a, b Project) int {
		if a.Git != b.Git {
			if a.Git {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Path, b.Path)
	})
	if len(list) > MaxListed {
		return list[:MaxListed], true
	}
	return list, false
}

func resolveDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %q: %w", ErrBadDirectory, dir, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%w: %q: %w", ErrBadDirectory, dir, err)
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%w: %s is not a directory", ErrBadDirectory, resolved)
	}
	return resolved, nil
}

// within reports whether path is parent or inside it. Both are clean and
// absolute.
func within(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

func isRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }
