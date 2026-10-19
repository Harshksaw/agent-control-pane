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

	"github.com/Harshksaw/agent-control-pane/go/internal/ci"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

type releaseFixture struct {
	origin string
	g      *fakeGitHub
	r      *ci.Releaser
	calls  string // what the release command was run with, one line each
}

// newReleaseFixture: main has commits for v0.1.0 (published), v0.2.0 (a
// lightweight tag) and v0.3.0-rc1 (annotated); a side branch has v9.9.9.
func newReleaseFixture(t *testing.T) (*releaseFixture, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	origin := filepath.Join(dir, "origin")
	git(t, dir, "init", "-q", "-b", "main", origin)
	shas := map[string]string{}
	for _, tag := range []string{"v0.1.0", "v0.2.0", "v0.3.0-rc1"} {
		git(t, origin, "commit", "-q", "--allow-empty", "-m", tag)
		shas[tag] = git(t, origin, "rev-parse", "HEAD")
		if tag == "v0.3.0-rc1" {
			git(t, origin, "tag", "-a", "-m", tag, tag)
		} else {
			git(t, origin, "tag", tag)
		}
	}
	git(t, origin, "tag", "not-a-version")
	git(t, origin, "checkout", "-q", "-b", "side")
	git(t, origin, "commit", "-q", "--allow-empty", "-m", "side")
	shas["v9.9.9"] = git(t, origin, "rev-parse", "HEAD")
	git(t, origin, "tag", "v9.9.9")
	git(t, origin, "checkout", "-q", "main")

	downloads := filepath.Join(dir, "downloads")
	if err := os.MkdirAll(filepath.Join(downloads, "v0.1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "release.sh")
	body := "#!/bin/sh\necho \"$1 $2\" >>" + calls + "\necho building $1\n[ \"$1\" != \"$FAIL_TAG\" ]\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	g := newFakeGitHub("unused")
	r := &ci.Releaser{
		GitHub:    g,
		Mirror:    ci.Mirror{Dir: filepath.Join(dir, "repo.git"), URL: origin},
		Downloads: downloads,
		Command:   []string{"sh", script},
		LogDir:    filepath.Join(dir, "logs"),
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return &releaseFixture{origin: origin, g: g, r: r, calls: calls}, shas
}

func TestReleaserTakesTagsInOrderOnceTheirChecksPass(t *testing.T) {
	f, shas := newReleaseFixture(t)
	ctx := context.Background()

	// v0.1.0 is published; v0.2.0's checks have not finished: nothing yet,
	// and v0.3.0-rc1, though green, waits behind it.
	f.g.setAll(shas["v0.3.0-rc1"], ci.StateSuccess)
	if tag, ok, err := f.r.Next(ctx); err != nil || ok {
		t.Fatalf("Next = %v %v %v, want nothing while v0.2.0 is unchecked", tag, ok, err)
	}

	f.g.setAll(shas["v0.2.0"], ci.StateSuccess)
	tag, ok, err := f.r.Next(ctx)
	if err != nil || !ok || tag != (ci.Tag{Name: "v0.2.0", SHA: shas["v0.2.0"]}) {
		t.Fatalf("Next = %v %v %v, want v0.2.0", tag, ok, err)
	}
	if err := f.r.Release(ctx, tag); err != nil {
		t.Fatal(err)
	}

	// The annotated tag resolves to its commit, not the tag object.
	tag, ok, err = f.r.Next(ctx)
	if err != nil || !ok || tag != (ci.Tag{Name: "v0.3.0-rc1", SHA: shas["v0.3.0-rc1"]}) {
		t.Fatalf("Next = %v %v %v, want v0.3.0-rc1 at its commit", tag, ok, err)
	}
	b, err := os.ReadFile(filepath.Join(f.r.LogDir, "v0.2.0.log"))
	if err != nil || string(b) != "building v0.2.0\n" {
		t.Errorf("log = %q %v", b, err)
	}
	if b, _ := os.ReadFile(f.calls); string(b) != "v0.2.0 "+shas["v0.2.0"]+"\n" {
		t.Errorf("command ran with %q", b)
	}
}

func TestReleaserPassesOverTagsThatMayNeverBeReleased(t *testing.T) {
	f, shas := newReleaseFixture(t)
	ctx := context.Background()
	f.g.setAll(shas["v0.2.0"], ci.StateSuccess)
	_ = f.g.SetStatus(ctx, shas["v0.2.0"], "Go", ci.StateFailure, "")
	f.g.setAll(shas["v0.3.0-rc1"], ci.StateSuccess)
	f.g.setAll(shas["v9.9.9"], ci.StateSuccess)

	tag, ok, err := f.r.Next(ctx)
	if err != nil || !ok || tag.Name != "v0.3.0-rc1" {
		t.Fatalf("Next = %v %v %v, want v0.3.0-rc1 past the failed v0.2.0", tag, ok, err)
	}
	for name, why := range map[string]string{"v0.2.0": "check Go is failure", "v9.9.9": ""} {
		b, err := os.ReadFile(filepath.Join(f.r.LogDir, name+".failed"))
		if name == "v9.9.9" {
			// Not reached yet: v0.3.0-rc1 is ready first.
			if err == nil {
				t.Errorf("v9.9.9 marked before its turn: %s", b)
			}
			continue
		}
		if err != nil || !strings.Contains(string(b), why) {
			t.Errorf("%s marker = %q %v, want %q", name, b, err, why)
		}
	}

	if err := os.MkdirAll(filepath.Join(f.r.Downloads, "v0.3.0-rc1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if tag, ok, _ := f.r.Next(ctx); ok {
		t.Errorf("Next = %v: v9.9.9 is not on main", tag)
	}
	if b, err := os.ReadFile(filepath.Join(f.r.LogDir, "v9.9.9.failed")); err != nil || !strings.Contains(string(b), "not on main") {
		t.Errorf("v9.9.9 marker = %q %v", b, err)
	}
}

// A release that published its files and then failed (the deploy, say)
// is picked up again: its folder alone does not make it done.
func TestAReleaseThatStoppedAfterPublishingIsPickedUp(t *testing.T) {
	f, shas := newReleaseFixture(t)
	ctx := context.Background()
	f.g.setAll(shas["v0.2.0"], ci.StateSuccess)
	if err := os.MkdirAll(filepath.Join(f.r.Downloads, "v0.2.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.r.LogDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.r.LogDir, "v0.2.0.log"), []byte("deploy timed out\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	tag, ok, err := f.r.Next(ctx)
	if err != nil || !ok || tag.Name != "v0.2.0" {
		t.Fatalf("Next = %v %v %v, want v0.2.0 again", tag, ok, err)
	}
	if err := f.r.Release(ctx, tag); err != nil {
		t.Fatal(err)
	}
	f.g.setAll(shas["v0.3.0-rc1"], ci.StateSuccess)
	if tag, ok, _ := f.r.Next(ctx); !ok || tag.Name != "v0.3.0-rc1" {
		t.Errorf("after the release finished, Next = %v %v, want v0.3.0-rc1", tag, ok)
	}
}

func TestAFailedReleaseIsNotRetriedUntilAsked(t *testing.T) {
	f, shas := newReleaseFixture(t)
	ctx := context.Background()
	t.Setenv("FAIL_TAG", "v0.2.0")
	f.g.setAll(shas["v0.2.0"], ci.StateSuccess)

	tag, _, _ := f.r.Next(ctx)
	if err := f.r.Release(ctx, tag); err == nil || !strings.Contains(err.Error(), "v0.2.0.log") {
		t.Fatalf("Release = %v, want a failure naming the log", err)
	}
	if tag, ok, _ := f.r.Next(ctx); ok && tag.Name == "v0.2.0" {
		t.Error("a failed release was picked again")
	}
	if err := f.r.Retry("v0.2.0"); err != nil {
		t.Fatal(err)
	}
	if tag, ok, _ := f.r.Next(ctx); !ok || tag.Name != "v0.2.0" {
		t.Errorf("after Retry, Next = %v %v, want v0.2.0", tag, ok)
	}
	if err := f.r.Retry("v0.2.0"); err == nil {
		t.Error("Retry of a tag not marked failed: no error")
	}
	if err := f.r.Retry("../etc"); err == nil {
		t.Error("Retry of a non-version: no error")
	}
}
