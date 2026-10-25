//go:build !unix

package files

import (
	"os"
	"os/exec"
)

// killGroup leaves cmd as it is: its context kills git alone, and
// exec.Cmd.WaitDelay bounds the wait for any helper's pipes.
func killGroup(*exec.Cmd) {}

// openNoBlock opens path for reading.
func openNoBlock(path string) (*os.File, error) { return os.Open(path) }

// ownedByMe has no owner to compare here; git's own safe.directory check
// is all there is.
func ownedByMe(string) bool { return true }
