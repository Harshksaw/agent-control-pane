package ci_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/ci"
)

// fakeGitHub is GitHub in memory. Its fields may change while a run is in
// progress (a push to a pull request), so every access holds mu.
type fakeGitHub struct {
	mu       sync.Mutex
	main     string
	pulls    []ci.Pull
	closed   map[int]bool
	statuses map[string]map[string]string // sha → context → state
	descs    map[string]map[string]string // sha → context → description
	posts    int
	failSet  error
}

func newFakeGitHub(main string, pulls ...ci.Pull) *fakeGitHub {
	return &fakeGitHub{main: main, pulls: pulls, closed: map[int]bool{},
		statuses: map[string]map[string]string{}, descs: map[string]map[string]string{}}
}

func (g *fakeGitHub) MainHead(context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.main, nil
}

func (g *fakeGitHub) OpenPulls(context.Context) ([]ci.Pull, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]ci.Pull{}, g.pulls...), nil
}

func (g *fakeGitHub) PullHead(_ context.Context, n int) (string, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.pulls {
		if p.Number == n {
			return p.HeadSHA, !g.closed[n], nil
		}
	}
	return "", false, nil
}

func (g *fakeGitHub) Statuses(_ context.Context, sha string) (map[string]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]string{}
	for k, v := range g.statuses[sha] {
		out[k] = v
	}
	return out, nil
}

func (g *fakeGitHub) SetStatus(_ context.Context, sha, context, state, desc string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failSet != nil {
		return g.failSet
	}
	if g.statuses[sha] == nil {
		g.statuses[sha], g.descs[sha] = map[string]string{}, map[string]string{}
	}
	g.statuses[sha][context], g.descs[sha][context] = state, desc
	g.posts++
	return nil
}

func (g *fakeGitHub) state(sha, context string) (string, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statuses[sha][context], g.descs[sha][context]
}

func (g *fakeGitHub) setAll(sha, state string) {
	for _, c := range ci.Checks {
		_ = g.SetStatus(context.Background(), sha, c.Name, state, "")
	}
}

func (g *fakeGitHub) push(pr int, sha string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := range g.pulls {
		if g.pulls[i].Number == pr {
			g.pulls[i].HeadSHA = sha
		}
	}
}

// fakeRunner passes every check unless told otherwise, writing a line of
// log, and records what it ran.
type fakeRunner struct {
	mu    sync.Mutex
	ran   []string // "<check id>@<sha>"
	fail  map[string]string
	block map[string]chan struct{} // a check that waits until closed or cancelled
}

func (r *fakeRunner) Run(ctx context.Context, c ci.Check, j ci.Job, log io.Writer) error {
	r.mu.Lock()
	r.ran = append(r.ran, c.ID+"@"+j.SHA)
	out, fails := r.fail[c.ID]
	wait := r.block[c.ID]
	r.mu.Unlock()
	fmt.Fprintf(log, "running %s on %s\n", c.ID, j.SHA)
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if fails {
		_, _ = io.WriteString(log, out)
		return exec.Command("false").Run() // a real *exec.ExitError
	}
	return nil
}

func (r *fakeRunner) runs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.ran...)
}

