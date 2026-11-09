package signin

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// maxToken bounds a stored setup-token. Claude's are about a hundred
// bytes.
const maxToken = 4096

// geteuid is os.Geteuid; a test changes it.
var geteuid = os.Geteuid

// OwnedByCurrentUser reports whether fi's file belongs to the user this
// process runs as. Where files have no owner it is true.
func OwnedByCurrentUser(fi fs.FileInfo) bool {
	uid, ok := fileOwner(fi)
	return !ok || uid == geteuid()
}

// asWorkerUser is what to do about a sign-in folder or state directory of
// another user.
const asWorkerUser = "run `ro-worker sign-in claude-code` as the worker's user (from root: `su - ro-agent -c 'ro-worker sign-in claude-code'`)"

// SetupTokenPath is where `ro-worker sign-in claude-code` stores the
// setup-token, in the worker's state directory: sign-in/claude-code, 0600.
func SetupTokenPath(stateDir string) string {
	return filepath.Join(stateDir, "sign-in", ClaudeCode)
}

// CleanToken is token without the whitespace around it, or why it cannot
// be stored. Its error never holds the token.
func CleanToken(token string) (string, error) {
	t := strings.TrimSpace(token)
	switch {
	case t == "":
		return "", errors.New("no token: paste the token `claude setup-token` printed, or pipe it in")
	case len(t) > maxToken:
		return "", errors.New("that is too long for a token: give the token alone")
	case strings.IndexFunc(t, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0:
		return "", errors.New("that is more than a token: give the token `claude setup-token` printed, alone")
	}
	return t, nil
}

// StoreSetupToken stores a Claude Code setup-token for supervised runs,
// readable by the worker's user only, by write and rename so a crash never
// leaves half of it. A sign-in folder that is not this user's own (made by
// running this as root, or a link) is refused, not written through: the
// worker could not read what landed there. Its error never holds the
// token.
func StoreSetupToken(stateDir, token string) error {
	t, err := CleanToken(token)
	if err != nil {
		return err
	}
	path := SetupTokenPath(stateDir)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder: remove it, then %s", dir, asWorkerUser)
	}
	if !OwnedByCurrentUser(fi) {
		return fmt.Errorf("%s belongs to another user, not the one running this (was it run as root?): remove that folder, then %s", dir, asWorkerUser)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ClaudeCode+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = tmp.Chmod(0o600)
	if err == nil {
		_, err = tmp.WriteString(t + "\n")
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return cause(err)
	}
	return os.Rename(tmp.Name(), path)
}

// RemoveSetupToken deletes the stored setup-token; removed is false if
// there was none.
func RemoveSetupToken(stateDir string) (removed bool, err error) {
	err = os.Remove(SetupTokenPath(stateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// ReadSetupToken reads the stored setup-token; ok is false if there is
// none. Its error names no path and never holds the token.
func ReadSetupToken(stateDir string) (token string, ok bool, err error) {
	b, found, err := readFile(SetupTokenPath(stateDir))
	if err != nil || !found {
		return "", false, err
	}
	t, err := CleanToken(string(b))
	if err != nil {
		return "", false, errors.New("the stored file is not a token")
	}
	return t, true, nil
}
