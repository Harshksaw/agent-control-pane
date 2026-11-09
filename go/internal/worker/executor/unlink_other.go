//go:build !unix

package executor

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// unlinkBeneath deletes name in the folder root/dirs..., never outside
// root. A folder or file already gone is no error.
func unlinkBeneath(root string, dirs []string, name string) error {
	r, err := os.OpenRoot(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	err = r.Remove(filepath.Join(append(dirs, name)...))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