func newService(t *testing.T, g ci.GitHub, r ci.Runner) *ci.Service {
	return &ci.Service{GitHub: g, Runner: r, LogDir: t.TempDir(), Timeout: time.Minute,
		Recheck: 5 * time.Millisecond, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestNextPicksMainThenPullRequestsAndSkipsCheckedCommits(t *testing.T) {
	ctx := context.Background()
	g := newFakeGitHub("main1", ci.Pull{Number: 7, HeadSHA: "pr7"}, ci.Pull{Number: 3, HeadSHA: "pr3"})
	s := newService(t, g, &fakeRunner{})

	want := []ci.Job{{SHA: "main1"}, {SHA: "pr7", PR: 7}, {SHA: "pr3", PR: 3}}
	for _, w := range want {
		j, ok, err := s.Next(ctx)
		if err != nil || !ok || j != w {
			t.Fatalf("Next = %v %v %v, want %v", j, ok, err, w)
		}
		g.setAll(j.SHA, ci.StateSuccess)
	}
	if j, ok, _ := s.Next(ctx); ok {
		t.Fatalf("Next = %v with everything checked, want nothing", j)
	}

	// A failed or errored check is a result: not run again by itself.
	g.setAll("main1", ci.StateFailure)
	if j, ok, _ := s.Next(ctx); ok {
		t.Errorf("Next = %v after a failure, want nothing", j)
	}
	// One status left pending (ro-ci restarted mid-run), or missing: again.
	_ = g.SetStatus(ctx, "pr3", "Python", ci.StatePending, "")
	if j, ok, _ := s.Next(ctx); !ok || j.SHA != "pr3" {
		t.Errorf("Next = %v %v with a stale pending status, want pr3", j, ok)
	}
}

func TestAFinishedCommitIsNotCheckedAgainWhileGitHubLags(t *testing.T) {
	ctx := context.Background()
	g := newFakeGitHub("main1", ci.Pull{Number: 7, HeadSHA: "pr7"})
	r := &fakeRunner{}
	s := newService(t, g, r)

	if passed, err := s.Run(ctx, ci.Job{SHA: "main1"}); err != nil || !passed {
		t.Fatalf("Run = %v %v, want passed", passed, err)
	}
	// GitHub's combined status still reads pending a moment after the
	// results were posted (10 Nov: main@8986c02 was checked twice).
	g.setAll("main1", ci.StatePending)
	if j, ok, err := s.Next(ctx); err != nil || !ok || j.SHA != "pr7" {
		t.Fatalf("Next = %v %v %v, want pr7, not main1 again", j, ok, err)
	}

	// A run that stopped early (superseded) is not finished: its new head is
	// another commit, and the old one is no longer offered.
	g.push(7, "pr7b")
	if j, ok, _ := s.Next(ctx); !ok || j.SHA != "pr7b" {
		t.Errorf("Next = %v %v after a push, want pr7b", j, ok)
	}

	// Once main moves on, the old head is forgotten.
	g.mu.Lock()
	g.main = "main2"
	g.mu.Unlock()
	if j, ok, _ := s.Next(ctx); !ok || j.SHA != "main2" {
		t.Errorf("Next = %v %v after main moved, want main2", j, ok)
	}
}

func TestRunReportsEachCheckAndKeepsItsLog(t *testing.T) {
	ctx := context.Background()
	g := newFakeGitHub("main1")
	r := &fakeRunner{fail: map[string]string{"python": "collected 20 items\n\x1b[31mFAILED tests/test_x.py::test_y\x1b[0m - assert 1 == 2\nmore\n"}}
	s := newService(t, g, r)

	passed, err := s.Run(ctx, ci.Job{SHA: "main1"})
	if err != nil || passed {
		t.Fatalf("Run = %v %v, want a failed run", passed, err)
	}
	if got := len(r.runs()); got != len(ci.Checks) {
		t.Errorf("ran %d checks, want all %d even after one fails", got, len(ci.Checks))
	}
	for _, c := range ci.Checks {
		state, desc := g.state("main1", c.Name)
		want := ci.StateSuccess
		if c.ID == "python" {
			want = ci.StateFailure
		}
		if state != want {
			t.Errorf("%s = %s %q, want %s", c.Name, state, desc, want)
		}
	}
	if _, desc := g.state("main1", "Python"); desc != "FAILED tests/test_x.py::test_y - assert 1 == 2" {
		t.Errorf("failure description = %q, want the first failing line without colour codes", desc)
	}
	if _, desc := g.state("main1", "Go"); !strings.HasPrefix(desc, "passed in ") {
		t.Errorf("pass description = %q", desc)
	}
	b, err := os.ReadFile(filepath.Join(s.LogDir, "main1", "python.log"))
	if err != nil || !strings.Contains(string(b), "FAILED tests/test_x.py") {
		t.Errorf("python log = %q, %v", b, err)
	}
}

func TestANewPushStopsTheRunAndMarksTheRestSuperseded(t *testing.T) {
	ctx := context.Background()
	g := newFakeGitHub("main1", ci.Pull{Number: 9, HeadSHA: "old"})
	release := make(chan struct{})
	r := &fakeRunner{block: map[string]chan struct{}{"typescript": release}}
	s := newService(t, g, r)

	done := make(chan bool)
	go func() {
		passed, err := s.Run(ctx, ci.Job{SHA: "old", PR: 9})
		if err != nil {
			t.Error(err)
		}
		done <- passed
	}()
	for !strings.Contains(strings.Join(r.runs(), " "), "typescript@old") {
		time.Sleep(time.Millisecond)
	}
	g.push(9, "new4567890")

	select {
	case passed := <-done:
		if passed {
			t.Error("a superseded run passed")
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the run did not stop after a newer push")
	}
	if state, _ := g.state("old", "Go"); state != ci.StateSuccess {
		t.Errorf("Go, finished before the push = %s, want success", state)
	}
	for _, name := range []string{"TypeScript", "Python", "Protocol", "Generated code"} {
		if state, desc := g.state("old", name); state != ci.StateError || desc != "superseded by new4567" {
			t.Errorf("%s = %s %q, want error, superseded by new4567", name, state, desc)
		}
	}
	if got := r.runs(); len(got) != 2 {
		t.Errorf("ran %v, want Go and TypeScript only", got)
	}
}

func TestACheckThatRunsTooLongTimesOut(t *testing.T) {
	g := newFakeGitHub("main1")
	r := &fakeRunner{block: map[string]chan struct{}{"go": make(chan struct{})}}
	s := newService(t, g, r)
	s.Timeout = 20 * time.Millisecond

	if passed, err := s.Run(context.Background(), ci.Job{SHA: "main1"}); err != nil || passed {
		t.Fatalf("Run = %v %v", passed, err)
	}
	if state, desc := g.state("main1", "Go"); state != ci.StateError || desc != "timed out after 20ms" {
		t.Errorf("Go = %s %q, want a time-out error", state, desc)
	}
	if state, _ := g.state("main1", "TypeScript"); state != ci.StateSuccess {
		t.Errorf("TypeScript = %s: the next check still runs", state)
	}
}

func TestStoppingLeavesStatusesPendingForTheNextStart(t *testing.T) {
	g := newFakeGitHub("main1")
	r := &fakeRunner{block: map[string]chan struct{}{"go": make(chan struct{})}}
	s := newService(t, g, r)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for len(r.runs()) == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	if _, err := s.Run(ctx, ci.Job{SHA: "main1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	for _, c := range ci.Checks {
		if state, _ := g.state("main1", c.Name); state != ci.StatePending {
			t.Errorf("%s = %s, want pending", c.Name, state)
		}
	}
	if j, ok, _ := s.Next(context.Background()); !ok || j.SHA != "main1" {
		t.Errorf("Next after a stop = %v %v, want main1 again", j, ok)
	}
}

func TestWatchChecksEverythingThenWaits(t *testing.T) {
	g := newFakeGitHub("main1", ci.Pull{Number: 2, HeadSHA: "pr2"})
	r := &fakeRunner{}
	s := newService(t, g, r)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- s.Watch(ctx, time.Hour) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(r.runs()) < 2*len(ci.Checks) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := len(r.runs()); got != 2*len(ci.Checks) {
		t.Errorf("ran %d checks, want %d (two commits, once each)", got, 2*len(ci.Checks))
	}
}

func TestPruneRemovesOldLogsOnly(t *testing.T) {
	s := newService(t, newFakeGitHub("x"), &fakeRunner{})
	now := time.Now()
	s.Now = func() time.Time { return now }
	for name, age := range map[string]time.Duration{"old": 15 * 24 * time.Hour, "new": time.Hour} {
		dir := filepath.Join(s.LogDir, name)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Prune(14 * 24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.LogDir, "old")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old logs kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.LogDir, "new")); err != nil {
		t.Errorf("new logs removed: %v", err)
	}
}

func TestCommandRunnerPassesTheCheckCommitAndKind(t *testing.T) {
	var out strings.Builder
	r := ci.CommandRunner{Command: []string{"sh", "-c", `echo "$@"; [ "$1" = go ]`, "ro-ci-check"}}
	if err := r.Run(context.Background(), ci.Checks[0], ci.Job{SHA: "abc", PR: 4}, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "go abc pr\n" {
		t.Errorf("args = %q, want %q", out.String(), "go abc pr\n")
	}
	var exit *exec.ExitError
	if err := r.Run(context.Background(), ci.Checks[1], ci.Job{SHA: "abc"}, io.Discard); !errors.As(err, &exit) {
		t.Errorf("a failing command = %v, want an exit error", err)
	}
}
