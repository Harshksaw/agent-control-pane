//go:build !unix

package identity

// LockStateDir does nothing where flock is unavailable. ro-worker needs tmux,
// so it runs on Unix; this keeps the package building elsewhere.
func LockStateDir(string) (release func(), err error) { return func() {}, nil }
