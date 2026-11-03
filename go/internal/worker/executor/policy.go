package executor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Harshksaw/agent-control-pane/go/internal/domain/approval"
)

// Classify decides a tool call under policy p on this host. The approval
// policy is pure and compares paths as written, so a symlink committed in
// the worktree could make a path outside it look inside. Classify first
// resolves, on this host, the worktree and every path the call names, and
// then lets the policy decide on where they lead:
//
//   - every symlink on the way is followed, and a `..` after one steps out
//     of where the link led, as the kernel does;
//   - a path that does not exist yet (a file the agent will create) is
//     placed by its deepest existing ancestor;
//   - a path that cannot be resolved (a dangling or looping link, a `..`
//     after a missing directory, an unreadable directory) is passed to the
//     policy as "", which is never inside, so it goes to a human;
//   - a path written with `..` is also checked as an adapter that cleans it
//     first would open it, and both must be inside;
//   - a path a tool may expand (approval.MayExpand: a leading ~, a $), or
//     one longer than the kernel accepts, is passed as "" too.
//
// Relative paths are taken from the worktree, the session's cwd. The policy
// stays advisory on the host (package approval): a link the agent swaps in
// after this check, or a hard link, is not seen.
//
// Every permission request an agent makes is decided through it
// (approvals.go), never through approval.Policy.Classify directly.
func Classify(p approval.Policy, c approval.ToolCall) approval.Verdict {
	resolved := p
	resolved.Worktree = ""
	if filepath.IsAbs(p.Worktree) {
		if root, err := filepath.EvalSymlinks(p.Worktree); err == nil {
			resolved.Worktree = root
		}
	}
	call := c
	call.Paths = nil
	for _, path := range c.Paths {
		call.Paths = append(call.Paths, hostPaths(p.Worktree, path)...)
	}
	return resolved.Classify(call)
}

// maxPath is the kernel's PATH_MAX. Nothing longer can be opened, and
// resolving costs grow with a path's length, so a longer one is not
// resolved at all.
const maxPath = 4096

// hostPaths returns where path leads on this host: as the kernel walks it,
// and, if that differs, as written after a lexical clean. It returns [""]
// if either cannot be resolved. A path a tool may expand is checked here,
// as written: once joined to the worktree, its ~ no longer leads.
func hostPaths(worktree, path string) []string {
	if path == "" || len(path) > maxPath || approval.MayExpand(path) ||
		(!filepath.IsAbs(path) && !filepath.IsAbs(worktree)) {
		return []string{""}
	}
	if !filepath.IsAbs(path) {
		path = worktree + string(filepath.Separator) + path // not Join: that cleans
	}
	walked, err := resolvePath(path)
	if err != nil {
		return []string{""}
	}
	clean := filepath.Clean(path)
	if clean == path {
		return []string{walked}
	}
	cleaned, err := resolvePath(clean)
	if err != nil {
		return []string{""}
	}
	return []string{walked, cleaned}
}

// resolvePath resolves an absolute path one component at a time, as the
// kernel does: a symlink is replaced by where it leads, and `..` steps up
// from there. Past the deepest existing ancestor the rest is appended as
// written; a `..` there cannot be placed, and is an error.
func resolvePath(path string) (string, error) {
	sep := string(filepath.Separator)
	out, missing := sep, false
	for _, part := range strings.Split(path, sep) {
		switch part {
		case "", ".":
			continue
		case "..":
			if missing {
				return "", fmt.Errorf("%s: .. after a directory that does not exist", path)
			}
			out = filepath.Dir(out)
			continue
		}
		next := filepath.Join(out, part)
		if missing {
			out = next
			continue
		}
		fi, err := os.Lstat(next)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			missing, out = true, next
		case err != nil:
			return "", err
		case fi.Mode()&fs.ModeSymlink != 0:
			// out is already free of links, so this resolves only next's
			// own link, wherever it leads. A dangling link is an error: a
			// write through it would create its target.
			if out, err = filepath.EvalSymlinks(next); err != nil {
				return "", err
			}
		default:
			out = next
		}
	}
	return out, nil
}
