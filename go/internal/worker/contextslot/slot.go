package contextslot

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
)

const (
	gitignoreName = ".gitignore"
	partPrefix    = ".upload-"
	partSuffix    = ".part"
)

// slotError is a failure as the control plane is told it. Details are fixed
// text: they name no file, so a page or a log line showing one leaks nothing.
type slotError struct {
	code   workerv1.ContextError_Code
	detail string
}

func (e *slotError) Error() string { return e.detail }

func failure(code workerv1.ContextError_Code, detail string) *slotError {
	return &slotError{code: code, detail: detail}
}

// slot is an open .ro-context/ of a project folder.
type slot struct {
	project string // resolved
	root    *os.Root
	dir     *os.Root
}

func (l *slot) close() {
	_ = l.dir.Close()
	_ = l.root.Close()
}

// resolve finds the project folder a slot may be in: inside the roots, and
// not at or under the runs folder.
func (s *Service) resolve(directory string) (string, *slotError) {
	resolved, err := s.cfg.Roots.ResolvePath(directory)
	switch {
	case errors.Is(err, projects.ErrBadPath), errors.Is(err, projects.ErrOutsideRoot), errors.Is(err, projects.ErrSymlinkLoop):
		return "", failure(workerv1.ContextError_CODE_OUTSIDE_ROOT, "the folder is outside the projects root and the workspace")
	case errors.Is(err, projects.ErrInvalidName):
		return "", failure(workerv1.ContextError_CODE_INVALID_NAME, "the folder's path is not valid UTF-8 or holds a control character")
	case errors.Is(err, fs.ErrPermission):
		return "", failure(workerv1.ContextError_CODE_PERMISSION_DENIED, "the worker's user may not reach the folder")
	case err != nil:
		return "", failure(workerv1.ContextError_CODE_NOT_FOUND, "no such folder")
	}
	for _, dir := range s.cfg.Forbidden {
		if within(resolvedDir(dir), resolved) {
			return "", failure(workerv1.ContextError_CODE_OUTSIDE_ROOT, "this folder belongs to the worker or to a supervised run, and has no context slot")
		}
	}
	// A folder inside .git, or a slot itself, is no project.
	for _, part := range strings.Split(filepath.ToSlash(resolved), "/") {
		if part == ".git" || part == SlotDir {
			return "", failure(workerv1.ContextError_CODE_OUTSIDE_ROOT, "this folder cannot have a context slot")
		}
	}
	fi, err := os.Stat(resolved)
	switch {
	case err != nil:
		return "", diskFailure(err)
	case !fi.IsDir():
		return "", failure(workerv1.ContextError_CODE_NOT_A_DIRECTORY, "not a folder")
	}
	return resolved, nil
}

// resolvedDir is dir, resolved when it exists.
func resolvedDir(dir string) string {
	if dir == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return filepath.Clean(dir)
}

// within reports whether path is dir or below it.
func within(dir, path string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// openSlot opens the slot in project through handles nothing can walk out
// of. With create it makes the folder and its .gitignore if they are missing.
// A slot or a .gitignore that is not what it should be (an agent may plant a
// symlink) is refused, and nothing is written through it.
func openSlot(project string, create bool) (*slot, *slotError) {
	root, err := os.OpenRoot(project)
	if err != nil {
		return nil, diskFailure(err)
	}
	// Looked at again now it is open: a link swapped in since resolve was
	// followed by the open, out of the roots perhaps.
	if serr := checkProject(root, project); serr != nil {
		_ = root.Close()
		return nil, serr
	}
	dir, serr := openSlotDir(root, create)
	if serr != nil {
		_ = root.Close()
		return nil, serr
	}
	l := &slot{project: project, root: root, dir: dir}
	if create {
		if serr := ensureGitignore(dir); serr != nil {
			l.close()
			return nil, serr
		}
	}
	return l, nil
}

// checkProject says whether root is still what project names, with no link
// on the way.
func checkProject(root *os.Root, project string) *slotError {
	opened, oerr := root.Stat(".")
	named, nerr := os.Lstat(project)
	resolved, rerr := filepath.EvalSymlinks(project)
	if oerr != nil || nerr != nil || rerr != nil || resolved != project || !named.IsDir() || !os.SameFile(opened, named) {
		return failure(workerv1.ContextError_CODE_OUTSIDE_ROOT, "the folder changed while the worker was opening it")
	}
	return nil
}

// check says whether the project and slot this holds are still what their
// paths name, so what is linked now lands where the reply will say. An agent
// may have replaced either since they were opened.
func (l *slot) check() *slotError {
	if serr := checkProject(l.root, l.project); serr != nil {
		return serr
	}
	opened, oerr := l.dir.Stat(".")
	named, nerr := l.root.Lstat(SlotDir)
	if oerr != nil || nerr != nil || !named.IsDir() || !os.SameFile(opened, named) {
		return plantedSlot()
	}
	return nil
}

func openSlotDir(root *os.Root, create bool) (*os.Root, *slotError) {
	fi, err := root.Lstat(SlotDir)
	switch {
	case errors.Is(err, fs.ErrNotExist) && create:
		// Another request's folder, if it came first, is checked below.
		if err := root.Mkdir(SlotDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, diskFailure(err)
		}
	case errors.Is(err, fs.ErrNotExist):
		return nil, failure(workerv1.ContextError_CODE_NOT_FOUND, "this folder has no context slot")
	case err != nil:
		return nil, diskFailure(err)
	case !fi.IsDir():
		return nil, plantedSlot()
	}
	dir, err := root.OpenRoot(SlotDir)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil, diskFailure(err)
		}
		return nil, plantedSlot()
	}
	// Looked at again now it is open: a link swapped in since the look above
	// was followed by the open, inside the project at most, but is no slot.
	opened, oerr := dir.Stat(".")
	named, nerr := root.Lstat(SlotDir)
	if oerr != nil || nerr != nil || !named.IsDir() || !os.SameFile(opened, named) {
		_ = dir.Close()
		return nil, plantedSlot()
	}
	// The slot is 0700 whoever made it: a supervised run's user must not
	// reach it (spec §4.7). Failing leaves it as it was, and works no worse.
	if named.Mode().Perm() != 0o700 {
		_ = root.Chmod(SlotDir, 0o700)
	}
	return dir, nil
}

