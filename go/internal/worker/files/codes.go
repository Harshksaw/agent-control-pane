package files

import (
	"errors"
	"io/fs"
	"os"
	"syscall"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/worker/projects"
)

var (
	errNotDirectory = errors.New("not a folder")
	errNotFile      = errors.New("not a regular file")
)

// codeFor maps an error to the code and detail sent to the control plane.
// Details are fixed text: they never hold a path, so a log line or a page
// that shows one cannot leak a name.
func codeFor(err error) (workerv1.FilesError_Code, string) {
	switch {
	case errors.Is(err, projects.ErrBadPath):
		// The control plane checks this itself (422 invalid_path); the
		// protocol has no code of its own for it.
		return workerv1.FilesError_CODE_OUTSIDE_ROOT, "the path must be absolute or start with ~/"
	case errors.Is(err, projects.ErrOutsideRoot), errors.Is(err, syscall.ELOOP):
		// ELOOP: the open met a symlink where the resolved path had none,
		// swapped in since; as with a link leading out, it is not followed.
		return workerv1.FilesError_CODE_OUTSIDE_ROOT, "the path is outside the projects root and the workspace"
	case errors.Is(err, projects.ErrInvalidName):
		return workerv1.FilesError_CODE_INVALID_NAME, "the path resolves to a name that is not valid UTF-8 or holds a control character"
	case errors.Is(err, projects.ErrNotFound), errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return workerv1.FilesError_CODE_NOT_FOUND, "no such file or folder"
	case errors.Is(err, fs.ErrPermission):
		return workerv1.FilesError_CODE_PERMISSION_DENIED, "the worker's user may not read it"
	case errors.Is(err, errNotDirectory):
		return workerv1.FilesError_CODE_NOT_A_DIRECTORY, "not a folder"
	case errors.Is(err, errNotFile):
		return workerv1.FilesError_CODE_NOT_A_FILE, "not a regular file"
	}
	return workerv1.FilesError_CODE_FAILED, "the worker could not read it"
}

// swapped looks again at a resolved path whose open failed with ELOOP or
// ENOTDIR (spec §4.2, "Opening"). A symlink there, swapped in after the
// path was resolved, or an lstat that itself meets a loop, is refused as
// ELOOP (CODE_OUTSIDE_ROOT): Linux answers ENOTDIR, not ELOOP, for a
// symlink opened with O_DIRECTORY|O_NOFOLLOW. Any other ENOTDIR is "not a
// folder". Other errors are returned as they are.
func swapped(path string, err error) error {
	if !errors.Is(err, syscall.ELOOP) && !errors.Is(err, syscall.ENOTDIR) {
		return err
	}
	fi, lerr := os.Lstat(path)
	if lerr == nil && fi.Mode()&fs.ModeSymlink != 0 || errors.Is(lerr, syscall.ELOOP) {
		return syscall.ELOOP
	}
	if errors.Is(err, syscall.ENOTDIR) {
		return errNotDirectory
	}
	return err
}

// lstatResolved lstats a path that ResolvePath returned. A symlink there
// was swapped in since resolving, and is refused as ELOOP
// (CODE_OUTSIDE_ROOT), as the open would refuse it.
func (s *Service) lstatResolved(path string) (fs.FileInfo, error) {
	if s.resolvedHook != nil {
		s.resolvedHook(path)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return nil, syscall.ELOOP
	}
	return fi, nil
}
