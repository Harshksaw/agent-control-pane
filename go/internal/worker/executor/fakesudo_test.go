//go:build unix

package executor_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/executor"
)

// The test binary is a fake sudo(8) when run through a link named sudo
// (fakeSudo). It runs the command as the same user, with what real sudo
// would pass on: only the variables named in --preserve-env. Each call's
// arguments are appended, as a JSON line, to "calls" beside the link.
func maybeRunFakeSudo() {
	if filepath.Base(os.Args[0]) != "sudo" {
		return
	}
	if f, err := os.OpenFile(filepath.Join(filepath.Dir(os.Args[0]), "calls"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
		b, _ := json.Marshal(os.Args[1:])
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}
	args := os.Args[1:]
	var keep []string
	for len(args) > 0 {
		a := args[0]
		switch {
		case a == "-n":
			args = args[1:]
		case (a == "-u" || a == "-g") && len(args) > 1:
			args = args[2:]
		case strings.HasPrefix(a, "--preserve-env="):
			keep = strings.Split(strings.TrimPrefix(a, "--preserve-env="), ",")
			args = args[1:]
		case a == "--":
			args = args[1:]
			var env []string
			for _, kv := range os.Environ() {
				if k, _, _ := strings.Cut(kv, "="); slices.Contains(keep, k) {
					env = append(env, kv)
				}
			}
			if len(args) == 0 || !filepath.IsAbs(args[0]) {
				fmt.Fprintln(os.Stderr, "fake sudo: the command must be an absolute path")
				os.Exit(1)
			}
			err := syscall.Exec(args[0], args, env)
			fmt.Fprintln(os.Stderr, "fake sudo:", err)
			os.Exit(1)
		default:
			fmt.Fprintln(os.Stderr, "fake sudo: unexpected argument", a)
			os.Exit(1)
		}
	}
	fmt.Fprintln(os.Stderr, "fake sudo: no command")
	os.Exit(1)
}

// fakeSudo is a run user that is the test's own user: a runs root and the
// fake sudo. It returns the RunUser and the file the fake logs its calls
// to.
func fakeSudo(t *testing.T) (*executor.RunUser, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(self, filepath.Join(bin, "sudo")); err != nil {
		t.Fatal(err)
	}
	runs := filepath.Join(t.TempDir(), "runs")
	if err := os.Mkdir(runs, 0o700); err != nil {
		t.Fatal(err)
	}
	return &executor.RunUser{RunsDir: runs, Sudo: filepath.Join(bin, "sudo")}, filepath.Join(bin, "calls")
}

// sudoCalls reads what the fake sudo was asked to run.
func sudoCalls(t *testing.T, log string) [][]string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			t.Fatal(err)
		}
		out = append(out, args)
	}
	return out
}
