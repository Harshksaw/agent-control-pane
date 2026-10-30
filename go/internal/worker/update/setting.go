package update

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// AutoUpdateFile holds the owner's auto-update setting, "on" or "off", in
// the worker's state directory (D-057). The dashboard's switch writes it;
// RO_AUTO_UPDATE=off on the machine outranks it.
const AutoUpdateFile = "auto-update"

// maxSettingBytes bounds what LoadAutoUpdate reads: the file holds one word.
const maxSettingBytes = 64

// ErrAutoUpdateLocked means RO_AUTO_UPDATE=off is set on the machine, which
// the dashboard cannot override (D-057).
var ErrAutoUpdateLocked = errors.New("auto-update is turned off on the machine (RO_AUTO_UPDATE=off)")

// LoadAutoUpdate reads the setting in dir. With no file it is on, D-033's
// default. A file that is there but cannot be read (permissions, a
// directory, an empty file) or holds neither "on" nor "off" is an error,
// and off is returned with it: the owner may have turned it off, and an
// unreadable "off" must not install updates again (#121 LOW-2). The caller
// reports the error and carries on.
func LoadAutoUpdate(dir string) (on bool, err error) {
	f, err := os.Open(filepath.Join(dir, AutoUpdateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	b := make([]byte, maxSettingBytes+1)
	n, err := f.Read(b)
	if err != nil && n == 0 {
		// An empty file reads as io.EOF: as unreadable as any other.
		return false, fmt.Errorf("%s is empty or unreadable: %w", AutoUpdateFile, err)
	}
	switch strings.TrimSpace(string(b[:n])) {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, fmt.Errorf("%s holds neither on nor off", AutoUpdateFile)
}

// SaveAutoUpdate records the setting in dir through a temporary file and a
// rename, so a crash never leaves half of it.
func SaveAutoUpdate(dir string, on bool) error {
	word := "off\n"
	if on {
		word = "on\n"
	}
	tmp, err := os.CreateTemp(dir, ".auto-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(word); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, AutoUpdateFile))
}
