package ci

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Check is one of the five checks. Name is the status context, which branch
// protection requires; ID is what ro-ci-check is asked to run.
type Check struct {
	ID   string
	Name string
}

// Checks are the jobs of the retired ci.yml, under the same names and in the
// order they run.
var Checks = []Check{
	{ID: "go", Name: "Go"},
	{ID: "typescript", Name: "TypeScript"},
	{ID: "python", Name: "Python"},
	{ID: "protocol", Name: "Protocol"},
	{ID: "codegen", Name: "Generated code"},
}

// Job is one commit to check. PR is 0 for the head of main.
type Job struct {
	SHA string
	PR  int
}

func (j Job) String() string {
	if j.PR == 0 {
		return "main@" + short(j.SHA)
	}
	return fmt.Sprintf("#%d@%s", j.PR, short(j.SHA))
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// Runner runs one check on one commit, writing its output to log. A nil
// error is a pass; ctx ends it early.
type Runner interface {
	Run(ctx context.Context, c Check, j Job, log io.Writer) error
}

// CommandRunner runs ro-ci-check (through sudo, as ro-ci-run, in
// production) with the check's ID, the commit and "pr" or "main".
type CommandRunner struct {
	Command []string
}

// Run implements Runner.
func (r CommandRunner) Run(ctx context.Context, c Check, j Job, log io.Writer) error {
	kind := "main"
	if j.PR != 0 {
		kind = "pr"
	}
	args := append(append([]string{}, r.Command[1:]...), c.ID, j.SHA, kind)
	cmd := exec.CommandContext(ctx, r.Command[0], args...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.WaitDelay = 10 * time.Second // a test that ignores the kill must not hang ro-ci
	return cmd.Run()
}

// Service decides what to check and reports it.
type Service struct {
	GitHub GitHub
	// Fetch brings the commits to check within the runner's reach (the
	// mirror) before each run; nil skips it.
	Fetch   func(context.Context) error
	Runner  Runner
	LogDir  string        // <LogDir>/<sha>/<check id>.log
	Timeout time.Duration // per check
	// Recheck is how often a running pull request's head is looked up, to
	// stop a run that a newer push superseded.
	Recheck time.Duration
	Log     *slog.Logger
	Now     func() time.Time

	// finished holds the commits this process checked to the end. GitHub's
	// combined status can lag a moment behind the statuses just posted, and
	// read as pending it would send the same commit round again.
	mu       sync.Mutex
	finished map[string]bool
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Next returns the next commit to check: the head of main first, then each
// open pull request, least recently updated first (the one waiting longest).
// A commit needs checking while any of the five statuses is missing or
// pending: ro-ci runs one commit at a time, so a pending status found here
// was left by a run that did not finish (ro-ci restarted). A commit this
// process checked to the end is not checked again, whatever GitHub reads
// back. ok is false when nothing needs checking.
func (s *Service) Next(ctx context.Context) (Job, bool, error) {
	main, err := s.GitHub.MainHead(ctx)
	if err != nil {
		return Job{}, false, err
	}
	jobs := []Job{{SHA: main}}
	pulls, err := s.GitHub.OpenPulls(ctx)
	if err != nil {
		return Job{}, false, err
	}
	for _, p := range pulls {
		jobs = append(jobs, Job{SHA: p.HeadSHA, PR: p.Number})
	}
	s.forgetFinishedExcept(jobs)
	for _, j := range jobs {
		if s.isFinished(j.SHA) {
			continue
		}
		st, err := s.GitHub.Statuses(ctx, j.SHA)
		if err != nil {
			return Job{}, false, err
		}
		for _, c := range Checks {
			if state, ok := st[c.Name]; !ok || state == StatePending {
				return j, true, nil
			}
		}
	}
	return Job{}, false, nil
}

func (s *Service) isFinished(sha string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finished[sha]
}

func (s *Service) markFinished(sha string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished == nil {
		s.finished = map[string]bool{}
	}
	s.finished[sha] = true
}

// forgetFinishedExcept keeps only the commits still to be looked at, so the
// set stays as small as the list of open pull requests.
func (s *Service) forgetFinishedExcept(jobs []Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keep := make(map[string]bool, len(jobs))
	for _, j := range jobs {
		if s.finished[j.SHA] {
			keep[j.SHA] = true
		}
	}
	s.finished = keep
}

// errSuperseded stops a run whose pull request moved on or closed.
var errSuperseded = errors.New("superseded")

// Run checks one commit: every status goes pending first, then each check
// runs in turn and reports. A pull request that gets a newer head, or is
// closed, stops the run, and the checks not finished report an error. It
// returns whether every check passed.
func (s *Service) Run(ctx context.Context, j Job) (bool, error) {
	if s.Fetch != nil {
		if err := s.Fetch(ctx); err != nil {
			return false, fmt.Errorf("fetch: %w", err) // nothing posted: the commit is tried again
		}
	}
	for _, c := range Checks {
		if err := s.GitHub.SetStatus(ctx, j.SHA, c.Name, StatePending, "queued on the VPS"); err != nil {
			return false, err
		}
	}
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if j.PR != 0 {
		go s.watchPull(runCtx, cancel, j)
	}

	passed := true
	for i, c := range Checks {
		state, desc, err := s.runOne(runCtx, c, j)
		if cause := context.Cause(runCtx); cause != nil && errors.Is(cause, errSuperseded) {
			for _, rest := range Checks[i:] {
				if err := s.GitHub.SetStatus(ctx, j.SHA, rest.Name, StateError, cause.Error()); err != nil {
					return false, err
				}
			}
			s.Log.Info("run superseded", "job", j.String(), "reason", cause.Error())
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err() // shutting down: the statuses stay pending and Next picks the commit up again
		}
		if err != nil {
			return false, err
		}
		if err := s.GitHub.SetStatus(ctx, j.SHA, c.Name, state, desc); err != nil {
			return false, err
		}
		s.Log.Info("check done", "job", j.String(), "check", c.Name, "state", state, "description", desc)
		passed = passed && state == StateSuccess
	}
	s.markFinished(j.SHA)
	return passed, nil
}

// runOne runs a check into its log file and says how it went.
func (s *Service) runOne(ctx context.Context, c Check, j Job) (state, desc string, err error) {
	dir := filepath.Join(s.LogDir, j.SHA)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", "", err
	}
	f, err := os.Create(filepath.Join(dir, c.ID+".log"))
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	if err := s.GitHub.SetStatus(ctx, j.SHA, c.Name, StatePending, "running on the VPS"); err != nil {
		return "", "", err
	}

	checkCtx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	start := s.now()
	runErr := s.Runner.Run(checkCtx, c, j, f)
	took := s.now().Sub(start).Round(time.Second)
	switch {
	case ctx.Err() != nil:
		return "", "", nil // the caller reports why (superseded or shutting down)
	case errors.Is(checkCtx.Err(), context.DeadlineExceeded):
		return StateError, fmt.Sprintf("timed out after %s", s.Timeout), nil
	case runErr == nil:
		return StateSuccess, "passed in " + took.String(), nil
	}
	var exit *exec.ExitError
	if !errors.As(runErr, &exit) {
		return StateError, "could not run: " + runErr.Error(), nil
	}
	if err := f.Sync(); err != nil {
		return "", "", err
	}
	return StateFailure, firstFailure(f.Name()), nil
}

// watchPull cancels the run when the pull request's head moves or it
// closes. A lookup that fails is retried at the next tick, never a reason
// to stop the run.
func (s *Service) watchPull(ctx context.Context, cancel context.CancelCauseFunc, j Job) {
	t := time.NewTicker(s.Recheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		head, open, err := s.GitHub.PullHead(ctx, j.PR)
		switch {
		case err != nil:
			s.Log.Warn("look up pull request", "job", j.String(), "err", err)
		case !open:
			cancel(fmt.Errorf("%w: pull request closed", errSuperseded))
			return
		case head != j.SHA:
			cancel(fmt.Errorf("%w by %s", errSuperseded, short(head)))
			return
		}
	}
}

// failureLine matches the lines that name what broke: a Go test, a
// linter finding, a Task or package-manager error.
var failureLine = regexp.MustCompile(`(?i)(--- FAIL|^FAIL\b|\berror\b|\bfailed\b|✗|^\S+\.(go|ts|tsx|py|proto):\d+)`)

// firstFailure is the first line of the log that names a failure, or its
// last non-empty line.
func firstFailure(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "failed (no log)"
	}
	var last string
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(stripANSI(sc.Text()))
		if line == "" {
			continue
		}
		if failureLine.MatchString(line) {
			return line
		}
		last = line
	}
	if last == "" {
		return "failed with no output"
	}
	return last
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func stripANSI(s string) string { return ansi.ReplaceAllString(s, "") }

// Prune removes the logs of commits checked more than keep ago.
func (s *Service) Prune(keep time.Duration) error {
	entries, err := os.ReadDir(s.LogDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	cutoff := s.now().Add(-keep)
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !e.IsDir() || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.LogDir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// Watch checks commits until ctx ends: whenever nothing needs checking, it
// waits interval and asks again. Errors from GitHub are logged and retried.
func (s *Service) Watch(ctx context.Context, interval time.Duration) error {
	for {
		if err := s.Prune(14 * 24 * time.Hour); err != nil {
			s.Log.Warn("prune logs", "err", err)
		}
		j, ok, err := s.Next(ctx)
		switch {
		case err != nil:
			s.Log.Warn("look for work", "err", err)
		case ok:
			s.Log.Info("checking", "job", j.String())
			passed, err := s.Run(ctx, j)
			if err == nil {
				s.Log.Info("checked", "job", j.String(), "passed", strconv.FormatBool(passed))
				continue // look for more at once
			}
			if ctx.Err() == nil {
				s.Log.Warn("run", "job", j.String(), "err", err) // wait, then try again
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}
