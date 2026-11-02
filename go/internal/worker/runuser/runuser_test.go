//go:build unix

package runuser

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeHost is a machine's users and groups, changed by the commands Setup
// runs. visudo is the real one, if installed.
type fakeHost struct {
	t      *testing.T
	users  map[string]*user.User
	groups map[string]*user.Group
	member map[string][]string // user name: supplementary gids
	calls  [][]string
	chowns []string
	// fail makes a command fail.
	fail map[string]bool
	next int
	// rootUID stands for root: the test's own uid, which owns the test's
	// folders, unless a test needs them to be someone else's.
	rootUID int
}

func newFakeHost(t *testing.T) *fakeHost {
	f := &fakeHost{
		t: t, member: map[string][]string{}, fail: map[string]bool{}, next: 900, rootUID: os.Getuid(),
		users: map[string]*user.User{
			// The worker's user is the test's own, so the files it is given
			// look right.
			"ro-agent": {Uid: strconv.Itoa(os.Getuid()), Gid: "54321", Username: "ro-agent"},
			"root":     {Uid: "0", Gid: "0", Username: "root"},
		},
		groups: map[string]*user.Group{
			"root":   {Gid: "0", Name: "root"},
			"sudo":   {Gid: "27", Name: "sudo"},
			"docker": {Gid: "998", Name: "docker"},
		},
	}
	return f
}

func (f *fakeHost) host() Host {
	return Host{
		LookupUser: func(name string) (*user.User, error) {
			if u, ok := f.users[name]; ok {
				return u, nil
			}
			return nil, user.UnknownUserError(name)
		},
		LookupGroup: func(name string) (*user.Group, error) {
			if g, ok := f.groups[name]; ok {
				return g, nil
			}
			return nil, user.UnknownGroupError(name)
		},
		GroupIDs: func(u *user.User) ([]string, error) {
			return append([]string{u.Gid}, f.member[u.Username]...), nil
		},
		Run:     f.run,
		Chown:   func(path string, uid, gid int) error { f.chowns = append(f.chowns, path); return nil },
		RootUID: f.rootUID,
	}
}

func (f *fakeHost) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	if f.fail[name] {
		return []byte(name + " said no"), errors.New("exit status 1")
	}
	last := args[len(args)-1]
	switch name {
	case "groupadd":
		// The test's own group, so the runs folder's group looks right.
		f.groups[last] = &user.Group{Gid: strconv.Itoa(os.Getgid()), Name: last}
	case "useradd":
		f.next++
		f.users[last] = &user.User{Uid: strconv.Itoa(f.next), Gid: f.groups[Group].Gid, Username: last}
	case "usermod":
		f.member[last] = append(f.member[last], f.groups[Group].Gid)
	case "visudo":
		if _, err := exec.LookPath("visudo"); err != nil {
			return nil, nil
		}
		return exec.Command("visudo", args...).CombinedOutput()
	}
	return nil, nil
}

func (f *fakeHost) ran(name string) bool {
	return slices.ContainsFunc(f.calls, func(c []string) bool { return c[0] == name })
}

func testConfig(t *testing.T) Config {
	t.Helper()
	base := t.TempDir()
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	sudoers := filepath.Join(base, "sudoers.d")
	if err := os.Mkdir(sudoers, 0o755); err != nil {
		t.Fatal(err)
	}
	return Config{WorkerUser: "ro-agent", RunsDir: filepath.Join(base, "lib", "remote-orchestrator", "runs"), SudoersDir: sudoers}
}

