package ci_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/ci"
)

// fakeRoot stands in for ro-deploy-request.path: when the request file
// changes it records the request in calls and answers with answer(ref).
type fakeRoot struct {
	request, result, calls string
	answer                 func(ref string) string

	stop chan struct{}
	done chan struct{}
}

func startFakeRoot(t *testing.T, request, result, calls string, answer func(string) string) *fakeRoot {
	t.Helper()
	r := &fakeRoot{request: request, result: result, calls: calls, answer: answer,
		stop: make(chan struct{}), done: make(chan struct{})}
	go r.loop()
	t.Cleanup(func() { close(r.stop); <-r.done })
	return r
}

func (r *fakeRoot) loop() {
	defer close(r.done)
	var seen time.Time
	for {
		select {
		case <-r.stop:
			return
		case <-time.After(5 * time.Millisecond):
		}
		fi, err := os.Stat(r.request)
		if err != nil || !fi.ModTime().After(seen) {
			continue
		}
		b, err := os.ReadFile(r.request)
		if err != nil || !strings.HasSuffix(string(b), "\n") {
			// Not written yet, or only truncated: the deployer's write
			// ends with a newline. Look again at the next poll.
			continue
		}
		seen = fi.ModTime()
		ref := strings.TrimSpace(string(b))
		appendLine(r.calls, "deploy "+ref)
		// The kernel's file clock is coarse: answer visibly later.
		time.Sleep(20 * time.Millisecond)
		if a := r.answer(ref); a != "" {
			_ = os.WriteFile(r.result, []byte(a+"\n"), 0o644)
		}
	}
}

// The deployer's write truncates the request file before it fills it, and
// the truncation alone moves the file's time; root's real path unit fires
// only once the file is closed. The fake must not take the empty file in
// between for a request, or it counts an ask that was never made.
func TestFakeRootIgnoresAHalfWrittenRequest(t *testing.T) {
	dir := t.TempDir()
	request, result, calls := filepath.Join(dir, "request"), filepath.Join(dir, "result"), filepath.Join(dir, "calls")
	startFakeRoot(t, request, result, calls, func(ref string) string { return "ok " + ref })

	f, err := os.OpenFile(request, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	// Several of the fake's polls see the empty file.
	time.Sleep(50 * time.Millisecond)
	if _, err := f.WriteString("abc123\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		if b, _ := os.ReadFile(result); string(b) == "ok abc123\n" {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("no answer; asked %q", readLines(t, calls))
		case <-time.After(5 * time.Millisecond):
		}
	}
	if got := readLines(t, calls); len(got) != 1 || got[0] != "deploy abc123" {
		t.Fatalf("root was asked %q, want one deploy of abc123", got)
	}
}

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

type mainFixture struct {
	origin string
	g      *fakeGitHub
	d      *ci.MainDeploy
	calls  string
}

