package ci

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Deploy outcomes. Root's ro-deploy-request answers the first four in the
// result file ("ok SHA"); MainDeploy records them, and the last two, for
// the head it asked for.
const (
	DeployOK      = "ok"      // deployed, or already deployed
	DeployFailed  = "failed"  // refused, or failed and the previous deploy is back
	DeploySkipped = "skipped" // nothing done on purpose: main deploys are off
	// DeployRetry: nothing changed (a fetch, the lock, the backup, or root
	// not yet seeing the commit as the head); asked again after a backoff.
	DeployRetry = "retry"
	// DeployGaveUp: still DeployRetry after Tries asks.
	DeployGaveUp = "gave-up"
	// DeployTimeout: no answer within Wait, twice.
	DeployTimeout = "timeout"
)

// deployNoAnswer is recorded, not final, after the first wait without an
// answer.
const deployNoAnswer = "no-answer"

// MainDeploy deploys the head of main once its five checks pass (D-040).
// It runs inside ro-release, after the tags: ro-release already holds the
// GitHub token and the one deploy request root acts on, so a tag deploy and
// a main deploy are never requested at the same time. Root's ro-deploy
// checks again that the commit is the head of main and newer than what is
// deployed, and takes the same lock, backup and rollback as for a release.
//
// Only the current head is ever looked at, so when main moves on while
// checks run, the older head is never deployed. A head whose checks failed
// is looked at again on every pass (a re-run can turn it green). A head
// that was deployed, failed to deploy, or was skipped is not asked for
// again: the next commit on main is. One root answered "retry" (nothing
// changed) is asked for again after a backoff, at most Tries times in all;
// one root did not answer is asked for once more.
type MainDeploy struct {
	GitHub GitHub // statuses only
	Mirror Mirror // ro-release's own, fetched by the Releaser before each look
	// Request is ro-release's request file: root's ro-deploy-request.path
	// deploys the tag or commit written to it.
	Request string
	// Result is root's answer, "<outcome> <ref>", written after Request.
	Result string
	// State holds the last head asked for and how it went:
	// "<sha> <outcome> <asks> <not-before, unix seconds>".
	State string
	// Wait is how long to wait for root's answer, longer than
	// ro-deploy-request.service may run; Poll how often to look.
	Wait, Poll time.Duration
	// Tries bounds the asks for one head; Backoff is the wait after the
	// first "retry", doubled after each, at most MaxBackoff.
	Tries               int
	Backoff, MaxBackoff time.Duration
	Log                 *slog.Logger
	Now                 func() time.Time

	lastRed string // a head whose failed checks were logged already
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// mainState is what State holds.
type mainState struct {
	SHA, Outcome string
	Asks         int
	NotBefore    time.Time
}

// final reports whether the head is never asked for again.
func (s mainState) final() bool {
	return s.Outcome != DeployRetry && s.Outcome != deployNoAnswer
}

func (d *MainDeploy) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// state reads State. An older two-field state ("<sha> ok") is final.
func (d *MainDeploy) state() mainState {
	b, err := os.ReadFile(d.State)
	if err != nil {
		return mainState{}
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return mainState{}
	}
	s := mainState{SHA: f[0], Outcome: f[1]}
	if len(f) >= 4 {
		s.Asks, _ = strconv.Atoi(f[2])
		if n, err := strconv.ParseInt(f[3], 10, 64); err == nil && n > 0 {
			s.NotBefore = time.Unix(n, 0)
		}
	}
	return s
}

func (d *MainDeploy) record(s mainState) error {
	if err := os.MkdirAll(filepath.Dir(d.State), 0o750); err != nil {
		return err
	}
	tmp := d.State + ".new"
	var notBefore int64
	if !s.NotBefore.IsZero() {
		notBefore = s.NotBefore.Unix()
	}
	line := fmt.Sprintf("%s %s %d %d\n", s.SHA, s.Outcome, s.Asks, notBefore)
	if err := os.WriteFile(tmp, []byte(line), 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, d.State)
}

// head is the commit main points at in the mirror.
func (d *MainDeploy) head(ctx context.Context) (string, error) {
	out, err := d.Mirror.command(ctx, d.Mirror.Dir, "rev-parse", "--verify", "-q", "refs/heads/main^{commit}").Output()
	if err != nil {
		return "", fmt.Errorf("read main in the mirror: %w", err)
	}
	sha := strings.TrimSpace(string(out))
	if !fullSHA.MatchString(sha) {
		return "", fmt.Errorf("main in the mirror is %q, not a commit", sha)
	}
	return sha, nil
}

// Next returns the head of main if it should be deployed now: not finished
// with, not waiting out a backoff, and all five checks green. ok is false
// otherwise. The mirror must have been fetched.
func (d *MainDeploy) Next(ctx context.Context) (string, bool, error) {
	sha, err := d.head(ctx)
	if err != nil {
		return "", false, err
	}
	if s := d.state(); s.SHA == sha && (s.final() || d.now().Before(s.NotBefore)) {
		return "", false, nil
	}
	st, err := d.GitHub.Statuses(ctx, sha)
	if err != nil {
		return "", false, err
	}
	for _, c := range Checks {
		switch st[c.Name] {
		case StateSuccess:
		case StateFailure, StateError:
			if d.lastRed != sha {
				d.lastRed = sha
				d.Log.Warn("not deploying main: a check did not pass", "commit", short(sha), "check", c.Name, "state", st[c.Name])
			}
			return "", false, nil
		default:
			return "", false, nil // pending, or not posted yet
		}
	}
	return sha, true, nil
}

// errNoAnswer: root did not answer within Wait.
var errNoAnswer = errors.New("no answer from ro-deploy-request")

// backoff is the wait after the asks-th "retry".
func (d *MainDeploy) backoff(asks int) time.Duration {
	b := d.Backoff
	for i := 1; i < asks && b < d.MaxBackoff; i++ {
		b *= 2
	}
	return min(b, d.MaxBackoff)
}

// Deploy asks root to deploy sha and waits for the answer, which it records
// so the head is asked for again only after "retry" (with a backoff) or no
// answer, and never more than Tries times. It returns the outcome recorded.
// No answer is an error, unless it is the last one (DeployTimeout).
func (d *MainDeploy) Deploy(ctx context.Context, sha string) (string, error) {
	if !fullSHA.MatchString(sha) {
		return "", fmt.Errorf("%q is not a full commit", sha)
	}
	s, prev := mainState{SHA: sha}, d.state()
	if prev.SHA == sha && !prev.final() {
		s.Asks = prev.Asks
	}
	s.Asks++

	answer, err := d.ask(ctx, sha)
	switch {
	case errors.Is(err, errNoAnswer):
		s.Outcome, s.NotBefore = deployNoAnswer, d.now()
		// Each wait is longer than root's service may run, so a second
		// one is not a slow deploy: give up.
		if s.Asks >= d.Tries || (prev.SHA == sha && prev.Outcome == deployNoAnswer) {
			s.Outcome, err = DeployTimeout, nil
		}
	case err != nil:
		return "", err // stopped: nothing recorded
	case answer == DeployRetry:
		s.Outcome, s.NotBefore = DeployRetry, d.now().Add(d.backoff(s.Asks))
		if s.Asks >= d.Tries {
			s.Outcome = DeployGaveUp
		}
	default:
		s.Outcome = answer
	}
	if rerr := d.record(s); rerr != nil {
		return "", rerr
	}
	return s.Outcome, err
}

// ask writes the request and waits for root's answer about sha.
func (d *MainDeploy) ask(ctx context.Context, sha string) (string, error) {
	if err := os.WriteFile(d.Request, []byte(sha+"\n"), 0o644); err != nil {
		return "", fmt.Errorf("ask for the deploy: %w", err)
	}
	asked, err := os.Stat(d.Request)
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(d.Wait)
	for {
		// Only an answer written after this request counts, not an
		// earlier one's.
		if fi, err := os.Stat(d.Result); err == nil && fi.ModTime().After(asked.ModTime()) {
			b, err := os.ReadFile(d.Result)
			if err == nil {
				outcome, ref, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
				switch {
				case ref != sha:
				case outcome == DeployOK, outcome == DeployFailed, outcome == DeploySkipped, outcome == DeployRetry:
					return outcome, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%w for %s within %s; see journalctl -u ro-deploy-request -t ro-deploy", errNoAnswer, short(sha), d.Wait)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(d.Poll):
		}
	}
}

// step deploys the head of main if it is ready. It reports whether root
// answered, so the caller can look again at once; otherwise it waits.
func (d *MainDeploy) step(ctx context.Context) bool {
	sha, ok, err := d.Next(ctx)
	if err != nil {
		if ctx.Err() == nil {
			d.Log.Warn("look at main", "err", err)
		}
		return false
	}
	if !ok {
		return false
	}
	d.Log.Info("deploying main", "commit", short(sha))
	outcome, err := d.Deploy(ctx, sha)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			d.Log.Warn("deploy main; asking once more", "commit", short(sha), "err", err)
		}
		return false
	case outcome == DeployOK:
		d.Log.Info("deployed main", "commit", short(sha))
	case outcome == DeploySkipped:
		d.Log.Info("main not deployed: main deploys are off on this host", "commit", short(sha))
	case outcome == DeployRetry:
		d.Log.Info("main deploy could not start; nothing changed. Asking again later; see journalctl -t ro-deploy", "commit", short(sha))
		return false
	case outcome == DeployGaveUp, outcome == DeployTimeout:
		d.Log.Error("main deploy gave up; the next commit on main is tried, or run ro-deploy by hand. See journalctl -u ro-deploy-request -t ro-deploy", "commit", short(sha), "outcome", outcome)
	default:
		d.Log.Warn("deploying main failed; the previous deploy is back. The next commit on main is tried; see journalctl -t ro-deploy", "commit", short(sha))
	}
	return true
}
