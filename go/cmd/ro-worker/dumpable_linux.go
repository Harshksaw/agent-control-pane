//go:build linux

package main

import "golang.org/x/sys/unix"

// notDumpable sets PR_SET_DUMPABLE to 0 for this process (D-049, credential
// boundary spec §5.6): processes of the same user (the agents in its
// terminals, the Home agent) can then no longer read its
// /proc/<pid>/environ, memory or file descriptors, or ptrace it, and it
// writes no core dump. Its own /proc/self stays readable to it, and
// /proc/<pid>/stat to everyone. A program it executes is dumpable again:
// execve resets the flag, so tmux and the agents are as before.
func notDumpable() error {
	return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
}
