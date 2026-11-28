package ci_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/ci"
)

type autoFixture struct {
	origin string
	g      *fakeGitHub
	r      *ci.Releaser
	clock  time.Time
}

// newAutoFixture: main has v0.4.0 (released) and v0.3.0 before it.
func newAutoFixture(t *testing.T) *autoFixture {
	t.Helper()
	f, _ := newReleaseFixture(t)
	dir := t.TempDir()
	origin := filepath.Join(dir, "origin")
	git(t, dir, "init", "-q", "-b", "main", origin)
	for _, tag := range []string{"v0.3.0", "v0.4.0"} {
		commitFile(t, origin, "go/internal/worker/x.go", tag)
		git(t, origin, "tag", tag)
	}
	if err := os.MkdirAll(f.r.LogDir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"v0.3.0", "v0.4.0"} {
		if err := os.WriteFile(filepath.Join(f.r.LogDir, tag+".done"), nil, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	f.r.Mirror = ci.Mirror{Dir: filepath.Join(dir, "repo.git"), URL: origin}
	a := &autoFixture{origin: origin, g: f.g, r: f.r, clock: time.Unix(1_800_000_000, 0)}
	f.r.Auto = &ci.AutoTag{
		GitHub: f.g, Mirror: f.r.Mirror, PushURL: origin, RetryAfter: 15 * time.Minute,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return a.clock },
	}
	return a
}

func commitFile(t *testing.T, repo, path, body string) string {
	t.Helper()
	full := filepath.Join(repo, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", body)
	return git(t, repo, "rev-parse", "HEAD")
}

// look runs one pass of the Releaser's loop: Next, then the auto tag.
func (a *autoFixture) look(t *testing.T) bool {
	t.Helper()
	if tag, ok, err := a.r.Next(context.Background()); err != nil || ok {
		t.Fatalf("Next = %v %v %v, want nothing ready", tag, ok, err)
	}
	return a.r.AutoTagForTest(context.Background())
}

func (a *autoFixture) tagAt(t *testing.T, name string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", a.origin, "rev-parse", "-q", "--verify", "refs/tags/"+name+"^{commit}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func TestAGreenHeadThatChangedWorkerCodeIsTaggedAndReleased(t *testing.T) {
	a := newAutoFixture(t)
	commitFile(t, a.origin, "go/internal/worker/daemon/d.go", "worker change")
	head := commitFile(t, a.origin, "docs/x.md", "docs after it") // the release still takes the worker change

	if a.look(t) {
		t.Fatal("tagged a head whose checks have not run")
	}
	a.g.setAll(head, ci.StateSuccess)
	if !a.look(t) {
		t.Fatal("a green head with a worker change was not tagged")
	}
	if got := a.tagAt(t, "v0.4.1"); got != head {
		t.Fatalf("v0.4.1 at %q, want the head %s", got, head)
	}

	// The Releaser then releases it like any tag.
	tag, ok, err := a.r.Next(context.Background())
	if err != nil || !ok || tag != (ci.Tag{Name: "v0.4.1", SHA: head}) {
		t.Fatalf("Next = %v %v %v, want v0.4.1", tag, ok, err)
	}
	// While it is unreleased, nothing more is tagged.
	if a.r.AutoTagForTest(context.Background()) {
		t.Error("tagged again while v0.4.1 waits to be released")
	}
	if err := a.r.Release(context.Background(), tag); err != nil {
		t.Fatal(err)
	}
	if a.look(t) {
		t.Error("tagged a head that is already a release")
	}
}

func TestOnlyWhatAWorkerDownloadsCutsARelease(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"go/internal/worker/pty/pty.go", true},
		{"go/cmd/ro/main.go", true},
		{"go/internal/platform/version/v.go", true},
		{"go/go.mod", true},
		{"protocol/proto/orchestrator/worker/v1/worker.proto", true},
		{"protocol/openapi/openapi.yaml", true},
		{"scripts/install.sh", true},
		{"scripts/release/build.sh", true},
		{"go/internal/newpackage/x.go", true}, // unknown: yes
		{"go/internal/controlplane/api/api.go", false},
		{"go/cmd/control-plane/main.go", false},
		{"go/internal/ci/ci.go", false},
		{"go/cmd/ro-ci/main.go", false},
		{"go/cmd/ro-release-sign/main.go", false},
		{"go/internal/worker/pty/pty_test.go", false},
		{"go/internal/worker/files/testdata/a.txt", false},
		{"go/.golangci.yml", false},
		{"apps/web/app/page.tsx", false},
		{"docs/context/STATUS.md", false},
		{"infra/ci/install.sh", false},
		{"scripts/dev.sh", false},
	} {
		if got := ci.WorkerFacing(tc.path); got != tc.want {
			t.Errorf("WorkerFacing(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	a := newAutoFixture(t)
	commitFile(t, a.origin, "go/internal/controlplane/api/api.go", "control plane only")
	head := commitFile(t, a.origin, "apps/web/page.tsx", "web only")
	a.g.setAll(head, ci.StateSuccess)
	if a.look(t) || a.tagAt(t, "v0.4.1") != "" {
		t.Fatal("tagged a head that changed nothing a worker downloads")
	}
	head = commitFile(t, a.origin, "scripts/install.sh", "installer")
	a.g.setAll(head, ci.StateSuccess)
	if !a.look(t) || a.tagAt(t, "v0.4.1") != head {
		t.Fatal("an install.sh change was not tagged")
	}
}

func TestAutoTagHoldsBack(t *testing.T) {
	t.Run("a red check", func(t *testing.T) {
		a := newAutoFixture(t)
		head := commitFile(t, a.origin, "go/internal/worker/x.go", "change")
		a.g.setAll(head, ci.StateSuccess)
		_ = a.g.SetStatus(context.Background(), head, "Python", ci.StateFailure, "")
		if a.look(t) {
			t.Error("tagged a red head")
		}
	})
	t.Run("a tag waiting on its checks", func(t *testing.T) {
		a := newAutoFixture(t)
		commitFile(t, a.origin, "go/internal/worker/x.go", "change")
		git(t, a.origin, "tag", "v0.5.0")
		head := commitFile(t, a.origin, "go/internal/worker/y.go", "another")
		a.g.setAll(head, ci.StateSuccess)
		if a.look(t) {
			t.Error("tagged while v0.5.0 waits")
		}
	})
	t.Run("the next version already taken off main", func(t *testing.T) {
		a := newAutoFixture(t)
		git(t, a.origin, "checkout", "-q", "-b", "side")
		commitFile(t, a.origin, "go/internal/worker/s.go", "side")
		git(t, a.origin, "tag", "v0.4.1")
		git(t, a.origin, "checkout", "-q", "main")
		head := commitFile(t, a.origin, "go/internal/worker/x.go", "change")
		a.g.setAll(head, ci.StateSuccess)
		// v0.4.1 is not on main: Next marks it failed, and the auto tag
		// does not move it.
		if _, ok, _ := a.r.Next(context.Background()); ok {
			t.Fatal("Next released a tag off main")
		}
		if a.r.AutoTagForTest(context.Background()) {
			t.Error("pushed over an existing tag")
		}
		if got := a.tagAt(t, "v0.4.1"); got == head {
			t.Error("v0.4.1 moved")
		}
	})
	t.Run("a pre-release is the newest version on main", func(t *testing.T) {
		a := newAutoFixture(t)
		commitFile(t, a.origin, "go/internal/worker/x.go", "change")
		git(t, a.origin, "tag", "v0.5.0-rc1")
		if err := os.WriteFile(filepath.Join(a.r.LogDir, "v0.5.0-rc1.done"), nil, 0o640); err != nil {
			t.Fatal(err)
		}
		head := commitFile(t, a.origin, "go/internal/worker/y.go", "after the rc")
		a.g.setAll(head, ci.StateSuccess)
		if a.look(t) || a.tagAt(t, "v0.4.1") != "" {
			t.Error("cut a patch below the pre-release")
		}
	})
	t.Run("no release on main yet", func(t *testing.T) {
		a := newAutoFixture(t)
		dir := t.TempDir()
		fresh := filepath.Join(dir, "fresh")
		git(t, dir, "init", "-q", "-b", "main", fresh)
		head := commitFile(t, fresh, "go/internal/worker/x.go", "first")
		a.r.Mirror.URL, a.r.Mirror.Dir = fresh, filepath.Join(dir, "m.git")
		a.r.Auto.Mirror, a.r.Auto.PushURL = a.r.Mirror, fresh
		a.g.setAll(head, ci.StateSuccess)
		if a.look(t) {
			t.Error("tagged with no release to count from")
		}
	})
}

// A worker change whose release failed is still unreleased: later heads
// count from the last release that went out, and take the next number.
func TestAfterAFailedReleaseWorkerChangesStillCount(t *testing.T) {
	a := newAutoFixture(t)
	t.Setenv("FAIL_TAG", "v0.4.1")
	head := commitFile(t, a.origin, "go/internal/worker/x.go", "worker change")
	a.g.setAll(head, ci.StateSuccess)
	if !a.look(t) {
		t.Fatal("not tagged")
	}
	tag, ok, err := a.r.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next = %v %v %v", tag, ok, err)
	}
	if err := a.r.Release(context.Background(), tag); err == nil {
		t.Fatal("the release did not fail")
	}
	if a.look(t) {
		t.Fatal("tagged the failed release's own commit again")
	}
	head = commitFile(t, a.origin, "docs/x.md", "docs only")
	a.g.setAll(head, ci.StateSuccess)
	if !a.look(t) || a.tagAt(t, "v0.4.2") != head {
		t.Fatal("the worker change behind the failed v0.4.1 was not released with the next head")
	}
}

func TestAFailedPushIsTriedAgainAfterAWait(t *testing.T) {
	a := newAutoFixture(t)
	head := commitFile(t, a.origin, "go/internal/worker/x.go", "change")
	a.g.setAll(head, ci.StateSuccess)
	a.r.Auto.PushURL = filepath.Join(t.TempDir(), "nowhere")
	if a.look(t) {
		t.Fatal("a failed push reported a tag")
	}
	a.r.Auto.PushURL = a.origin
	a.clock = a.clock.Add(14 * time.Minute)
	if a.look(t) {
		t.Fatal("tried again before RetryAfter")
	}
	a.clock = a.clock.Add(2 * time.Minute)
	if !a.look(t) || a.tagAt(t, "v0.4.1") != head {
		t.Fatal("not tried again after RetryAfter")
	}
}

// WorkerFacing leaves out whole Go directories; none may be one that ro or
// ro-worker builds from, or a change there would ship without a release.
func TestWorkerBinariesBuildNothingAutoTagLeavesOut(t *testing.T) {
	// Releases build for linux and darwin (scripts/release/build.sh).
	var out []byte
	for _, goos := range []string{"linux", "darwin"} {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "../../cmd/ro", "../../cmd/ro-worker")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "CGO_ENABLED=0")
		b, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list for %s: %v", goos, err)
		}
		out = append(out, b...)
	}
	const module = "github.com/Harshksaw/agent-control-pane/go/"
	var n int
	for line := range strings.Lines(string(out)) {
		pkg, ok := strings.CutPrefix(strings.TrimSpace(line), module)
		if !ok {
			continue
		}
		n++
		for _, dir := range ci.NotWorkerDirs() {
			if strings.HasPrefix("go/"+pkg+"/", dir) {
				t.Errorf("%s is built into a worker binary, but %s is left out of auto releases", pkg, dir)
			}
		}
		if !ci.WorkerFacing("go/" + pkg + "/x.go") {
			t.Errorf("a change in %s, which a worker binary builds from, would not cut a release", pkg)
		}
	}
	if n < 10 {
		t.Fatalf("go list found %d of this module's packages; the test is not looking", n)
	}
}

func TestSSHCommandForRefusesPathsTheShellWouldSplit(t *testing.T) {
	dir := t.TempDir()
	key, hosts := filepath.Join(dir, "key"), filepath.Join(dir, "hosts")
	for _, p := range []string{key, hosts} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd, err := ci.SSHCommandFor(key, hosts)
	if err != nil || !strings.Contains(cmd, "-i "+key) || !strings.Contains(cmd, "StrictHostKeyChecking=yes") ||
		!strings.Contains(cmd, "UserKnownHostsFile="+hosts) {
		t.Fatalf("SSHCommandFor = %q %v", cmd, err)
	}
	for _, bad := range []string{key + " -o ProxyCommand=x", key + ";id", "$HOME/k", ""} {
		if _, err := ci.SSHCommandFor(bad, hosts); err == nil {
			t.Errorf("SSHCommandFor(%q) accepted", bad)
		}
	}
	if _, err := ci.SSHCommandFor(filepath.Join(dir, "missing"), hosts); err == nil {
		t.Error("a missing key accepted")
	}
}
