//go:build unix

package main

import (
	"os"
	"syscall"
)

// reexec replaces this process with the binary at path, keeping the PID,
// arguments and environment, so systemd or a shell keeps tracking it.
func reexec(path string) error {
	return syscall.Exec(path, os.Args, os.Environ())
}
