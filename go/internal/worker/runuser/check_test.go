//go:build unix

package runuser

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// checkHost is a machine Setup has prepared: the run user exists, the runs
// root is the test's, and this process is in the run group.
func checkHost(t *testing.T) (*fakeHost, Host, string) {
	t.Helper()
	cfg := testConfig(t)
	f := newFakeHost(t)
	if _, err := setupBelow(t, f, cfg); err != nil {
		t.Fatal(err)
	}
	// Setup's chown is faked: the folder is the test's, group the test's
	// own, which stands for ro-runs.
	h := f.host()
	h.top = filepath.Dir(cfg.SudoersDir)
	h.UID = os.Getuid
	h.Groups = func() ([]int, error) { return []int{os.Getgid()}, nil }
	return f, h, cfg.RunsDir
}

func TestCheckPassesOnWhatSetupLeaves(t *testing.T) {
	f, h, runs := checkHost(t)
	f.calls = nil
	if err := Check(context.Background(), h, runs, "/usr/bin/sudo"); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || strings.Join(f.calls[0], " ") != "/usr/bin/sudo -n -u ro-run -g ro-runs -- true" {
		t.Fatalf("calls = %q", f.calls)
	}
}

func TestCheckRefusesAWeakBoundary(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(f *fakeHost, h *Host, runs string)
		want  string
	}{
		{"no run user", func(f *fakeHost, h *Host, _ string) { delete(f.users, User) }, "unknown user ro-run"},
		{"no group", func(f *fakeHost, h *Host, _ string) { delete(f.groups, Group) }, "unknown group ro-runs"},
		{"run user is root", func(f *fakeHost, h *Host, _ string) { f.users[User].Uid = "0" }, "is root"},
		{"run user is the worker", func(f *fakeHost, h *Host, _ string) { f.users[User].Uid = strconv.Itoa(os.Getuid()) }, "worker's own user"},
		{"run user's group", func(f *fakeHost, h *Host, _ string) { f.users[User].Gid = "4242" }, "primary group is not ro-runs"},
		{"run user in sudo", func(f *fakeHost, h *Host, _ string) { f.member[User] = []string{"27"} }, "is in sudo"},
		{"group not in this session", func(f *fakeHost, h *Host, _ string) {
			h.Groups = func() ([]int, error) { return []int{54321}, nil }
		}, "not in the group ro-runs yet"},
		{"runs folder missing", func(f *fakeHost, h *Host, runs string) { mustRemove(f.t, runs) }, "does not exist"},
		{"runs folder mode", func(f *fakeHost, h *Host, runs string) { mustChmod(f.t, runs, 0o770) }, "mode 2770"},
		{"runs folder open to others", func(f *fakeHost, h *Host, runs string) { mustChmod(f.t, runs, fs.ModeSetgid|0o777) }, "mode 2770"},
		{"runs folder of another user", func(f *fakeHost, h *Host, _ string) { h.UID = func() int { return os.Getuid() + 1 } }, "belong to the worker's user"},
		{"runs folder a symlink", func(f *fakeHost, h *Host, runs string) {
			mustRemove(f.t, runs)
			if err := os.Symlink(f.t.TempDir(), runs); err != nil {
				f.t.Fatal(err)
			}
		}, "is not a folder"},
		{"folder above writable", func(f *fakeHost, h *Host, runs string) { mustChmod(f.t, filepath.Dir(runs), 0o777) }, "folders only root can write"},
		{"sudo refuses", func(f *fakeHost, h *Host, _ string) { f.fail["/usr/bin/sudo"] = true }, "sudo does not let the worker act as ro-run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, h, runs := checkHost(t)
			f.t = t
			tc.setup(f, &h, runs)
			err := Check(context.Background(), h, runs, "/usr/bin/sudo")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Check = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCheckRefusesARelativeRunsFolder(t *testing.T) {
	_, h, _ := checkHost(t)
	for _, dir := range []string{"runs", "/var/lib/../runs", "/"} {
		if err := Check(context.Background(), h, dir, "/usr/bin/sudo"); err == nil {
			t.Fatalf("Check(%q) passed", dir)
		}
	}
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func mustChmod(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}
