//go:build !unix

package files

import "os/exec"

// killGroup leaves cmd as it is: its context kills git alone, and
// exec.Cmd.WaitDelay bounds the wait for any helper's pipes.
func killGroup(*exec.Cmd) {}
