package identity

import "errors"

// ErrStateDirLocked means another ro-worker process holds the state
// directory. Two workers with one identity would replace each other's
// connection forever.
var ErrStateDirLocked = errors.New("another ro-worker is using this state directory")
