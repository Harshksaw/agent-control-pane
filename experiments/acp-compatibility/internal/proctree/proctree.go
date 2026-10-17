//go:build linux

// Package proctree inspects and terminates Linux process trees through /proc.
//
// It exists because neither ACP Go SDK can guarantee that an agent's
// descendants are gone: a descendant that moved to its own process group (or
// session) survives a process-group kill. The harness therefore snapshots the
// whole tree by parent PID before it stops anything, and later checks each
// snapshotted process by PID *and* start time, so a recycled PID is never
// mistaken for a survivor.
package proctree

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Proc identifies one process at the time it was observed.
type Proc struct {
	PID       int    `json:"pid"`
	PPID      int    `json:"ppid"`
	PGID      int    `json:"pgid"`
	SID       int    `json:"sid"`
	StartTime uint64 `json:"startTime"` // clock ticks since boot (field 22)
	State     string `json:"state"`
	Comm      string `json:"comm"`
	Cmdline   string `json:"cmdline,omitempty"`
}

func (p Proc) String() string {
	return fmt.Sprintf("pid=%d ppid=%d pgid=%d comm=%s", p.PID, p.PPID, p.PGID, p.Comm)
}

// Read parses /proc/<pid>/stat.
func Read(pid int) (Proc, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return Proc{}, err
	}
	// comm is wrapped in parentheses and may contain spaces or ')'.
	open := bytes.IndexByte(b, '(')
	closeIdx := bytes.LastIndexByte(b, ')')
	if open < 0 || closeIdx < open {
		return Proc{}, fmt.Errorf("proctree: malformed stat for %d", pid)
	}
	comm := string(b[open+1 : closeIdx])
	fields := strings.Fields(string(b[closeIdx+1:]))
	// fields[0] is state (field 3); field N maps to fields[N-3].
	if len(fields) < 20 {
		return Proc{}, fmt.Errorf("proctree: short stat for %d", pid)
	}
	atoi := func(s string) int { v, _ := strconv.Atoi(s); return v }
	start, _ := strconv.ParseUint(fields[19], 10, 64)
	p := Proc{
		PID:       pid,
		State:     fields[0],
		PPID:      atoi(fields[1]),
		PGID:      atoi(fields[2]),
		SID:       atoi(fields[3]),
		StartTime: start,
		Comm:      comm,
	}
	if cl, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline"); err == nil {
		p.Cmdline = strings.TrimSpace(strings.ReplaceAll(string(cl), "\x00", " "))
	}
	return p, nil
}

// All returns every process currently visible in /proc.
func All() []Proc {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	out := make([]Proc, 0, len(entries))
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if p, err := Read(pid); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// Tree returns root and all of its descendants (by parent PID), root first.
// It returns nil if root is not running.
func Tree(root int) []Proc {
	all := All()
	children := map[int][]Proc{}
	var rootProc *Proc
	for i := range all {
		children[all[i].PPID] = append(children[all[i].PPID], all[i])
		if all[i].PID == root {
			rootProc = &all[i]
		}
	}
	if rootProc == nil {
		return nil
	}
	out := []Proc{*rootProc}
	for i := 0; i < len(out); i++ {
		kids := children[out[i].PID]
		sort.Slice(kids, func(a, b int) bool { return kids[a].PID < kids[b].PID })
		out = append(out, kids...)
	}
	return out
}

// Alive reports whether the exact process p (same PID and start time) still
// exists and has not exited. A zombie counts as exited.
func Alive(p Proc) bool {
	cur, err := Read(p.PID)
	if err != nil {
		return false
	}
	if cur.StartTime != p.StartTime {
		return false // PID was recycled
	}
	return cur.State != "Z" && cur.State != "X"
}

// KillZero is the `kill -0` check, kept separate from Alive because it cannot
// distinguish a zombie or a recycled PID.
func KillZero(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Survivors returns the processes in procs that are still alive.
func Survivors(procs []Proc) []Proc {
	var out []Proc
	for _, p := range procs {
		if Alive(p) {
			out = append(out, p)
		}
	}
	return out
}

// WaitGone polls until every process in procs has exited or timeout passes,
// and returns the ones still alive.
func WaitGone(procs []Proc, timeout time.Duration) []Proc {
	deadline := time.Now().Add(timeout)
	for {
		s := Survivors(procs)
		if len(s) == 0 || time.Now().After(deadline) {
			return s
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// KillAll sends SIGKILL to every live process in procs, and to the process
// group of any that lead their own group. It never signals the caller's own
// process group. It returns the actions taken, for the evidence log.
func KillAll(procs []Proc) []string {
	self := syscall.Getpgrp()
	var actions []string
	groups := map[int]bool{}
	for _, p := range procs {
		if !Alive(p) {
			continue
		}
		if leadsForeignGroup(p, self) && !groups[p.PGID] {
			groups[p.PGID] = true
			err := syscall.Kill(-p.PGID, syscall.SIGKILL)
			actions = append(actions, fmt.Sprintf("kill(-%d, SIGKILL) err=%v", p.PGID, err))
		}
		err := syscall.Kill(p.PID, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			continue
		}
		actions = append(actions, fmt.Sprintf("kill(%d, SIGKILL) err=%v", p.PID, err))
	}
	return actions
}

// FindExe returns live processes whose argv[0] is exactly path.
func FindExe(path string) []Proc {
	var out []Proc
	for _, p := range All() {
		if p.State == "Z" {
			continue
		}
		if argv0, _, _ := strings.Cut(p.Cmdline, " "); argv0 == path {
			out = append(out, p)
		}
	}
	return out
}

// FindEnv returns live processes whose initial environment contains the
// exact KEY=VALUE entry kv.
func FindEnv(kv string) []Proc {
	var out []Proc
	for _, p := range All() {
		if p.State == "Z" {
			continue
		}
		env, err := os.ReadFile("/proc/" + strconv.Itoa(p.PID) + "/environ")
		if err != nil {
			continue
		}
		for _, e := range bytes.Split(env, []byte{0}) {
			if string(e) == kv {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

// NewToken returns a unique KEY=VALUE environment entry used to find a child
// process when the launching API does not expose its PID.
func NewToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "ACP_SPIKE_CHILD_TOKEN=" + hex.EncodeToString(b[:])
}

// ChildWithEnv returns the PID of a direct child of this process whose
// initial environment contains token.
func ChildWithEnv(token string) (int, error) {
	self := os.Getpid()
	for _, p := range All() {
		if p.PPID != self {
			continue
		}
		env, err := os.ReadFile("/proc/" + strconv.Itoa(p.PID) + "/environ")
		if err != nil {
			continue
		}
		for _, kv := range bytes.Split(env, []byte{0}) {
			if string(kv) == token {
				return p.PID, nil
			}
		}
	}
	return 0, errors.New("proctree: no child with token")
}

// leadsForeignGroup reports whether p leads a process group other than the
// caller's, i.e. whether signalling -p.PGID is both useful and safe.
func leadsForeignGroup(p Proc, selfPGID int) bool {
	return p.PGID == p.PID && p.PGID != selfPGID
}