func plantedSlot() *slotError {
	return failure(workerv1.ContextError_CODE_OUTSIDE_ROOT, "the folder's "+SlotDir+" is not a real folder")
}

// ensureGitignore writes the slot's .gitignore if it is missing or empty, so
// the slot never shows in git. It appears whole or not at all: an empty one,
// from a full disk or a killed worker, would ignore nothing, and git add -A
// would commit the owner's files. One with content is left as it is, unless
// it is a link.
func ensureGitignore(dir *os.Root) *slotError {
	fi, err := dir.Lstat(gitignoreName)
	switch {
	case err == nil && fi.Mode().IsRegular() && fi.Size() > 0:
		return nil
	case err == nil && !fi.Mode().IsRegular():
		return failure(workerv1.ContextError_CODE_OUTSIDE_ROOT, "the slot's "+gitignoreName+" is not a regular file")
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return diskFailure(err)
	}
	temp := partPrefix + rand.Text() + partSuffix
	f, err := dir.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return diskFailure(err)
	}
	defer func() { _ = dir.Remove(temp) }()
	_, werr := f.WriteString("*\n")
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return diskFailure(werr)
	}
	if fi != nil { // empty, so nothing of anyone's is lost
		if err := dir.Remove(gitignoreName); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return diskFailure(err)
		}
	}
	if err := dir.Link(temp, gitignoreName); err != nil && !errors.Is(err, fs.ErrExist) {
		return linkFailure(err)
	}
	return nil
}

// checkRoom sweeps part files past partMaxAge and refuses an upload of size
// bytes that would pass the slot's caps. Part files count toward its bytes
// while they stay.
func (l *slot) checkRoom(size uint64) *slotError {
	d, err := l.dir.Open(".")
	if err != nil {
		return diskFailure(err)
	}
	defer func() { _ = d.Close() }()
	count, held := 0, uint64(0)
	full := failure(workerv1.ContextError_CODE_SLOT_FULL, "the context slot is full; delete a file from it first")
	for {
		entries, err := d.ReadDir(256)
		for _, e := range entries {
			if e.Name() == gitignoreName {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue // gone since the listing
			}
			if isPart(e.Name()) && fi.Mode().IsRegular() {
				if time.Since(fi.ModTime()) > partMaxAge {
					if l.dir.Remove(e.Name()) == nil {
						continue
					}
				}
			} else {
				count++
			}
			if fi.Mode().IsRegular() {
				held += uint64(max(fi.Size(), 0))
			}
			// Stopped here: a slot an agent filled costs no more to refuse.
			if count >= MaxSlotFiles || held+size > MaxSlotBytes {
				return full
			}
		}
		if err != nil {
			break // io.EOF, or a listing cut short: judged on what it gave
		}
	}
	return nil
}

// isPart ignores case, as a file system may.
func isPart(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, partPrefix) && strings.HasSuffix(lower, partSuffix)
}

// remove deletes one file from a slot. The name is an entry in the slot, not
// a path, and never its .gitignore or an upload's part file. A slot is not
// created to find it missing.
func (s *Service) remove(directory, name string) *slotError {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || strings.EqualFold(name, gitignoreName) || isPart(name) {
		return failure(workerv1.ContextError_CODE_INVALID_NAME, "not a file in the slot")
	}
	project, serr := s.resolve(directory)
	if serr != nil {
		return serr
	}
	l, serr := openSlot(project, false)
	if serr != nil {
		return serr
	}
	defer l.close()
	fi, err := l.dir.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return failure(workerv1.ContextError_CODE_NOT_FOUND, "no such file in the slot")
	case err != nil:
		return diskFailure(err)
	case fi.IsDir():
		return failure(workerv1.ContextError_CODE_NOT_FOUND, "no such file in the slot")
	}
	if err := l.dir.Remove(name); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return failure(workerv1.ContextError_CODE_NOT_FOUND, "no such file in the slot")
		}
		return diskFailure(err)
	}
	return nil
}

// linkFailure is diskFailure for a hard link: EPERM there means a file system
// without hard links (vfat, exfat), not a folder the user may not write to.
func linkFailure(err error) *slotError {
	if errors.Is(err, syscall.EPERM) {
		return failure(workerv1.ContextError_CODE_FAILED, "this folder's file system has no hard links, which the context slot needs")
	}
	return diskFailure(err)
}

// diskFailure is what the disk's error means to the owner.
func diskFailure(err error) *slotError {
	switch {
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return failure(workerv1.ContextError_CODE_NO_SPACE, "the worker's disk has no room")
	case errors.Is(err, fs.ErrPermission):
		return failure(workerv1.ContextError_CODE_PERMISSION_DENIED, "the worker's user may not write there")
	case errors.Is(err, fs.ErrNotExist):
		return failure(workerv1.ContextError_CODE_NOT_FOUND, "no such folder")
	case errors.Is(err, syscall.ENOTDIR):
		return failure(workerv1.ContextError_CODE_NOT_A_DIRECTORY, "not a folder")
	}
	return failure(workerv1.ContextError_CODE_FAILED, "the worker could not write the file")
}