func TestSetupFromScratchThenAgain(t *testing.T) {
	cfg := testConfig(t)
	f := newFakeHost(t)
	r, err := setupBelow(t, f, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !r.GroupAdded || len(r.Done) != 5 {
		t.Fatalf("report = %+v, want the group, the user, the membership, the folder and sudoers", r)
	}
	useradd := f.calls[slices.IndexFunc(f.calls, func(c []string) bool { return c[0] == "useradd" })]
	for _, want := range []string{"--system", "--no-create-home", "/usr/sbin/nologin", User} {
		if !slices.Contains(useradd, want) {
			t.Errorf("useradd %v lacks %s", useradd, want)
		}
	}
	if slices.Contains(useradd, "--groups") {
		t.Errorf("useradd %v gives the run user more groups", useradd)
	}

	fi, err := os.Stat(cfg.RunsDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode() & (fs.ModeSetgid | fs.ModePerm); got != fs.ModeSetgid|0o770 {
		t.Errorf("runs folder mode = %v, want setgid 0770", got)
	}
	if !slices.Equal(f.chowns, []string{cfg.RunsDir}) {
		t.Errorf("chowned %v, want only the runs folder", f.chowns)
	}
	parent, _ := os.Stat(filepath.Dir(cfg.RunsDir))
	if parent.Mode().Perm() != 0o755 {
		t.Errorf("a created parent is %v, want 0755", parent.Mode().Perm())
	}

	path := filepath.Join(cfg.SudoersDir, "ro-run-ro-agent")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\nro-agent ALL=(ro-run:ro-runs) NOPASSWD: ALL\n") {
		t.Errorf("sudoers file:\n%s", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o440 {
		t.Errorf("sudoers mode = %v, want 0440", fi.Mode().Perm())
	}
	if entries, _ := os.ReadDir(cfg.SudoersDir); len(entries) != 1 {
		t.Errorf("sudoers.d holds %v, want the one file", entries)
	}
	if !slices.ContainsFunc(f.calls, func(c []string) bool {
		return slices.Equal(c, []string{"runuser", "-u", "ro-agent", "--", "sudo", "-n", "-u", User, "-g", Group, "--", "true"})
	}) {
		t.Errorf("no check that ro-agent can act as %s: %v", User, f.calls)
	}

	// Again: everything is in place, and only checked.
	f.calls, f.chowns = nil, nil
	r, err = setupBelow(t, f, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Done) != 0 || r.GroupAdded {
		t.Fatalf("second run = %+v, want nothing done", r)
	}
	for _, c := range []string{"groupadd", "useradd", "usermod", "visudo"} {
		if f.ran(c) {
			t.Errorf("second run ran %s", c)
		}
	}
	if len(f.chowns) != 0 || !f.ran("runuser") {
		t.Errorf("second run: chowns %v, calls %v", f.chowns, f.calls)
	}
}

// setupBelow runs Setup with the checks of the folders above the runs
// folder starting at the test's temporary folder, which the test owns.
func setupBelow(t *testing.T, f *fakeHost, cfg Config) (Report, error) {
	t.Helper()
	h := f.host()
	// /tmp is anyone's to write: start below the test's temporary folder,
	// whose base is the sudoers folder's parent.
	h.top = filepath.Dir(cfg.SudoersDir)
	return Setup(context.Background(), h, cfg)
}

func TestSetupRefusesAWeakBoundary(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(f *fakeHost, cfg *Config)
		want  string
	}{
		{"worker is root", func(f *fakeHost, cfg *Config) { cfg.WorkerUser = "root" }, "plain user name"},
		{"worker is the run user", func(f *fakeHost, cfg *Config) { cfg.WorkerUser = User }, "plain user name"},
		{"worker name needs quoting", func(f *fakeHost, cfg *Config) { cfg.WorkerUser = "ro agent" }, "plain user name"},
		{"worker uid 0", func(f *fakeHost, cfg *Config) {
			f.users["toor"] = &user.User{Uid: "0", Gid: "0", Username: "toor"}
			cfg.WorkerUser = "toor"
		}, "is root"},
		{"no such worker", func(f *fakeHost, cfg *Config) { cfg.WorkerUser = "nobody-here" }, "unknown user"},
		{"relative runs folder", func(f *fakeHost, cfg *Config) { cfg.RunsDir = "runs" }, "clean absolute path"},
		{"run user in sudo", func(f *fakeHost, cfg *Config) {
			f.groups[Group] = &user.Group{Gid: strconv.Itoa(os.Getgid()), Name: Group}
			f.users[User] = &user.User{Uid: "950", Gid: strconv.Itoa(os.Getgid()), Username: User}
			f.member[User] = []string{"27", "998"}
		}, "is in sudo, docker"},
		{"run user is the worker", func(f *fakeHost, cfg *Config) {
			f.groups[Group] = &user.Group{Gid: strconv.Itoa(os.Getgid()), Name: Group}
			f.users[User] = &user.User{Uid: strconv.Itoa(os.Getuid()), Gid: strconv.Itoa(os.Getgid()), Username: User}
		}, "is the worker's user"},
		{"run user's group is another", func(f *fakeHost, cfg *Config) {
			f.groups[Group] = &user.Group{Gid: strconv.Itoa(os.Getgid()), Name: Group}
			f.users[User] = &user.User{Uid: "950", Gid: "100", Username: User}
		}, "primary group"},
		{"runs folder under a group-writable folder", func(f *fakeHost, cfg *Config) {
			parent := filepath.Dir(filepath.Dir(cfg.RunsDir))
			mustMkdir(f.t, parent, 0o775)
		}, "folders only root can write"},
		{"runs folder is a symlink", func(f *fakeHost, cfg *Config) {
			mustMkdir(f.t, filepath.Dir(filepath.Dir(cfg.RunsDir)), 0o755)
			mustMkdir(f.t, filepath.Dir(cfg.RunsDir), 0o755)
			if err := os.Symlink(f.t.TempDir(), cfg.RunsDir); err != nil {
				f.t.Fatal(err)
			}
		}, "is not a folder"},
		{"runs folder is another user's", func(f *fakeHost, cfg *Config) {
			// The folder is the test's, neither root's nor the worker's; the
			// folders above it are not checked (the sudoers folder sits beside
			// it, and the checks start at its parent).
			cfg.RunsDir = filepath.Join(filepath.Dir(cfg.SudoersDir), "runs")
			mustMkdir(f.t, cfg.RunsDir, 0o755)
			f.users["ro-agent"].Uid = "4242"
			f.rootUID = 4243
		}, "belongs to another user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(t)
			f := newFakeHost(t)
			tc.setup(f, &cfg)
			_, err := setupBelow(t, f, cfg)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Setup = %v, want an error with %q", err, tc.want)
			}
			if tc.want != "belongs to another user" && f.ran("usermod") && strings.Contains(tc.name, "run user") {
				t.Errorf("changed the worker's groups before refusing: %v", f.calls)
			}
			if entries, _ := os.ReadDir(cfg.SudoersDir); len(entries) != 0 {
				t.Errorf("wrote sudoers before refusing: %v", entries)
			}
		})
	}
}