// newMainFixture: origin's main has one commit, mirrored and fetched.
func newMainFixture(t *testing.T) (*mainFixture, string) {
	t.Helper()
	dir := t.TempDir()
	origin := filepath.Join(dir, "origin")
	git(t, dir, "init", "-q", "-b", "main", origin)
	git(t, origin, "commit", "-q", "--allow-empty", "-m", "one")
	g := newFakeGitHub("unused")
	f := &mainFixture{origin: origin, g: g, calls: filepath.Join(dir, "calls")}
	f.d = &ci.MainDeploy{
		GitHub:     g,
		Mirror:     ci.Mirror{Dir: filepath.Join(dir, "repo.git"), URL: origin},
		Request:    filepath.Join(dir, "deploy-request"),
		Result:     filepath.Join(dir, "result"),
		State:      filepath.Join(dir, "logs", "main-deploy"),
		Wait:       5 * time.Second,
		Poll:       5 * time.Millisecond,
		Tries:      3,
		Backoff:    time.Minute,
		MaxBackoff: 90 * time.Second,
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	f.fetch(t)
	return f, git(t, origin, "rev-parse", "HEAD")
}

func (f *mainFixture) fetch(t *testing.T) {
	t.Helper()
	if err := f.d.Mirror.Fetch(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// commit adds a commit to origin's main and fetches it.
func (f *mainFixture) commit(t *testing.T, msg string) string {
	t.Helper()
	git(t, f.origin, "commit", "-q", "--allow-empty", "-m", msg)
	f.fetch(t)
	return git(t, f.origin, "rev-parse", "HEAD")
}

func TestMainIsDeployedOnlyOnceAllFiveChecksPass(t *testing.T) {
	f, head := newMainFixture(t)
	ctx := context.Background()

	if sha, ok, err := f.d.Next(ctx); err != nil || ok {
		t.Fatalf("Next = %q %v %v, want nothing before any check", sha, ok, err)
	}
	// Four green and one pending: still not.
	f.g.setAll(head, ci.StateSuccess)
	_ = f.g.SetStatus(ctx, head, "Generated code", ci.StatePending, "")
	if _, ok, _ := f.d.Next(ctx); ok {
		t.Fatal("Next with a pending check: want nothing")
	}
	// A failed check: never, while it stays red.
	_ = f.g.SetStatus(ctx, head, "Generated code", ci.StateFailure, "")
	for range 2 {
		if _, ok, _ := f.d.Next(ctx); ok {
			t.Fatal("Next with a failed check: want nothing")
		}
	}
	// Run again and green (a flaky test): now it is.
	_ = f.g.SetStatus(ctx, head, "Generated code", ci.StateSuccess, "")
	if sha, ok, err := f.d.Next(ctx); err != nil || !ok || sha != head {
		t.Fatalf("Next = %q %v %v, want %s", sha, ok, err, head)
	}
}

func TestMainDeploysTheNewestHeadOnlyAndNeverAsksTwice(t *testing.T) {
	f, first := newMainFixture(t)
	ctx := context.Background()
	startFakeRoot(t, f.d.Request, f.d.Result, f.calls, func(ref string) string { return "ok " + ref })

	// main moves on while the first commit's checks run: the first is
	// never deployed, even once green, and the second waits for its own.
	second := f.commit(t, "two")
	f.g.setAll(first, ci.StateSuccess)
	if sha, ok, _ := f.d.Next(ctx); ok {
		t.Fatalf("Next = %s, want nothing: %s is not the head any more", sha, first)
	}
	f.g.setAll(second, ci.StateSuccess)
	sha, ok, err := f.d.Next(ctx)
	if err != nil || !ok || sha != second {
		t.Fatalf("Next = %q %v %v, want %s", sha, ok, err, second)
	}
	outcome, err := f.d.Deploy(ctx, sha)
	if err != nil || outcome != ci.DeployOK {
		t.Fatalf("Deploy = %q %v, want ok", outcome, err)
	}
	if got := readLines(t, f.calls); len(got) != 1 || got[0] != "deploy "+second {
		t.Errorf("root was asked %q, want one deploy of %s", got, second)
	}
	if b, _ := os.ReadFile(f.d.State); string(b) != second+" ok 1 0\n" {
		t.Errorf("state = %q", b)
	}
	// Deployed: not asked for again.
	if sha, ok, _ := f.d.Next(ctx); ok {
		t.Fatalf("Next = %s after it was deployed, want nothing", sha)
	}
}

func TestAFailedOrSkippedHeadIsNotAskedForAgainButTheNextIs(t *testing.T) {
	for _, outcome := range []string{ci.DeployFailed, ci.DeploySkipped} {
		t.Run(outcome, func(t *testing.T) {
			f, head := newMainFixture(t)
			ctx := context.Background()
			startFakeRoot(t, f.d.Request, f.d.Result, f.calls, func(ref string) string { return outcome + " " + ref })
			f.g.setAll(head, ci.StateSuccess)
			if got, err := f.d.Deploy(ctx, head); err != nil || got != outcome {
				t.Fatalf("Deploy = %q %v, want %s", got, err, outcome)
			}
			if sha, ok, _ := f.d.Next(ctx); ok {
				t.Fatalf("Next = %s, want nothing: it was answered %s", sha, outcome)
			}
			next := f.commit(t, "fix")
			f.g.setAll(next, ci.StateSuccess)
			if sha, ok, _ := f.d.Next(ctx); !ok || sha != next {
				t.Errorf("Next = %q %v, want the new head %s", sha, ok, next)
			}
		})
	}
}

// Only an answer about this commit, written after this request, counts. No
// answer in time is asked for once more; a second time it is final.
func TestDeployWaitsForItsOwnAnswerAndGivesUpAfterTwoSilences(t *testing.T) {
	f, head := newMainFixture(t)
	ctx := context.Background()
	f.d.Wait = 300 * time.Millisecond
	f.g.setAll(head, ci.StateSuccess)
	// An earlier answer for the same commit, older than the request.
	if err := os.WriteFile(f.d.Result, []byte("ok "+head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(f.d.Result, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Deploy(ctx, head); err == nil || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("Deploy with only a stale answer = %v, want no answer", err)
	}
	if sha, ok, _ := f.d.Next(ctx); !ok || sha != head {
		t.Fatalf("Next = %q %v, want %s asked for once more", sha, ok, head)
	}

	// A fresh answer about another commit does not count either: the
	// second silence is final.
	startFakeRoot(t, f.d.Request, f.d.Result, f.calls, func(string) string { return "ok v1.2.3" })
	if outcome, err := f.d.Deploy(ctx, head); err != nil || outcome != ci.DeployTimeout {
		t.Fatalf("Deploy = %q %v, want %s", outcome, err, ci.DeployTimeout)
	}
	if sha, ok, _ := f.d.Next(ctx); ok {
		t.Errorf("Next = %s after two silences, want nothing", sha)
	}
}

// "retry" (nothing changed on root) is asked for again after a doubling,
// capped backoff, and gives up after Tries asks; a new head starts afresh.
func TestARetryAnswerBacksOffAndIsBounded(t *testing.T) {
	f, head := newMainFixture(t)
	ctx := context.Background()
	now := time.Unix(1_000_000, 0)
	f.d.Now = func() time.Time { return now }
	startFakeRoot(t, f.d.Request, f.d.Result, f.calls, func(ref string) string { return "retry " + ref })
	f.g.setAll(head, ci.StateSuccess)

	for i, wait := range []time.Duration{time.Minute, 90 * time.Second} {
		if outcome, err := f.d.Deploy(ctx, head); err != nil || outcome != ci.DeployRetry {
			t.Fatalf("ask %d: Deploy = %q %v, want retry", i+1, outcome, err)
		}
		now = now.Add(wait - time.Second)
		if _, ok, _ := f.d.Next(ctx); ok {
			t.Fatalf("ask %d: Next during the backoff: want nothing", i+1)
		}
		now = now.Add(time.Second)
		if sha, ok, _ := f.d.Next(ctx); !ok || sha != head {
			t.Fatalf("ask %d: Next after %s = %q %v, want %s again", i+1, wait, sha, ok, head)
		}
	}
	if outcome, err := f.d.Deploy(ctx, head); err != nil || outcome != ci.DeployGaveUp {
		t.Fatalf("third ask: Deploy = %q %v, want %s", outcome, err, ci.DeployGaveUp)
	}
	now = now.Add(time.Hour)
	if sha, ok, _ := f.d.Next(ctx); ok {
		t.Fatalf("Next = %s after giving up, want nothing", sha)
	}
	if got := len(readLines(t, f.calls)); got != 3 {
		t.Errorf("root was asked %d times, want 3", got)
	}

	next := f.commit(t, "next")
	f.g.setAll(next, ci.StateSuccess)
	if outcome, err := f.d.Deploy(ctx, next); err != nil || outcome != ci.DeployRetry {
		t.Fatalf("new head: Deploy = %q %v, want a first retry", outcome, err)
	}
	if b, _ := os.ReadFile(f.d.State); !strings.HasPrefix(string(b), next+" retry 1 ") {
		t.Errorf("state = %q, want the new head's first ask", b)
	}
}

// A state written before retries were recorded ("<sha> ok") is final.
func TestAnOlderStateIsFinal(t *testing.T) {
	f, head := newMainFixture(t)
	f.g.setAll(head, ci.StateSuccess)
	if err := os.MkdirAll(filepath.Dir(f.d.State), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.d.State, []byte(head+" ok\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if sha, ok, _ := f.d.Next(context.Background()); ok {
		t.Errorf("Next = %s, want nothing", sha)
	}
}

func TestDeployRefusesAnythingButAFullCommit(t *testing.T) {
	f, head := newMainFixture(t)
	for _, ref := range []string{"", head[:12], "v1.2.3", head + "\nv1.2.3", strings.ToUpper(head), "--help"} {
		if _, err := f.d.Deploy(context.Background(), ref); err == nil {
			t.Errorf("Deploy(%q): no error", ref)
		}
	}
	if _, err := os.Stat(f.d.Request); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a request was written: %v", err)
	}
}

// The release loop takes tags first, then the head of main: a tag deploy and
// a main deploy are never asked for at once.
func TestWatchReleasesTagsBeforeDeployingMain(t *testing.T) {
	f, shas := newReleaseFixture(t)
	head := shas["v0.3.0-rc1"] // the head of main
	dir := filepath.Dir(f.r.LogDir)
	f.r.Main = &ci.MainDeploy{
		GitHub:     f.g,
		Mirror:     f.r.Mirror,
		Request:    filepath.Join(dir, "deploy-request"),
		Result:     filepath.Join(dir, "result"),
		State:      filepath.Join(f.r.LogDir, "main-deploy"),
		Wait:       5 * time.Second,
		Poll:       5 * time.Millisecond,
		Tries:      3,
		Backoff:    time.Minute,
		MaxBackoff: time.Minute,
		Log:        f.r.Log,
	}
	startFakeRoot(t, f.r.Main.Request, f.r.Main.Result, f.calls, func(ref string) string { return "ok " + ref })
	f.g.setAll(shas["v0.2.0"], ci.StateSuccess)
	f.g.setAll(head, ci.StateSuccess)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = f.r.Watch(ctx, 10*time.Millisecond)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, _ := os.ReadFile(f.r.Main.State); string(b) == head+" ok 1 0\n" {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			wg.Wait()
			t.Fatalf("main not deployed; calls %q", readLines(t, f.calls))
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	wg.Wait()
	want := []string{"v0.2.0 " + shas["v0.2.0"], "v0.3.0-rc1 " + head, "deploy " + head}
	if got := readLines(t, f.calls); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %q, want %q", got, want)
	}
}
