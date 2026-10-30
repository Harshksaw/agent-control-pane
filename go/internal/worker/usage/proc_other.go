//go:build !unix

package usage

import "os/exec"

// killGroup leaves cmd as it is: its context kills the reader alone, and
// exec.Cmd.WaitDelay bounds the wait for any helper's pipes.
func killGroup(*exec.Cmd) {}
