package git

import "golang.org/x/sys/unix"

// limitMemory bounds the address space of the started git process pid to
// limit bytes (RLIMIT_AS), so a diff that would take gigabytes fails
// instead. It is set just after the start: git has not read a blob yet. A
// process already gone is left alone.
func limitMemory(pid int, limit uint64) {
	if limit == 0 {
		return
	}
	_ = unix.Prlimit(pid, unix.RLIMIT_AS, &unix.Rlimit{Cur: limit, Max: limit}, nil)
}
