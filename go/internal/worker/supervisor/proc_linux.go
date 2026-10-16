//go:build linux

package supervisor

import (
	"bytes"
	"os"
	"strconv"
	"strings"
)

func procfs() bool { return true }

// procStat is the part of /proc/<pid>/stat this package needs.
type procStat struct {
	pid   int
	state byte
	pgid  int
}

func readStat(pid int) (procStat, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, false
	}
	// comm is in parentheses and may contain spaces or ')'.
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return procStat{}, false
	}
	f := strings.Fields(string(b[i+1:]))
	// f[0] is state (field 3), f[2] is pgrp (field 5).
	if len(f) < 3 || len(f[0]) == 0 {
		return procStat{}, false
	}
	pgid, err := strconv.Atoi(f[2])
	if err != nil {
		return procStat{}, false
	}
	return procStat{pid: pid, state: f[0][0], pgid: pgid}, true
}

// live lists every process that has not exited. Zombies have exited.
func live() []procStat {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	self := os.Getpid()
	var out []procStat
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		if s, ok := readStat(pid); ok && s.state != 'Z' && s.state != 'X' {
			out = append(out, s)
		}
	}
	return out
}

// groupMembers lists the live processes in group pgid.
func groupMembers(pgid int) []int {
	if pgid <= 1 {
		return nil
	}
	var out []int
	for _, s := range live() {
		if s.pgid == pgid {
			out = append(out, s.pid)
		}
	}
	return out
}

// hasTag reports whether pid's environment carries executionID's tag.
// Only processes of the same user are readable, which is all a worker
// starts.
func hasTag(pid int, executionID string) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return false
	}
	want := []byte(EnvExecutionID + "=" + executionID)
	for _, kv := range bytes.Split(b, []byte{0}) {
		if bytes.Equal(kv, want) {
			return true
		}
	}
	return false
}

// Tagged lists the live processes carrying executionID's tag.
func Tagged(executionID string) []int { return tagged(executionID) }

func tagged(executionID string) []int {
	var out []int
	for _, s := range live() {
		if hasTag(s.pid, executionID) {
			out = append(out, s.pid)
		}
	}
	return out
}