func TestSetupReplacesAWrongSudoersFileOnlyWhenVisudoAccepts(t *testing.T) {
	cfg := testConfig(t)
	f := newFakeHost(t)
	path := filepath.Join(cfg.SudoersDir, "ro-run-ro-agent")
	if err := os.WriteFile(path, []byte("ro-agent ALL=(ALL) NOPASSWD: ALL\n"), 0o440); err != nil {
		t.Fatal(err)
	}
	f.fail["visudo"] = true
	if _, err := setupBelow(t, f, cfg); err == nil || !strings.Contains(err.Error(), "visudo said no") {
		t.Fatalf("Setup with visudo refusing = %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "ro-agent ALL=(ALL) NOPASSWD: ALL\n" {
		t.Fatalf("the old file changed without visudo's check: %s", b)
	}
	if entries, _ := os.ReadDir(cfg.SudoersDir); len(entries) != 1 {
		t.Fatalf("left %v in sudoers.d", entries)
	}

	f.fail["visudo"] = false
	r, err := setupBelow(t, f, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(r.Done, func(s string) bool { return strings.Contains(s, "never as root") }) {
		t.Fatalf("report = %+v, want the sudoers file rewritten", r)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "(ALL)") {
		t.Fatalf("still allows root: %s", b)
	}
}

func TestSetupFailsWhenTheWorkerCannotActAsTheRunUser(t *testing.T) {
	cfg := testConfig(t)
	f := newFakeHost(t)
	f.fail["runuser"] = true
	if _, err := setupBelow(t, f, cfg); err == nil || !strings.Contains(err.Error(), "cannot run commands as ro-run") {
		t.Fatalf("Setup = %v", err)
	}
}

func TestSudoersRuleIsValid(t *testing.T) {
	if _, err := exec.LookPath("visudo"); err != nil {
		t.Skip("no visudo")
	}
	path := filepath.Join(t.TempDir(), "rule")
	if err := os.WriteFile(path, sudoersRule("ro-agent"), 0o440); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("visudo", "-c", "-q", "-f", path).CombinedOutput(); err != nil {
		t.Fatalf("visudo: %v %s", err, out)
	}
}

func mustMkdir(t *testing.T, dir string, mode fs.FileMode) {
	t.Helper()
	if err := os.Mkdir(dir, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
}

// A second worker user on the same machine is refused over the runs
// folder, before its groups change.
func TestSetupForASecondWorkerUserChangesNothing(t *testing.T) {
	cfg := testConfig(t)
	cfg.RunsDir = filepath.Join(filepath.Dir(cfg.SudoersDir), "runs") // no folders above it to check
	f := newFakeHost(t)
	if _, err := setupBelow(t, f, cfg); err != nil {
		t.Fatal(err)
	}
	// The runs folder is now ro-agent's (the test's uid), and root someone
	// else.
	f.rootUID = 4243
	f.users["harsh"] = &user.User{Uid: "4242", Gid: "4242", Username: "harsh"}
	f.calls = nil
	cfg.WorkerUser = "harsh"
	if _, err := setupBelow(t, f, cfg); err == nil || !strings.Contains(err.Error(), "belongs to another user") {
		t.Fatalf("Setup for a second worker user = %v", err)
	}
	if f.ran("usermod") {
		t.Fatalf("changed harsh's groups before refusing: %v", f.calls)
	}
	if _, err := os.Stat(filepath.Join(cfg.SudoersDir, "ro-run-harsh")); err == nil {
		t.Fatal("wrote harsh's sudoers file before refusing")
	}
}
