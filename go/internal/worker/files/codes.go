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
	case errors.Is(err, projects.ErrOutsideRoot):
		return workerv1.FilesError_CODE_OUTSIDE_ROOT, "the path is outside the projects root and the workspace"
	case errors.Is(err, projects.ErrInvalidName):
		return workerv1.FilesError_CODE_INVALID_NAME, "the path resolves to a name that is not valid UTF-8"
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

// openNoBlock opens path for reading without waiting: a fifo swapped in
// after the type was checked must not hang the request.
func openNoBlock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
