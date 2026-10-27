package files

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// The account files the private group is decided from (D-050). Other NSS
// sources (LDAP) are not read: a host with such accounts gives the worker
// a private primary group, or group-writable repositories get no badges.
const (
	passwdFile = "/etc/passwd"
	groupFile  = "/etc/group"
)

// privateGroup returns the worker's primary group gid when it is private,
// else -1. It is private when no other account in the passwd file has it
// as its primary group, and its line in the group file lists no member but
// the worker. "The worker" is every name the passwd file gives the
// worker's uid. A file that cannot be read, a line that cannot be parsed,
// no passwd entry for the worker, or no line for the group: -1, so
// group-write is refused.
func privateGroup(passwd, group string, uid, gid int) int {
	if uid < 0 || gid < 0 {
		return -1
	}
	users, ok := readAccounts(passwd)
	if !ok {
		return -1
	}
	mine := map[string]bool{}
	for _, f := range users {
		u, uErr := strconv.Atoi(f[2])
		g, gErr := strconv.Atoi(f[3])
		if uErr != nil || gErr != nil {
			return -1
		}
		if u == uid {
			mine[f[0]] = true
		} else if g == gid {
			return -1 // another account's primary group
		}
	}
	groups, ok := readAccounts(group)
	if !ok || len(mine) == 0 {
		return -1
	}
	found := false
	for _, f := range groups {
		g, err := strconv.Atoi(f[2])
		if err != nil {
			return -1
		}
		if g != gid {
			continue
		}
		found = true
		for _, member := range strings.Split(f[3], ",") {
			if member != "" && !mine[member] {
				return -1
			}
		}
	}
	if !found {
		return -1
	}
	return gid
}

// readAccounts reads a passwd or group file: one account per line, fields
// split at ":". A line with fewer than four fields, or a NIS "+" or "-"
// line, which stands for accounts kept elsewhere, makes the file unusable.
func readAccounts(path string) ([][]string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	var out [][]string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) < 4 || strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-") {
			return nil, false
		}
		out = append(out, fields)
	}
	if sc.Err() != nil {
		return nil, false
	}
	return out, true
}
