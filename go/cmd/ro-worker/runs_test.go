package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/worker/signin"
)

// The secrets a worker.env may hold: never printed.
const (
	envSecret   = "sk-ant-api03-ENVFILE-secret"
	codexSecret = "sk-proj-ENVFILE-codex-secret"
)

// fakeRunsHost records restarts and answers the run-user check as told.
type fakeRunsHost struct {
	restarts   int
	restarted  bool
	restartErr error
	runUserErr error
	runsDirs   []string
}

func (f *fakeRunsHost) host() runsHost {
	return runsHost{
		restart: func() (bool, error) {
			f.restarts++
			return f.restarted, f.restartErr
		},
		runUser: func(dir string) error {
			f.runsDirs = append(f.runsDirs, dir)
			return f.runUserErr
		},
	}
}

// homeWithEnv is a home folder with install.sh's worker.env holding body,
// at mode 0640, and nothing signed in: HOME and XDG_CONFIG_HOME point at
// it, and no sign-in variable is set in this process.
func homeWithEnv(t *testing.T, body string) (home, envFile string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CONFIG_DIR",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_HOME"} {
		t.Setenv(k, "")
	}
	envFile = filepath.Join(home, ".config", "remote-orchestrator", "worker.env")
	if err := os.MkdirAll(filepath.Dir(envFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(envFile, 0o640); err != nil { // past the umask
		t.Fatal(err)
	}
	return home, envFile
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func noSecrets(t *testing.T, out string) {
	t.Helper()
	for _, s := range []string{envSecret, codexSecret, token} {
		if strings.Contains(out, s) {
			t.Fatalf("the output holds a secret:\n%s", out)
		}
	}
}

const installed = `# Written by install.sh. The worker service reads this file.
RO_WORKER_STATE_DIR=/nowhere/worker
RO_AGENT=claude-code
# RO_MANAGED_RUNS=on
ANTHROPIC_API_KEY=` + envSecret + `
PATH=/usr/bin:/bin
`

// on appends the line to a file without it and restarts the worker; off
// then changes that line alone; off again changes nothing and restarts
// nothing. The file keeps its mode, and no other line is printed.
func TestRunsOnAndOffEditOnlyTheirLine(t *testing.T) {
	_, envFile := homeWithEnv(t, installed)
	f := &fakeRunsHost{restarted: true}
	var out bytes.Buffer
	if err := runsWith([]string{"on"}, &out, f.host()); err != nil {
		t.Fatalf("on: %v\n%s", err, out.String())
	}
	if got := readFile(t, envFile); got != installed+"RO_MANAGED_RUNS=on\n" {
		t.Fatalf("after on:\n%s", got)
	}
	if fi, err := os.Stat(envFile); err != nil || fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v, %v; want 0640 kept", fi.Mode(), err)
	}
	wantOn := "supervised runs: on (RO_MANAGED_RUNS=on written to " + envFile + ")\n" +
		"worker: restarted (systemctl --user restart ro-worker)\n" +
		"run user: ready (ro-run, runs folder /var/lib/remote-orchestrator/runs)\n" +
		"sign-in claude-code: env (a key or token in the worker's environment)\n"
	if f.restarts != 1 || !strings.HasPrefix(out.String(), wantOn) || !strings.Contains(out.String(), "\nsign-in codex: none: ") {
		t.Fatalf("on: %d restarts, output:\n%s", f.restarts, out.String())
	}
	noSecrets(t, out.String())

	out.Reset()
	if err := runsWith([]string{"off"}, &out, f.host()); err != nil {
		t.Fatalf("off: %v", err)
	}
	if got := readFile(t, envFile); got != installed+"RO_MANAGED_RUNS=off\n" {
		t.Fatalf("after off:\n%s", got)
	}
	if want := "supervised runs: off (RO_MANAGED_RUNS=off written to " + envFile + ")\n" +
		"worker: restarted (systemctl --user restart ro-worker)\n"; out.String() != want || f.restarts != 2 {
		t.Fatalf("off: %d restarts, output:\n%s", f.restarts, out.String())
	}

	out.Reset()
	if err := runsWith([]string{"off"}, &out, f.host()); err != nil {
		t.Fatalf("off again: %v", err)
	}
	if want := "supervised runs: off (RO_MANAGED_RUNS was already off in " + envFile + ")\n" +
		"worker: not restarted; if the running worker does not show it yet, restart it: systemctl --user restart ro-worker\n"; out.String() != want || f.restarts != 2 {
		t.Fatalf("off again: %d restarts, output:\n%s", f.restarts, out.String())
	}
	if got := readFile(t, envFile); got != installed+"RO_MANAGED_RUNS=off\n" {
		t.Fatalf("off again changed the file:\n%s", got)
	}
	if entries, _ := os.ReadDir(filepath.Dir(envFile)); len(entries) != 1 {
		t.Fatalf("left behind: %v", entries)
	}
}

// Every line that sets the variable is changed where it is, quoted or
// exported; a comment is not a setting; a file without a final newline
// gets one before the appended line.
func TestRunsSetEnvLine(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"A=1\nRO_MANAGED_RUNS=off\nB=2\n", "A=1\nRO_MANAGED_RUNS=on\nB=2\n"},
		{"RO_MANAGED_RUNS=\"off\"\r\nexport RO_MANAGED_RUNS=off\nB=2", "RO_MANAGED_RUNS=on\r\nRO_MANAGED_RUNS=on\nB=2"},
		{"# RO_MANAGED_RUNS=off\nB=2", "# RO_MANAGED_RUNS=off\nB=2\nRO_MANAGED_RUNS=on\n"},
		{"RO_MANAGED_RUNS_X=off\n", "RO_MANAGED_RUNS_X=off\nRO_MANAGED_RUNS=on\n"},
		{"", "RO_MANAGED_RUNS=on\n"},
	} {
		if got := string(setEnvLine([]byte(c.in), managedRunsKey, "on")); got != c.want {
			t.Errorf("setEnvLine(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	vals := envValues([]byte("# X=1\nexport A='a b'\nB = \"2\"\nB=3\n;C=4\nnot a setting\n"))
	if len(vals) != 2 || vals["A"] != "a b" || vals["B"] != "3" {
		t.Errorf("envValues = %v", vals)
	}
}

// A quoted on already turns runs on: nothing to write or restart.
func TestRunsOnAlreadyOnRestartsNothing(t *testing.T) {
	body := "RO_MANAGED_RUNS=\"on\"\n"
	_, envFile := homeWithEnv(t, body)
	f := &fakeRunsHost{restarted: true}
	var out bytes.Buffer
	if err := runsWith([]string{"on"}, &out, f.host()); err != nil {
		t.Fatal(err)
	}
	if f.restarts != 0 || readFile(t, envFile) != body || !strings.Contains(out.String(), "was already on") {
		t.Fatalf("%d restarts, file %q, output:\n%s", f.restarts, readFile(t, envFile), out.String())
	}
}

// When the worker cannot be restarted the change stays, and the owner is
// told the command to run; a failure exits 1.
func TestRunsOnWithoutARestart(t *testing.T) {
	_, envFile := homeWithEnv(t, installed)
	f := &fakeRunsHost{}
	var out bytes.Buffer
	if err := runsWith([]string{"on"}, &out, f.host()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "worker: not restarted: no ro-worker user service is running here; restart the worker so it reads worker.env: systemctl --user restart ro-worker, or stop and start a worker you run by hand\n") {
		t.Fatalf("no service: %s", out.String())
	}

	if err := os.WriteFile(envFile, []byte(installed), 0o640); err != nil {
		t.Fatal(err)
	}
	f = &fakeRunsHost{restartErr: errors.New("systemctl --user restart ro-worker: Failed to connect to bus")}
	out.Reset()
	err := runsWith([]string{"on"}, &out, f.host())
	var status exitStatus
	if !errors.As(err, &status) || status != 1 {
		t.Fatalf("a failed restart: err = %v, want exit status 1", err)
	}
	if !strings.Contains(out.String(), "worker: not restarted (systemctl --user restart ro-worker: Failed to connect to bus); restart it yourself: systemctl --user restart ro-worker\n") {
		t.Fatalf("failed restart: %s", out.String())
	}
	if got := readFile(t, envFile); got != installed+"RO_MANAGED_RUNS=on\n" {
		t.Fatalf("the change was not kept:\n%s", got)
	}
}

// status says what the file asks for and what a run needs, as the
// worker's service sees it: the env file's variables count, this shell's
// do not; only a source's name is printed.
func TestRunsStatus(t *testing.T) {
	state := workerState(t)
	if err := signin.StoreSetupToken(state, token); err != nil {
		t.Fatal(err)
	}
	_, envFile := homeWithEnv(t, "RO_MANAGED_RUNS=on\nRO_WORKER_STATE_DIR="+state+"\nRO_RUNS_DIR=/srv/ro-runs\nOPENAI_API_KEY="+codexSecret+"\n")
	t.Setenv("ANTHROPIC_API_KEY", envSecret) // this shell's: not the service's
	f := &fakeRunsHost{runUserErr: errors.New("the user ro-run: user: unknown user ro-run (run `sudo ro-worker setup-run-user`)")}
	var out bytes.Buffer
	if err := runsWith([]string{"status"}, &out, f.host()); err != nil {
		t.Fatal(err)
	}
	want := "supervised runs: on (RO_MANAGED_RUNS=on in " + envFile + ")\n" +
		"run user: not ready: the user ro-run: user: unknown user ro-run (run `sudo ro-worker setup-run-user`) (only the mock agent runs without it)\n" +
		"sign-in claude-code: setup_token (stored with `ro-worker sign-in claude-code`)\n" +
		"sign-in codex: env (a key or token in the worker's environment)\n"
	if out.String() != want {
		t.Fatalf("status:\n%s\nwant:\n%s", out.String(), want)
	}
	if len(f.runsDirs) != 1 || f.runsDirs[0] != "/srv/ro-runs" || f.restarts != 0 {
		t.Fatalf("checked %v, %d restarts", f.runsDirs, f.restarts)
	}
	noSecrets(t, out.String())

	// Off, with nothing signed in: the env file's state directory is
	// install.sh's, which holds no token.
	_, envFile = homeWithEnv(t, "# RO_MANAGED_RUNS=on\n")
	t.Setenv("ANTHROPIC_API_KEY", envSecret)
	out.Reset()
	if err := runsWith([]string{"status"}, &out, (&fakeRunsHost{}).host()); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 4 ||
		lines[0] != "supervised runs: off (RO_MANAGED_RUNS is not on in "+envFile+"; turn them on with `ro-worker runs on`)" ||
		lines[1] != "run user: ready (ro-run, runs folder /var/lib/remote-orchestrator/runs)" ||
		!strings.HasPrefix(lines[2], "sign-in claude-code: none: no sign-in on this worker: ") ||
		!strings.HasPrefix(lines[3], "sign-in codex: none: no sign-in on this worker: ") {
		t.Fatalf("status off:\n%s", out.String())
	}
	noSecrets(t, out.String())
}

// --env-file names another file; a link is written through, and stays a
// link.
func TestRunsEnvFileFlagAndLinks(t *testing.T) {
	_, envFile := homeWithEnv(t, "A=1\n")
	link := filepath.Join(t.TempDir(), "worker.env")
	if err := os.Symlink(envFile, link); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runsWith([]string{"on", "--env-file", link}, &out, (&fakeRunsHost{restarted: true}).host()); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v, %v", fi, err)
	}
	if got := readFile(t, envFile); got != "A=1\nRO_MANAGED_RUNS=on\n" {
		t.Fatalf("through the link:\n%s", got)
	}
}

func TestRunsRefusals(t *testing.T) {
	home, envFile := homeWithEnv(t, "A=1\n")
	h := (&fakeRunsHost{restarted: true}).host()
	for _, args := range [][]string{{}, {"maybe"}, {"on", "extra"}, {"status", "--nope"}} {
		if err := runsWith(args, &bytes.Buffer{}, h); err == nil || !strings.Contains(err.Error(), "usage: ro-worker runs") {
			t.Errorf("%v: err = %v, want the usage", args, err)
		}
	}
	if err := run([]string{"runs"}); err == nil || !strings.Contains(err.Error(), "usage: ro-worker runs") {
		t.Errorf("ro-worker runs: err = %v, want the usage", err)
	}
	if err := runsWith([]string{"on", "--env-file", "worker.env"}, &bytes.Buffer{}, h); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("a relative --env-file: %v", err)
	}
	missing := filepath.Join(home, "missing.env")
	for _, sub := range []string{"on", "off", "status"} {
		err := runsWith([]string{sub, "--env-file", missing}, &bytes.Buffer{}, h)
		if err == nil || !strings.Contains(err.Error(), "no worker env file at "+missing) || !strings.Contains(err.Error(), "su - ro-agent") {
			t.Errorf("%s with no env file: %v", sub, err)
		}
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing env file was created")
	}
	if err := runsWith([]string{"on", "--env-file", filepath.Dir(envFile)}, &bytes.Buffer{}, h); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a folder: %v", err)
	}

	prev := ownedByMe
	ownedByMe = func(os.FileInfo) bool { return false }
	t.Cleanup(func() { ownedByMe = prev })
	if err := runsWith([]string{"on"}, &bytes.Buffer{}, h); err == nil || !strings.Contains(err.Error(), "belongs to another user") {
		t.Errorf("another user's env file: %v", err)
	}
	if got := readFile(t, envFile); got != "A=1\n" {
		t.Errorf("another user's env file was changed:\n%s", got)
	}
}
